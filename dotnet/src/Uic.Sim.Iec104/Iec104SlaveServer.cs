using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using Uic.Codec.Iec104;

namespace Uic.Sim.Iec104;

/// <summary>
/// IEC 104 从站 TCP 适配器（最小实现）：回环测试需要的 STARTDT/STOPDT/TESTFR 与总召唤快照。
///
/// APDU 直接承载于 TCP 字节流，按「起始字节 0x68 + 1 字节长度」自定界，**没有 TPKT/COTP**；
/// 每条连接按顺序读帧，分片写会被拼回，不做「一次 read 等于一帧」的假设。
///
/// 快照约定：总召唤先回一条激活确认（TypeID 100，COT=7），再按 IOA 升序回每个点位的 I 帧
/// （COT=20 站召唤），最后追加一个 **S 帧**作为「无更多数据」结束标记。驱动据此收齐快照，
/// 并用 S 帧的 N(R) 确认它确实读到了所有 I 帧——只回一个激活确认就停的从站，会让驱动
/// 误以为快照为空，回环里永远测不出「漏读数据」。
/// </summary>
public sealed class Iec104SlaveServer : IAsyncDisposable
{
    private readonly TcpListener _listener;
    private readonly Iec104SlaveModel _model;
    private readonly CancellationTokenSource _cts = new();
    private readonly List<Task> _clients = new();
    private Task? _acceptLoop;
    private int _closed;
    private int _connections;

    public Iec104SlaveServer(IPAddress address, int port, Iec104SlaveModel model)
    {
        _listener = new TcpListener(address, port);
        _model = model;
    }

    public int Port => ((IPEndPoint)_listener.LocalEndpoint).Port;

    /// <summary>已接受的 TCP 连接数。重连用例据此断言「确实重建了链路」。</summary>
    public int ConnectionCount => Volatile.Read(ref _connections);

    public void Start()
    {
        _listener.Start();
        _acceptLoop = Task.Run(() => AcceptLoopAsync(_cts.Token));
    }

    public static Iec104SlaveServer Start(int port, Iec104SlaveModel model)
    {
        var server = new Iec104SlaveServer(IPAddress.Loopback, port, model);
        server.Start();
        return server;
    }

