using System.Net;
using System.Net.Sockets;

namespace Uic.Sim.EipCip;

/// <summary>
/// UDP 裸 CIP 从站（本项目约定的 UCMM 路径，2222）：收一条裸 CIP 报文、回一条裸响应，
/// 没有 24 字节封装头、也没有会话句柄。
///
/// 与 TCP 从站共用同一个 <see cref="EipSlaveModel"/>：两条路径看到的是同一份标签与 Identity，
/// 「不建会话也能读一点」才是真的在读同一台设备，而不是另开一个假数据源。
/// </summary>
public sealed class EipUdpSlaveServer : IAsyncDisposable
{
    private readonly UdpClient _udp;
    private readonly EipSlaveModel _model;
    private readonly CancellationTokenSource _cts = new();
    private Task? _loop;
    private int _closed;

    public EipUdpSlaveServer(IPAddress address, int port, EipSlaveModel model)
    {
        _udp = new UdpClient(new IPEndPoint(address, port));
        _model = model;
    }

    public EipSlaveModel Model => _model;

    public int Port => ((IPEndPoint)_udp.Client.LocalEndPoint!).Port;

    public void Start() => _loop = Task.Run(() => LoopAsync(_cts.Token));

    private async Task LoopAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            UdpReceiveResult received;
            try
            {
                received = await _udp.ReceiveAsync(ct).ConfigureAwait(false);
            }
            catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException)
            {
                return;
            }

            byte[] reply;
            try
            {
                reply = EipSlaveHandler.Handle(_model, received.Buffer);
            }
            catch (Uic.Driver.DriverException)
            {
                // 坏报文照协议回一条错误响应（数据报本身是完整边界，不影响后续报文）。
                reply = new byte[] { 0x80, 0x00, 0x03, 0x00 };
            }

            try
            {
                await _udp.SendAsync(reply, received.RemoteEndPoint, ct).ConfigureAwait(false);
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

        if (_loop is not null)
        {
            try { await _loop.ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
        }

        _cts.Dispose();
    }
}