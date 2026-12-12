using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using Uic.Codec.Ads;

namespace Uic.Sim.Ads;

/// <summary>
/// ADS over AMS/TCP 从站：每条连接循环「读 6 字节 AMS/TCP 头 → 读 length 字节 AMS 帧 →
/// 交给 <see cref="AdsSlaveHandler"/> → 回一条 AMS 响应」。
///
/// 响应头由 <see cref="AdsAmsHeader.BuildRequest"/> 复用组帧：请求的 Target/Source 对调，
/// 再把 StateFlags 改成响应位。这样 32 字节头的布局事实只存在于 codec 一处，从站不另抄一份。
/// </summary>
public sealed class AdsSlaveServer : IAsyncDisposable
{
    private readonly TcpListener _listener;
    private readonly CancellationTokenSource _cts = new();
    private readonly List<Task> _clients = new();
    private Task? _acceptLoop;
    private int _closed;

    public AdsSlaveServer(AdsSlaveModel model)
        : this(IPAddress.Loopback, 0, model)
    {
    }

    public AdsSlaveServer(IPAddress address, int port, AdsSlaveModel model)
    {
        Model = model ?? throw new ArgumentNullException(nameof(model));
        _listener = new TcpListener(address, port);
    }

    public AdsSlaveModel Model { get; }

    public int Port => ((IPEndPoint)_listener.LocalEndpoint).Port;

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

            while (!ct.IsCancellationRequested)
            {
                var frame = await ReadFrameAsync(stream, ct).ConfigureAwait(false);
                if (frame is null) return;

                AmsHeader request;
                try
                {
                    request = AdsAmsHeader.Parse(frame);
                }
                catch (Exception)
                {
                    return;
                }

                var body = frame.AsSpan(AdsConstants.AmsHeaderLength).ToArray();
                var responseBody = AdsSlaveHandler.Handle(Model, request.CommandId, body);

                if (Model.DropNextResponses > 0)
                {
                    Interlocked.Decrement(ref Model.DropNextResponses);
                    continue;
                }

                if (!await TryWriteAsync(stream, WrapResponse(request, responseBody), ct).ConfigureAwait(false))
                    return;

                if (Model.CloseAfterNextResponse)
                {
                    Model.CloseAfterNextResponse = false;
                    return;
                }
            }
        }
    }

    /// <summary>读 6 字节 AMS/TCP 头（reserved + length），再按 length 读完整的 AMS 帧。</summary>
    private static async Task<byte[]?> ReadFrameAsync(NetworkStream stream, CancellationToken ct)
    {
        try
        {
            var header = new byte[AdsConstants.AmsTcpHeaderLength];
            if (!await ReadExactAsync(stream, header, ct).ConfigureAwait(false)) return null;

            var reserved = BinaryPrimitives.ReadUInt16LittleEndian(header);
            if (reserved != 0) return null;

            var length = BinaryPrimitives.ReadUInt32LittleEndian(header.AsSpan(2, 4));
            if (length < AdsConstants.AmsHeaderLength || length > 1_000_000) return null;

            var frame = new byte[(int)length];
            return await ReadExactAsync(stream, frame, ct).ConfigureAwait(false) ? frame : null;
        }
        catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException or IOException)
        {
            return null;
        }
    }

    private static async Task<bool> ReadExactAsync(NetworkStream stream, byte[] buffer, CancellationToken ct)
    {
        var read = 0;
        while (read < buffer.Length)
        {
            var n = await stream.ReadAsync(buffer.AsMemory(read), ct).ConfigureAwait(false);
            if (n == 0) return false;
            read += n;
        }

        return true;
    }

    private static byte[] WrapResponse(AmsHeader request, byte[] body)
    {
        // 响应 = 请求的 Target/Source 对调 + 响应位；其余字段（CommandId/InvokeId）回显。
        var ams = AdsAmsHeader.BuildRequest(
            request.SourceNetId, request.SourcePort,
            request.TargetNetId, request.TargetPort,
            request.CommandId, request.InvokeId, body);
        BinaryPrimitives.WriteUInt16LittleEndian(ams.AsSpan(18, 2), AdsConstants.StateFlagsResponse);

        var tcp = new byte[AdsConstants.AmsTcpHeaderLength + ams.Length];
        BinaryPrimitives.WriteUInt32LittleEndian(tcp.AsSpan(2, 4), (uint)ams.Length);
        ams.CopyTo(tcp, AdsConstants.AmsTcpHeaderLength);
        return tcp;
    }

    private static async Task<bool> TryWriteAsync(NetworkStream stream, byte[] data, CancellationToken ct)
    {
        try
        {
            await stream.WriteAsync(data, ct).ConfigureAwait(false);
            return true;
        }
        catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException or IOException)
        {
            return false;
        }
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
