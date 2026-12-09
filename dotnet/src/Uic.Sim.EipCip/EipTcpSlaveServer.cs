using System.Buffers.Binary;
using System.Collections.Concurrent;
using System.Net;
using System.Net.Sockets;
using Uic.Codec.EipCip;

namespace Uic.Sim.EipCip;

/// <summary>
/// TCP 显式信息从站（44818）：accept 后按「24B 头 → 按 Length 读数据」逐帧服务。
///
/// 为什么要在从站里真的实现 RegisterSession：驱动的探活是「注册会话 + 读一次 Identity」，
/// 只回一条固定字节流的话，「会话句柄有没有真的回给主站」就永远测不到。这里每次注册
/// 回一个递增句柄，主站重连后拿到新句柄的行为才是真的。
/// </summary>
public sealed class EipTcpSlaveServer : IAsyncDisposable
{
    private readonly TcpListener _listener;
    private readonly EipSlaveModel _model;
    private readonly CancellationTokenSource _cts = new();
    private readonly List<Task> _clients = new();
    private Task? _acceptLoop;
    private int _closed;
    private int _sessionCounter;

    public EipTcpSlaveServer(IPAddress address, int port, EipSlaveModel model)
    {
        _listener = new TcpListener(address, port);
        _model = model;
    }

    public EipSlaveModel Model => _model;

    public int Port => ((IPEndPoint)_listener.LocalEndpoint).Port;

    /// <summary>已受理的 RegisterSession 次数。用例据此断言「重连真的重建了会话」。</summary>
    public int Registrations => Volatile.Read(ref _sessionCounter);

    /// <summary>封装层 InvalidSessionHandle（0x0064）：句柄不存在或已被注销。</summary>
    private const uint InvalidSessionHandle = 0x0064;

    /// <summary>当前有效的会话句柄。注销即移除，之后带它的 SendRRData 一律拒绝。</summary>
    private readonly ConcurrentDictionary<uint, byte> _sessions = new();

    public void Start()
    {
        _listener.Start();
        _acceptLoop = Task.Run(() => AcceptLoopAsync(_cts.Token));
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
            var stream = client.GetStream();
            var header = new byte[EipConstants.HeaderSize];

            while (!ct.IsCancellationRequested)
            {
                var frame = await ReadFrameAsync(stream, header, ct).ConfigureAwait(false);
                if (frame is null) return;

                byte[]? response;
                try
                {
                    response = Respond(frame);
                }
                catch (Uic.Driver.DriverException)
                {
                    // 坏帧不改协议状态：丢掉这一条，连接继续。
                    continue;
                }

                // UnRegisterSession 无响应，只关会话；Continue 而不是 return，
                // 因为主站可能在同一连接上重新注册。
                if (response is null) continue;

                await stream.WriteAsync(response, ct).ConfigureAwait(false);
            }
        }
    }

    private byte[]? Respond(ReadOnlySpan<byte> frame)
    {
        var header = EipEncap.ParseHeader(frame);
        var data = EipEncap.DataOf(frame);

        switch (header.Command)
        {
            case EipConstants.CmdRegisterSession:
            {
                var handle = (uint)Interlocked.Increment(ref _sessionCounter);
                _sessions[handle] = 0;
                // 回包数据回显协议版本 + 选项标志，与真机一致。
                return EipEncap.BuildFrame(
                    EipConstants.CmdRegisterSession, handle, header.SenderContext, data);
            }

            case EipConstants.CmdUnRegisterSession:
                _sessions.TryRemove(header.SessionHandle, out _);
                return null;

            case EipConstants.CmdSendRRData:
            {
                // 真机不认「会话不存在」的句柄：重连后沿用旧句柄发 SendRRData，AB PLC 回的是
                // InvalidSessionHandle 而不是照常服务。从站也照此拒绝，否则「主站重连后忘了
                // 重新注册」这种 bug 会被从站迁就着一直读到好值，回环永远发现不了它。
                if (!_sessions.ContainsKey(header.SessionHandle))
                    return EipEncap.BuildFrame(
                        EipConstants.CmdSendRRData, header.SessionHandle, header.SenderContext,
                        ReadOnlySpan<byte>.Empty, status: InvalidSessionHandle);

                if (!TryExtractCip(data, out var cip))
                    return EipEncap.BuildFrame(
                        EipConstants.CmdSendRRData, header.SessionHandle, header.SenderContext,
                        ReadOnlySpan<byte>.Empty, status: 0x0001);

                var reply = EipSlaveHandler.Handle(_model, cip);
                return EipEncap.BuildSendRRData(reply, header.SessionHandle, header.SenderContext);
            }

            case EipConstants.CmdListIdentity:
                return EipEncap.BuildFrame(
                    EipConstants.CmdListIdentity, 0, header.SenderContext, ReadOnlySpan<byte>.Empty);

            default:
                return EipEncap.BuildFrame(
                    header.Command, header.SessionHandle, header.SenderContext,
                    ReadOnlySpan<byte>.Empty, status: 0x0001);
        }
    }

    /// <summary>从 SendRRData 命令数据里按项走一遍，取出 Unconnected 数据项（0x00B2）的 CIP 载荷。</summary>
    private static bool TryExtractCip(ReadOnlySpan<byte> data, out ReadOnlySpan<byte> cip)
    {
        cip = default;
        // 接口句柄(4) + 超时(2) + 项数(2)
        if (data.Length < 8) return false;

        var count = BinaryPrimitives.ReadUInt16LittleEndian(data[6..8]);
        var o = 8;
        for (var i = 0; i < count; i++)
        {
            if (o + 4 > data.Length) return false;

            var type = BinaryPrimitives.ReadUInt16LittleEndian(data[o..]);
            var length = BinaryPrimitives.ReadUInt16LittleEndian(data[(o + 2)..]);
            o += 4;
            if (o + length > data.Length) return false;

            if (type == EipConstants.UnconnectedDataItem)
            {
                cip = data.Slice(o, length);
                return true;
            }

            o += length;
        }

        return false;
    }

    /// <summary>先读 24 字节头，再按头里的 Length 读命令数据；对端关闭返回 null。</summary>
    private static async Task<byte[]?> ReadFrameAsync(
        NetworkStream stream, byte[] header, CancellationToken ct)
    {
        var read = 0;
        while (read < header.Length)
        {
            var n = await stream.ReadAsync(header.AsMemory(read), ct).ConfigureAwait(false);
            if (n == 0) return null;
            read += n;
        }

        var length = EipEncap.DataLength(header);
        var frame = new byte[EipConstants.HeaderSize + length];
        header.CopyTo(frame, 0);

        read = EipConstants.HeaderSize;
        while (read < frame.Length)
        {
            var n = await stream.ReadAsync(frame.AsMemory(read), ct).ConfigureAwait(false);
            if (n == 0) return null;
            read += n;
        }

        return frame;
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