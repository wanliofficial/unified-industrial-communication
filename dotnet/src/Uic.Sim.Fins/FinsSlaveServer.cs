using System.Net;

namespace Uic.Sim.Fins;

/// <summary>
/// FINS 从站聚合：在 loopback 的同一数字端口上同时启动 TCP 与 UDP 适配器。
///
/// TCP/UDP 是两个独立协议号，可以绑定同一个端口；<c>port=0</c> 时先让 TCP 绑定
/// 拿到实际端口，再让 UDP 绑定同一端口，测试端只需记住一个端口。
/// </summary>
public sealed class FinsSlaveServer : IAsyncDisposable
{
    private readonly FinsTcpSlaveServer _tcp;
    private readonly FinsUdpSlaveServer _udp;

    private FinsSlaveServer(FinsTcpSlaveServer tcp, FinsUdpSlaveServer udp, FinsSlaveModel model)
    {
        _tcp = tcp;
        _udp = udp;
        Model = model;
    }

    public static FinsSlaveServer Start(int port, FinsSlaveModel model)
    {
        var tcp = new FinsTcpSlaveServer(IPAddress.Loopback, port, model);
        tcp.Start();

        FinsUdpSlaveServer udp;
        try
        {
            udp = new FinsUdpSlaveServer(IPAddress.Loopback, tcp.Port, model);
            udp.Start();
        }
        catch
        {
            tcp.DisposeAsync().AsTask().GetAwaiter().GetResult();
            throw;
        }

        return new FinsSlaveServer(tcp, udp, model);
    }

    public int Port => _tcp.Port;

    /// <summary>已完成的 TCP 节点握手次数（UDP 无握手）。</summary>
    public int TcpHandshakeCount => _tcp.HandshakeCount;

    public FinsSlaveModel Model { get; }

    public async ValueTask DisposeAsync()
    {
        await _udp.DisposeAsync().ConfigureAwait(false);
        await _tcp.DisposeAsync().ConfigureAwait(false);
    }
}
