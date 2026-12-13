using System.Globalization;
using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Mitsubishi;

/// <summary>
/// MC 3E 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 与 Modbus/S7 摊平链路字段的理由一致：单例池按「配置值相等」复用实例，直接持有
/// 可变的 <see cref="Channel"/> 会让比较穿过它的全部属性；摊平后只留真正影响
/// 「怎么连、怎么组帧」的字段。改一个无关字段（如显示名）不会白白换掉一条连接。
///
/// <see cref="DeviceId"/> 必须参与比较：否则两台只要地址相同的 PLC 就会被判等、
/// 复用同一个 <c>IDaq</c>，把「每设备一条会话、串行采集」破坏成「两台设备抢一条会话」。
///
/// 站参数（网络号/PC 号/I/O 号/站号）来自设备标签并校验范围：现场最常见的故障是
/// 把多 CPU 的 PC 号写成 0（本该 0xFF）或 I/O 号填成十进制 1023 与十六进制 0x03FF 混淆。
/// 越界或非法写法的值若被静默截断，设备会去连一个不存在的站，现象是「连上了但读不出」。
/// </summary>
public sealed class MitsubishiBasics
{
    public const int DefaultPort = 5000;

    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }
    public int Port { get; init; } = DefaultPort;

    /// <summary>
    /// 线上编码。它是**连接属性**而不是点位属性：同一条通道要么全说二进制、要么全说 ASCII，
    /// 一个端口不会两种都答。放进单例键里，二进制与 ASCII 两条通道才不会共用同一个实例。
    /// </summary>
    public McEncoding Encoding { get; init; } = McEncoding.Binary;

    /// <summary>协议名（<c>mitsubishi-mc-3e</c> / <c>mitsubishi-mc-3e-ascii</c>），用于错误消息与分帧层。</summary>
    public string Protocol { get; init; } = McBinaryCodec.ProtocolName;

    public byte Network { get; init; } = McConstants.DefaultNetwork;
    public byte Pc { get; init; } = McConstants.DefaultPc;
    public ushort IoModule { get; init; } = McConstants.DefaultIoModule;
    public byte Station { get; init; } = McConstants.DefaultStation;
    public ushort MonitorTimer { get; init; } = McConstants.DefaultMonitorTimer;

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    public McStation ToStation() => new(Network, Pc, IoModule, Station, MonitorTimer);

    public IMcCodec Codec() => McCodecs.For(Encoding);

    /// <summary>从 <see cref="Device"/>/<see cref="Channel"/> 解析运行时配置。越界/非法标签在构造期拒绝。</summary>
    public static MitsubishiBasics From(Device device, Channel channel)
    {
        var encoding = ResolveEncoding(channel.Protocol);
        var protocol = McCodecs.ToProtocol(encoding);
        return new()
        {
            DeviceId = device.Id,
            Host = channel.Host,
            Port = ResolvePort(channel, protocol),
            Encoding = encoding,
            Protocol = protocol,
            Network = (byte)ParseLabel(device, "networkNo", McConstants.DefaultNetwork, 0, 0xFF, protocol),
            Pc = (byte)ParseLabel(device, "pcNo", McConstants.DefaultPc, 0, 0xFF, protocol),
            IoModule = (ushort)ParseLabel(device, "ioNo", McConstants.DefaultIoModule, 0, 0xFFFF, protocol),
            Station = (byte)ParseLabel(device, "stationNo", McConstants.DefaultStation, 0, 0xFF, protocol),
            MonitorTimer = (ushort)ParseLabel(device, "monitorTimer", McConstants.DefaultMonitorTimer, 0, 0xFFFF, protocol),
            ConnectTimeout = channel.ConnectTimeout,
        };
    }

    /// <summary>
    /// 通道上的协议名 → 编码。空协议名按二进制（驱动单测直接构造通道时的常态）；
    /// 别的协议名说明装配错了工厂，明确拒绝而不是猜一种编码发到线上。
    /// </summary>
    private static McEncoding ResolveEncoding(string? protocol)
    {
        if (string.IsNullOrEmpty(protocol)) return McEncoding.Binary;

        return McCodecs.FromProtocol(protocol)
            ?? throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                $"protocol '{protocol}' is not an MC 3E encoding " +
                $"({McBinaryCodec.ProtocolName} or {McAsciiCodec.ProtocolName})");
    }

    private static int ResolvePort(Channel channel, string protocol)
    {
        if (channel.Port == 0) return DefaultPort;

        if (channel.Port is < 1 or > 65535)
            throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                $"channel.port must be 1..65535, got {channel.Port}");

        return channel.Port;
    }

    /// <summary>
    /// 解析并校验设备级标签。取值越界时点名是哪个标签、给出合法范围；支持十进制与
    /// <c>0x</c>/<c>h</c> 十六进制——I/O 号在三菱手册里通常写作十六进制。
    /// </summary>
    private static int ParseLabel(
        Device device, string key, int fallback, int min, int max, string protocol)
    {
        var raw = device.Label(key);
        if (raw is null) return fallback;

        if (!TryParseNumber(raw, out var value) || value < min || value > max)
            throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                $"labels.{key} must be {min}..{max} (decimal, 0x-hex, or h-suffixed hex), got '{raw}'");

        return value;
    }

    private static bool TryParseNumber(string text, out int value)
    {
        value = 0;

        if (text.StartsWith("0x", StringComparison.OrdinalIgnoreCase))
            return int.TryParse(text.AsSpan(2), NumberStyles.AllowHexSpecifier, CultureInfo.InvariantCulture, out value);

        if (text.Length > 1 && text[^1] is 'h' or 'H')
            return int.TryParse(text.AsSpan(0, text.Length - 1), NumberStyles.AllowHexSpecifier, CultureInfo.InvariantCulture, out value);

        return int.TryParse(text, NumberStyles.Integer, CultureInfo.InvariantCulture, out value);
    }

    /// <summary>还原分帧层需要的通道视图。只带链路真正用到的字段。</summary>
    public Channel ToChannel() => new()
    {
        Id = DeviceId,
        Protocol = Protocol,
        Transport = "tcp",
        Host = Host,
        Port = Port,
        ConnectTimeout = ConnectTimeout,
    };
}