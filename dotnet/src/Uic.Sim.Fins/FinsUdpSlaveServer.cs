using System.Net;
using System.Net.Sockets;

namespace Uic.Sim.Fins;

/// <summary>
/// FINS/UDP 从站适配器：一个 datagram 是一条完整 FINS frame，处理后原路回一个 datagram。
/// 无握手、无会话；响应头由 handler 交换请求的 DA/SA 得到。
/// </summary>
public sealed class FinsUdpSlaveServer : IAsyncDisposable
{
    private readonly UdpClient _udp;
    private readonly FinsSlaveModel _model;
    private readonly CancellationTokenSource _cts = new();
    private Task? _receiveLoop;
    private int _closed;

    public FinsUdpSlaveServer(IPAddress address, int port, FinsSlaveModel model)
    {
        _udp = new UdpClient(new IPEndPoint(address, port));
        _model = model;
    }

    public int Port => ((IPEndPoint)_udp.Client.LocalEndPoint!).Port;

    public void Start() => _receiveLoop = Task.Run(() => ReceiveLoopAsync(_cts.Token));

    private async Task ReceiveLoopAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            UdpReceiveResult result;
            try
            {
                result = await _udp.ReceiveAsync(ct).ConfigureAwait(false);
            }
            catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException)
            {
                return;
            }

            byte[] response;
            try
            {
                response = FinsSlaveHandler.Handle(_model, result.Buffer);
            }
            catch (Exception)
            {
                continue;
            }

            if (_model.DropNextResponses > 0)
            {
                Interlocked.Decrement(ref _model.DropNextResponses);
                continue;
            }

            try
            {
                await _udp.SendAsync(response, result.RemoteEndPoint, ct).ConfigureAwait(false);
            }
            catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException)
            {
                return;
            }
        }
    }

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _closed, 1) != 0) return;

        await _cts.CancelAsync().ConfigureAwait(false);
        _udp.Dispose();

        if (_receiveLoop is not null)
        {
            try { await _receiveLoop.ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
        }

        _cts.Dispose();
    }
}
