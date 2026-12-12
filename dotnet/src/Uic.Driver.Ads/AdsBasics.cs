using System.Globalization;
using Uic.Codec.Ads;
using Uic.Domain;

namespace Uic.Driver.Ads;

/// <summary>
/// ADS 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 与 FINS/Modbus 摊平链路字段的理由一致：单例池按「配置值相等」复用实例，直接持有
/// 可变的 <see cref="Channel"/> 会让比较穿过它的全部属性；摊平后只留真正影响「怎么连、
/// 发给哪个 AMS 端口」的字段。<see cref="DeviceId"/> 必须参与比较，否则两台地址相同的
/// PLC 会被判等、复用到同一条会话——把「每设备一条会话」破坏成「两台设备抢一条」。
///
/// AMS 有两侧 NetId：目标（PLC）与源（本机）。目标 NetId 必填；源 NetId 缺省由 host
/// 推成 <c>host.1.1</c>。源端口缺省取一个非常用端口，避免落在 851/852 这两个 TC3 runtime
/// 端口上——源端口撞上 runtime 端口会让路由把响应投回错误的服务。
/// </summary>
public sealed class AdsBasics
{
    private const string Protocol = "ads";

    /// <summary>缺省源 AMS 端口：不落 851/852，也不取 0（0 无法用于回程路由）。</summary>
    private const ushort DefaultSourcePort = 65534;

    /// <summary>TC3 PLC runtime 1 的 AMS 端口。</summary>
    private const ushort Tc3Runtime1Port = 851;

    /// <summary>TC3 PLC runtime 2 的 AMS 端口。</summary>
    private const ushort Tc3Runtime2Port = 852;

    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }
    public int Port { get; init; } = AdsConstants.DefaultPort;

    /// <summary>目标 AMS NetId（PLC），6 字节。写入 AMS 头 Target NetId。</summary>
    public byte[] TargetNetId { get; init; } = new byte[6];

    /// <summary>目标 AMS 端口，写入 AMS 头 Target Port。TC3 runtime1=851，runtime2=852。</summary>
    public ushort TargetPort { get; init; } = Tc3Runtime1Port;

    /// <summary>源 AMS NetId（本机），6 字节。写入 AMS 头 Source NetId。</summary>
    public byte[] SourceNetId { get; init; } = new byte[6];

    /// <summary>源 AMS 端口，写入 AMS 头 Source Port。默认 65534。</summary>
    public ushort SourcePort { get; init; } = DefaultSourcePort;

    /// <summary>单次 ADS 请求的时延预算（沿用通道超时）。</summary>
    public TimeSpan Timeout { get; init; } = TimeSpan.FromSeconds(3);

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    /// <summary>从 <see cref="Device"/>/<see cref="Channel"/> 解析运行时配置。非法标签在构造期拒绝。</summary>
    public static AdsBasics From(Device device, Channel channel)
    {
        var host = (channel.Host ?? string.Empty).Trim();
        if (host.Length == 0)
            throw DriverException.Unsupported(Protocol, "open",
                "channel.host is required for ADS/AMS/TCP");

        var targetNetId = AdsNetId.ToBytes(
            RequiredLabel(device, "targetNetId",
                "AMS NetId of the PLC, e.g. 172.16.17.10.1.1"));

        var sourceNetId = DeriveOrParseSourceNetId(device, host);

        var targetPort = (ushort)ParseNumber(device, "targetPort", Tc3Runtime1Port, 1, 65535);
        var sourcePort = (ushort)ParseNumber(device, "sourcePort", DefaultSourcePort, 1, 65535);
        if (sourcePort is Tc3Runtime1Port or Tc3Runtime2Port)
            throw DriverException.Unsupported(Protocol, "open",
                $"labels.sourcePort must not be a TC3 runtime port ({Tc3Runtime1Port}/{Tc3Runtime2Port}), got {sourcePort}");

        return new AdsBasics
        {
            DeviceId = device.Id,
            Host = host,
            Port = ResolvePort(channel),
            TargetNetId = targetNetId,
            TargetPort = targetPort,
            SourceNetId = sourceNetId,
            SourcePort = sourcePort,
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

    private static byte[] DeriveOrParseSourceNetId(Device device, string host)
    {
        var explicitNetId = device.Label("sourceNetId");
        if (explicitNetId is not null) return AdsNetId.ToBytes(explicitNetId);

        // 缺省：host 必须是四段 IPv4，才能补成 host.1.1；主机名无法如此推导。
        var parts = host.Split('.');
        if (parts.Length == 4 && parts.All(p => byte.TryParse(p, out _)))
            return AdsNetId.ToBytes(host + ".1.1");

        throw DriverException.Unsupported(Protocol, "open",
            $"labels.sourceNetId is required when host '{host}' is not a dotted IPv4 address");
    }

    private static string RequiredLabel(Device device, string key, string hint)
    {
        var raw = device.Label(key);
        if (raw is null)
            throw DriverException.Unsupported(Protocol, "open",
                $"labels.{key} is required for ADS ({hint})");

        return raw;
    }

    private static int ParseNumber(Device device, string key, int fallback, int min, int max)
    {
        var raw = device.Label(key);
        if (raw is null) return fallback;

        if (!TryParseNumber(raw, out var value) || value < min || value > max)
            throw DriverException.Unsupported(Protocol, "open",
                $"labels.{key} must be {min}..{max}, got '{raw}'");

        return value;
    }

    private static int ResolvePort(Channel channel)
    {
        if (channel.Port == 0) return AdsConstants.DefaultPort;

        if (channel.Port is < 1 or > 65535)
            throw DriverException.Unsupported(Protocol, "open",
                $"channel.port must be 0..65535, got {channel.Port}");

        return channel.Port;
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
}