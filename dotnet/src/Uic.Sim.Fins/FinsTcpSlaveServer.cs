using System.Net;
using System.Net.Sockets;
using Uic.Codec.Fins;

namespace Uic.Sim.Fins;

/// <summary>
/// FINS/TCP 从站适配器：每条连接先做一次 W421 节点地址握手，再循环处理 command-2 FINS 帧。
///
/// 一条连接只握手一次；断线后客户端重连会重新握手。读取按外层 length 精确拼帧，
/// 所以调用端分片写不会把一帧拆成两条请求。
/// </summary>
public sealed class FinsTcpSlaveServer : IAsyncDisposable
{
    private const int HeaderLength = 16;
    private const uint AutoAllocatedClientNode = 0xC8;
    private const uint FrameSendErrorCode = 0x00000001;

    private readonly TcpListener _listener;
    private readonly FinsSlaveModel _model;
    private readonly CancellationTokenSource _cts = new();
    private readonly List<Task> _clients = new();
    private Task? _acceptLoop;
    private int _closed;
    private int _handshakes;

    public FinsTcpSlaveServer(IPAddress address, int port, FinsSlaveModel model)
    {
        _listener = new TcpListener(address, port);
        _model = model;
    }

    public int Port => ((IPEndPoint)_listener.LocalEndpoint).Port;

    /// <summary>已完成的节点地址握手次数。用例据此断言「断线后确实重新握手」。</summary>
    public int HandshakeCount => Volatile.Read(ref _handshakes);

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

            if (!await HandshakeAsync(stream, ct).ConfigureAwait(false)) return;

            while (!ct.IsCancellationRequested)
            {
                var frame = await ReadFrameAsync(stream, ct).ConfigureAwait(false);
                if (frame is null) return;

                FinsTcpPacket packet;
                try
                {
                    packet = FinsTcpFrame.Parse(frame);
                }
                catch (Exception)
                {
                    await NotifyAndCloseAsync(stream, ct).ConfigureAwait(false);
                    return;
                }

                // Frame Send Error Notification 是客户端单方面通知；收到即结束连接。
                if (packet.Command == FinsTcpFrame.CommandFrameSendError) return;

                if (packet.Command != FinsTcpFrame.CommandFrameSend)
                {
                    await NotifyAndCloseAsync(stream, ct).ConfigureAwait(false);
                    return;
                }

                byte[] response;
                try
                {
                    response = FinsSlaveHandler.Handle(_model, packet.Payload);
                }
                catch (Exception)
                {
                    return;
                }

                if (_model.DropNextResponses > 0)
                {
                    Interlocked.Decrement(ref _model.DropNextResponses);
                    continue;
                }

                var envelope = FinsTcpFrame.Build(FinsTcpFrame.CommandFrameSend, 0, response);
                if (!await TryWriteAsync(stream, envelope, ct).ConfigureAwait(false)) return;

                if (_model.CloseTcpAfterNextResponse)
                {
                    _model.CloseTcpAfterNextResponse = false;
                    return;
                }
            }
        }
    }

    private async Task<bool> HandshakeAsync(NetworkStream stream, CancellationToken ct)
    {
        var frame = await ReadFrameAsync(stream, ct).ConfigureAwait(false);
        if (frame is null) return false;

        FinsTcpPacket packet;
        try
        {
            packet = FinsTcpFrame.Parse(frame);
        }
        catch (Exception)
        {
            return false;
        }

        if (packet.Command != FinsTcpFrame.CommandNodeAddressSendClient ||
            packet.ErrorCode != 0 ||
            packet.Payload.Length != 4)
        {
            await NotifyAndCloseAsync(stream, ct).ConfigureAwait(false);
            return false;
        }

        var requested = System.Buffers.Binary.BinaryPrimitives.ReadUInt32BigEndian(packet.Payload);
        var clientNode = requested == 0 ? AutoAllocatedClientNode : requested;
        var response = FinsTcpFrame.BuildNodeAddressResponse(clientNode, _model.NodeAddress);
        var written = await TryWriteAsync(stream, response, ct).ConfigureAwait(false);
        if (written) Interlocked.Increment(ref _handshakes);
        return written;
    }

    /// <summary>先读 16 字节外层头，再按 length 字段补齐 command/error/payload。</summary>
    private static async Task<byte[]?> ReadFrameAsync(NetworkStream stream, CancellationToken ct)
    {
        try
        {
            var header = new byte[HeaderLength];
            var read = 0;
            while (read < header.Length)
            {
                var n = await stream.ReadAsync(header.AsMemory(read), ct).ConfigureAwait(false);
                if (n == 0) return null;
                read += n;
            }

            var length = System.Buffers.Binary.BinaryPrimitives.ReadUInt32BigEndian(header.AsSpan(4));
            if (length < 8 || length > 1_000_000) return null;

            var frame = new byte[8 + (int)length];
            header.CopyTo(frame, 0);
            read = header.Length;

            while (read < frame.Length)
            {
                var n = await stream.ReadAsync(frame.AsMemory(read), ct).ConfigureAwait(false);
                if (n == 0) return null;
                read += n;
            }

            return frame;
        }
        catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException or IOException)
        {
            return null;
        }
    }

    private async Task NotifyAndCloseAsync(NetworkStream stream, CancellationToken ct)
    {
        var notification = FinsTcpFrame.Build(
            FinsTcpFrame.CommandFrameSendError, FrameSendErrorCode, ReadOnlySpan<byte>.Empty);
        await TryWriteAsync(stream, notification, ct).ConfigureAwait(false);
    }

    private async Task<bool> TryWriteAsync(NetworkStream stream, byte[] data, CancellationToken ct)
    {
        try
        {
            var chunk = _model.TcpResponseChunkBytes;
            if (chunk <= 0)
            {
                await stream.WriteAsync(data, ct).ConfigureAwait(false);
                return true;
            }

            var offset = 0;
            while (offset < data.Length)
            {
                var count = Math.Min(chunk, data.Length - offset);
                await stream.WriteAsync(data.AsMemory(offset, count), ct).ConfigureAwait(false);
                offset += count;
            }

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