    private async Task AcceptLoopAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            TcpClient client;
            try
            {
                client = await _listener.AcceptTcpClientAsync(ct).ConfigureAwait(false);
            }
            catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException)
            {
                return;
            }

            var task = Task.Run(() => ServeAsync(client, ct), ct);
            lock (_clients) _clients.Add(task);
        }
    }

    private async Task ServeAsync(TcpClient client, CancellationToken ct)
    {
        using (client)
        {
            client.NoDelay = true;
            Interlocked.Increment(ref _connections);
            var stream = client.GetStream();

            // 每条连接一套独立的 N(S)/N(R)：重连后序号归零，不继承上一条连接的计数。
            var sendSeq = 0;
            var recvSeq = 0;

            async Task<bool> WriteApduAsync(byte[] control, byte[]? asdu)
            {
                var frame = Iec104Apdu.Build(control, asdu);
                try
                {
                    await stream.WriteAsync(frame, ct).ConfigureAwait(false);
                    return true;
                }
                catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException or IOException)
                {
                    return false;
                }
            }

            async Task<bool> WriteUAsync(byte function) =>
                await WriteApduAsync(Iec104Apci.UFrame(function), null).ConfigureAwait(false);

            async Task<bool> WriteIAsync(byte[] asdu)
            {
                var control = Iec104Apci.IFrame(sendSeq, recvSeq);
                sendSeq = Iec104Apci.NormalizeSequence(sendSeq + 1);
                var ok = await WriteApduAsync(control, asdu).ConfigureAwait(false);
                if (ok) Interlocked.Increment(ref _model.SentIFrameCount);
                return ok;
            }

            async Task<bool> WriteSAsync() =>
                await WriteApduAsync(Iec104Apci.SFrame(recvSeq), null).ConfigureAwait(false);

            async Task<bool> RespondToInterrogationAsync(Iec104AsduMessage request)
            {
                var ca = request.CommonAddress;
                var requestObject = request.Objects[0];
                var qoi = requestObject.InformationElements.Length > 0
                    ? requestObject.InformationElements[0]
                    : Iec104Constants.InterrogationStation;

                // 激活确认：TypeID 100，COT=7，回显请求的 IOA 与 QOI。
                var confirmation = Iec104Asdu.Build(
                    Iec104Constants.TypeInterrogation, Iec104Constants.CotActivationCon, ca, sq: false,
                    new[] { new Iec104Object(requestObject.InformationObjectAddress, new[] { qoi }) });
                if (!await WriteIAsync(confirmation).ConfigureAwait(false)) return false;

                foreach (var (ioa, point) in _model.Snapshot())
                {
                    var asdu = Iec104Asdu.Build(
                        point.TypeId, Iec104Constants.CotInterrogatedByStation, ca, sq: false,
                        new[] { new Iec104Object(ioa, point.Info) });
                    if (!await WriteIAsync(asdu).ConfigureAwait(false)) return false;
                }

                // 「无更多数据」结束标记。
                return await WriteSAsync().ConfigureAwait(false);
            }

            async Task<bool> RespondToCommandAsync(Iec104AsduMessage request)
            {
                var ca = request.CommonAddress;
                var requestObject = request.Objects[0];
                var ioa = requestObject.InformationObjectAddress;

                // 故障注入：下一条命令回否定确认（COT=7 激活确认 + P/N=1）。
                if (_model.RejectNextCommand)
                {
                    _model.RejectNextCommand = false;
                    var rejected = Iec104Asdu.Build(
                        request.TypeId,
                        (byte)(Iec104Constants.CotActivationCon | Iec104Types.NegativeBit),
                        ca, sq: false, new[] { new Iec104Object(ioa, requestObject.InformationElements) });
                    return await WriteIAsync(rejected).ConfigureAwait(false);
                }

                // 应用命令到过程值；时钟同步本期只确认、不校正。
                switch (request.TypeId)
                {
                    case Iec104Constants.TypeSingleCommand:
                        _model.ApplySingleCommand(
                            ioa, (requestObject.InformationElements[0] & Iec104Constants.SingleCommandOn) != 0);
                        break;
                    case Iec104Constants.TypeSetpointFloat:
                        _model.ApplySetpointFloat(ioa, BitConverter.UInt32BitsToSingle(
                            BinaryPrimitives.ReadUInt32LittleEndian(requestObject.InformationElements)));
                        break;
                }

                // 激活确认：回显 TypeID + IOA + 信息体，COT=7（P/N=0）。
                var confirmation = Iec104Asdu.Build(
                    request.TypeId, Iec104Constants.CotActivationCon, ca, sq: false,
                    new[] { new Iec104Object(ioa, requestObject.InformationElements) });
                return await WriteIAsync(confirmation).ConfigureAwait(false);
            }

            while (!ct.IsCancellationRequested)
            {
                var frame = await ReadFrameAsync(stream, ct).ConfigureAwait(false);
                if (frame is null) return;

                Iec104Apci.ApciFrame apci;
                ReadOnlyMemory<byte> asdu;
                try
                {
                    var split = Iec104Apdu.Split(frame);
                    asdu = split.Asdu;
                    apci = Iec104Apci.Parse(split.Control.Span);
                }
                catch (Exception)
                {
                    return;
                }

                switch (apci.Format)
                {
                    case Iec104Apci.Format.U:
                        if (apci.UFunction == Iec104Constants.StartDtAct)
                        {
                            Interlocked.Increment(ref _model.StartDtCount);
                            if (!await WriteUAsync(Iec104Constants.StartDtCon).ConfigureAwait(false)) return;
                        }
                        else if (apci.UFunction == Iec104Constants.StopDtAct)
                        {
                            if (!await WriteUAsync(Iec104Constants.StopDtCon).ConfigureAwait(false)) return;
                        }
                        else if (apci.UFunction == Iec104Constants.TestFrAct)
                        {
                            if (!await WriteUAsync(Iec104Constants.TestFrCon).ConfigureAwait(false)) return;
                        }
                        break;

                    case Iec104Apci.Format.S:
                        Volatile.Write(ref _model.LastAckReceiveSequence, apci.ReceiveSequence);
                        recvSeq = apci.ReceiveSequence;
                        break;

                    case Iec104Apci.Format.I:
                        recvSeq = Iec104Apci.NormalizeSequence(apci.SendSequence + 1);
                        Iec104AsduMessage message;
                        try
                        {
                            message = Iec104Asdu.Parse(asdu.Span);
                        }
                        catch (Exception)
                        {
                            return;
                        }

                        if (message.TypeId == Iec104Constants.TypeInterrogation)
                        {
                            Interlocked.Increment(ref _model.InterrogationCount);
                            if (!await RespondToInterrogationAsync(message).ConfigureAwait(false)) return;
                        }
                        else if (message.TypeId is Iec104Constants.TypeSingleCommand
                                     or Iec104Constants.TypeSetpointFloat
                                     or Iec104Constants.TypeClockSync)
                        {
                            if (message.TypeId is Iec104Constants.TypeSingleCommand
                                or Iec104Constants.TypeSetpointFloat)
                                Interlocked.Increment(ref _model.ReceivedCommandCount);
                            if (!await RespondToCommandAsync(message).ConfigureAwait(false)) return;
                        }
                        break;
                }

                // 故障注入：回完本条请求主动断开，驱动必须重连并重做 STARTDT。
                if (_model.CloseAfterNextResponse)
                {
                    _model.CloseAfterNextResponse = false;
                    return;
                }
            }
        }
    }

    /// <summary>先读 2 字节前导（起始字节 + 长度），再按长度把剩余字节读满。</summary>
    private static async Task<byte[]?> ReadFrameAsync(NetworkStream stream, CancellationToken ct)
    {
        try
        {
            var preamble = new byte[Iec104Apdu.PreambleLength];
            if (!await ReadExactlyAsync(stream, preamble, ct).ConfigureAwait(false)) return null;

            if (preamble[0] != Iec104Constants.StartByte) return null;
            var length = preamble[1];
            if (length < Iec104Constants.MinApduLength || length > Iec104Constants.MaxApduLength)
                return null;

            var frame = new byte[Iec104Apdu.PreambleLength + length];
            preamble.CopyTo(frame, 0);
            if (!await ReadExactlyAsync(stream, frame.AsMemory(Iec104Apdu.PreambleLength), ct).ConfigureAwait(false))
                return null;

            return frame;
        }
        catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException or IOException)
        {
            return null;
        }
    }

    private static async Task<bool> ReadExactlyAsync(NetworkStream stream, Memory<byte> buffer, CancellationToken ct)
    {
        var read = 0;
        while (read < buffer.Length)
        {
            var n = await stream.ReadAsync(buffer[read..], ct).ConfigureAwait(false);
            if (n == 0) return false;
            read += n;
        }

        return true;
    }

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _closed, 1) != 0) return;

        await _cts.CancelAsync().ConfigureAwait(false);
        _listener.Stop();

        if (_acceptLoop is not null)
        {
            try { await _acceptLoop.ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
        }

        Task[] clients;
        lock (_clients) clients = _clients.ToArray();
        try { await Task.WhenAll(clients).ConfigureAwait(false); } catch { /* 同上 */ }

        _cts.Dispose();
    }
}
