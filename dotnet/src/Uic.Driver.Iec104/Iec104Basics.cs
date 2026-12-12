using Uic.Codec.Iec104;
using Uic.Domain;

namespace Uic.Driver.Iec104;

/// <summary>
/// IEC 104 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// IEC 104 只走 TCP（网关=控制站，RTU=受控站），端口默认 2404。摊平字段的理由与
/// 其它驱动一致：单例池按值比较，直接持有可变的 Channel 会让显示名等无关字段
/// 也参与判等。DeviceId 必须参与比较，否则两台同 IP 的 RTU 会复用同一会话。
/// </summary>
public sealed class Iec104Basics
{
    private const string Protocol = "iec104";

    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }
    public int Port { get; init; } = Iec104Constants.DefaultPort;
    public TimeSpan Timeout { get; init; } = TimeSpan.FromSeconds(1);
    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    /// <summary>从设备/通道解析运行时配置；非法 transport/端口/主机在构造期拒绝。</summary>
    public static Iec104Basics From(Device device, Channel channel)
    {
        var transport = (channel.Transport ?? string.Empty).Trim().ToLowerInvariant();
        if (transport != "tcp")
            throw DriverException.Unsupported(Protocol, "open",
                $"channel.transport must be tcp for IEC 104, got '{channel.Transport}'");

        var host = (channel.Host ?? string.Empty).Trim();
        if (host.Length == 0)
            throw DriverException.Unsupported(Protocol, "open",
                "channel.host is required for IEC 104");

        var port = channel.Port == 0 ? Iec104Constants.DefaultPort : channel.Port;
        if (port is < 1 or > 65535)
            throw DriverException.Unsupported(Protocol, "open",
                $"channel.port must be 0..65535, got {channel.Port}");

        return new Iec104Basics
        {
            DeviceId = device.Id,
            Host = host,
            Port = port,
            Timeout = channel.Timeout,
            ConnectTimeout = channel.ConnectTimeout,
        };
    }

    /// <summary>还原分帧层需要的通道视图。只带链路真正用到的字段。</summary>
    public Channel ToChannel() => new()
    {
        Id = DeviceId,
        Protocol = Protocol,
        Transport = "tcp",
        Host = Host,
        Port = Port,
        Timeout = Timeout,
        ConnectTimeout = ConnectTimeout,
    };
}
