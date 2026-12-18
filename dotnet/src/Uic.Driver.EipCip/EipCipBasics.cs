using System.Globalization;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.EipCip;

/// <summary>
/// EtherNet/IP + CIP 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，
/// 交给 <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 与 Modbus/S7/MC 摊平链路字段的理由一致：单例池按「配置值相等」复用实例，摊平后只留
/// 真正影响「怎么连、怎么解析地址」的字段。改一个显示名不会白白换掉一条连接。
///
/// <see cref="DeviceId"/> 必须参与比较：否则两台地址相同的 PLC 会被判等、复用同一个
/// <c>IDaq</c>，把「每设备一条会话」破坏成「两台设备抢一条会话」。
///
/// <see cref="Dialect"/> 是设备标签 <c>dialect</c>（<c>symbolic</c>/<c>file</c>/<c>auto</c>）：
/// 标签方言决定 <c>addressName</c> 交给哪个解析器；<c>auto</c> 按形态猜测。
/// </summary>
public sealed class EipCipBasics
{
    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }

    /// <summary>TCP 显式信息端口（SendRRData）。默认 44818。</summary>
    public int Port { get; init; } = EipConstants.DefaultTcpPort;

    /// <summary>UDP 端口（本项目约定用于裸 CIP / UCMM 路径）。默认 2222。</summary>
    public int UdpPort { get; init; } = EipConstants.DefaultUdpPort;

    /// <summary>设备标签 <c>dialect</c> 的原文：<c>symbolic</c>/<c>file</c>/<c>omron</c>/<c>auto</c>（或空 = auto）。</summary>
    public string Dialect { get; init; } = "auto";

    /// <summary>协议名（<c>ethernet-ip-cip</c> / <c>omron-cip</c>），用于错误消息与单例键。</summary>
    public string ProtocolName { get; init; } = EipConstants.ProtocolName;

    /// <summary>
    /// 单标签读上限（字节）。0 = 用元素上限（<see cref="EipConstants.MaxReadElements"/>）。
    /// 欧姆龙取 1000；驱动按元素类型换算成元素上限。
    /// </summary>
    public int MaxReadBytes { get; init; }

    /// <summary>单标签写上限（字节）。0 = 用元素上限（<see cref="EipConstants.MaxWriteElements"/>）。</summary>
    public int MaxWriteBytes { get; init; }

    /// <summary>
    /// 是否支持 Logix 模板对象（Class 0x6C）解析 UDT。欧姆龙 NJ/NX 的用户自定义结构体
    /// 不走该对象，故为 false：驱动的 UDT 读/写一律明确拒绝，而不是假装能解析。
    /// </summary>
    public bool SupportsStructTemplates { get; init; } = true;

    /// <summary>
    /// CIP 显式信息传输方式：<c>unconnected</c>（SendRRData，缺省）或 <c>connected</c>
    /// （ForwardOpen + SendUnitData）。连接建立/包大小协商在 <c>EipCipDaq.EnsureSessionAsync</c>。
    /// </summary>
    public string Transport { get; init; } = EipCipDaq.TransportUnconnected;

    /// <summary>背板槽号：0 = 本地控制器（也走 port=1/slot=0 的 Port Segment），&gt;0 = 远程机架槽位。</summary>
    public int Slot { get; init; }

    /// <summary>是否启用 LargeForwardOpen 大包（4000B）；失败由驱动回退标准 ForwardOpen（500B）。</summary>
    public bool LargePacket { get; init; }

    /// <summary>协商包大小的目标值：大包配置取 LargePacketBytes，否则取 DefaultPacketBytes。</summary>
    public int PacketBytes => LargePacket ? EipConstants.LargePacketBytes : EipConstants.DefaultPacketBytes;

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    /// <summary>
    /// 从 <see cref="Device"/>/<see cref="Channel"/> 解析运行时配置。非法标签在构造期拒绝。
    /// <paramref name="protocolName"/> 由工厂传入（<c>ethernet-ip-cip</c> 或 <c>omron-cip</c>），
    /// 决定协议名、标签方言缺省值与欧姆龙字节上限/UDT 支持。
    /// </summary>
    public static EipCipBasics From(Device device, Channel channel, string protocolName = EipConstants.ProtocolName)
    {
        var omron = string.Equals(protocolName, OmronCipConstants.ProtocolName, StringComparison.Ordinal);
        return new()
        {
            DeviceId = device.Id,
            Host = channel.Host,
            Port = ResolvePort(channel.Port, EipConstants.DefaultTcpPort, protocolName),
            UdpPort = ParseLabel(device, "udpPort", EipConstants.DefaultUdpPort, 1, 65535, protocolName),
            Dialect = ParseDialect(device.Label("dialect"), omron, protocolName),
            Transport = ParseTransport(device.Label("transport"), protocolName),
            Slot = ParseLabel(device, "slot", 0, 0, byte.MaxValue, protocolName),
            LargePacket = ParseBool(device.Label("largePacket"), protocolName),
            ConnectTimeout = channel.ConnectTimeout,
            ProtocolName = protocolName,
            MaxReadBytes = ParseLabel(device, "maxReadBytes",
                omron ? OmronCipConstants.MaxReadBytes : 0, 0, int.MaxValue, protocolName),
            MaxWriteBytes = ParseLabel(device, "maxWriteBytes",
                omron ? OmronCipConstants.MaxWriteBytes : 0, 0, int.MaxValue, protocolName),
            SupportsStructTemplates = !omron,
        };
    }

    /// <summary>还原分帧层需要的 TCP 通道视图。只带链路真正用到的字段。</summary>
    public Channel ToChannel() => new()
    {
        Id = DeviceId,
        Protocol = EipConstants.ProtocolName,
        Transport = "tcp",
        Host = Host,
        Port = Port,
        ConnectTimeout = ConnectTimeout,
    };

    /// <summary>还原 UCMM（裸 CIP）路径的 UDP 通道视图。</summary>
    public Channel ToUdpChannel() => new()
    {
        Id = DeviceId,
        Protocol = EipConstants.ProtocolName,
        Transport = "udp",
        Host = Host,
        Port = UdpPort,
        ConnectTimeout = ConnectTimeout,
    };

    /// <summary>通道端口 0 视为未配置、回落标准端口；非 0 则校验范围。</summary>
    private static int ResolvePort(int port, int fallback, string protocol)
    {
        if (port == 0) return fallback;
        if (port is < 1 or > 65535)
            throw DriverException.Unsupported(protocol, "open",
                $"channel.port must be 1..65535, got {port}");
        return port;
    }

    private static string ParseDialect(string? raw, bool omron, string protocol)
    {
        if (string.IsNullOrWhiteSpace(raw)) return omron ? "omron" : "auto";

        var value = raw.Trim().ToLowerInvariant();
        if (value is "auto" or "symbolic" or "file" or "omron") return value;

        throw DriverException.Unsupported(protocol, "open",
            $"labels.dialect must be auto|symbolic|file|omron, got '{raw}'");
    }

    private static string ParseTransport(string? raw, string protocol)
    {
        if (string.IsNullOrWhiteSpace(raw)) return EipCipDaq.TransportUnconnected;

        var value = raw.Trim().ToLowerInvariant();
        if (value is EipCipDaq.TransportUnconnected or EipCipDaq.TransportConnected) return value;

        throw DriverException.Address(protocol, "open",
            $"labels.transport must be unconnected|connected, got '{raw}'");
    }

    private static bool ParseBool(string? raw, string protocol)
    {
        if (string.IsNullOrWhiteSpace(raw)) return false;
        if (bool.TryParse(raw.Trim(), out var value)) return value;

        throw DriverException.Unsupported(protocol, "open",
            $"labels.largePacket must be true|false, got '{raw}'");
    }

    private static int ParseLabel(Device device, string key, int fallback, int min, int max, string protocol)
    {
        var raw = device.Label(key);
        if (raw is null) return fallback;

        if (!int.TryParse(raw, NumberStyles.Integer, CultureInfo.InvariantCulture, out var value) ||
            value < min || value > max)
            throw DriverException.Unsupported(protocol, "open",
                $"labels.{key} must be {min}..{max} (decimal), got '{raw}'");

        return value;
    }
}