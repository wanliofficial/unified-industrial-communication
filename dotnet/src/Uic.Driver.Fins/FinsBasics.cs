using System.Globalization;
using Uic.Codec.Fins;
using Uic.Domain;

namespace Uic.Driver.Fins;

/// <summary>
/// FINS 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 与 Modbus/S7/BACnet 摊平链路字段的理由一致：单例池按「配置值相等」复用实例，
/// 直接持有可变的 <see cref="Channel"/> 会让比较穿过它的全部属性；摊平后只留真正
/// 影响「怎么连、发给哪个节点」的字段。改一个无关字段（如显示名）不会白白换掉一条连接。
///
/// <see cref="DeviceId"/> 必须参与比较：否则两台只要地址相同的 PLC 就会被判等、
/// 复用同一个 <c>IDaq</c>，把「每设备一条会话、串行采集」破坏成「两台设备抢一条会话」。
///
/// 节点标签是 FINS 最有现场特征的一类配置错误：<c>targetNode</c> 必填（决定 DA1），
/// <c>sourceNode</c> 在 UDP 上必填、TCP 上 0 表示请服务端自动分配。越界值若被静默
/// 截断，会去连一个不存在的 FINS 节点——现象是「握手成功但每个点位都超时」。
/// </summary>
public sealed class FinsBasics
{
    private const string Protocol = "fins";

    /// <summary>FINS 节点地址是 1 字节：0 只用于 TCP 自动分配请求，255 保留。</summary>
    private const int MaxNode = 254;

    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }

    /// <summary>tcp | udp。同一 <c>fins</c> 协议由 transport 选择外层封装。</summary>
    public string Transport { get; init; } = "tcp";
    public int Port { get; init; } = FinsConstants.DefaultPort;

    /// <summary>PLC 的 FINS 节点地址，写入 DA1。必填 1..254。</summary>
    public byte TargetNode { get; init; }

    /// <summary>
    /// 本机 FINS 节点地址，写入 SA1。UDP 必填 1..254；TCP 缺省 0 表示请求服务端
    /// 自动分配，也可显式给 1..254。
    /// </summary>
    public byte SourceNode { get; init; }

    /// <summary>单次请求的时延预算（UDP 收发与 TCP 响应等待共用）。</summary>
    public TimeSpan Timeout { get; init; } = TimeSpan.FromSeconds(1);

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    /// <summary>从 <see cref="Device"/>/<see cref="Channel"/> 解析运行时配置。非法标签在构造期拒绝。</summary>
    public static FinsBasics From(Device device, Channel channel)
    {
        var transport = ParseTransport(channel.Transport);

        var targetNode = ParseNode(device, "targetNode", min: 1, required: true);
        var sourceNode = transport == "udp"
            ? ParseNode(device, "sourceNode", min: 1, required: true)
            : ParseNode(device, "sourceNode", min: 0, required: false);

        return new FinsBasics
        {
            DeviceId = device.Id,
            Host = channel.Host,
            Transport = transport,
            Port = ResolvePort(channel),
            TargetNode = targetNode,
            SourceNode = sourceNode,
            Timeout = channel.Timeout,
            ConnectTimeout = channel.ConnectTimeout,
        };
    }

    /// <summary>还原分帧层需要的通道视图。只带链路真正用到的字段。</summary>
    public Channel ToChannel() => new()
    {
        Id = DeviceId,
        Protocol = Protocol,
        Transport = Transport,
        Host = Host,
        Port = Port,
        Timeout = Timeout,
        ConnectTimeout = ConnectTimeout,
    };

    private static string ParseTransport(string? raw)
    {
        var transport = (raw ?? string.Empty).Trim().ToLowerInvariant();
        return transport switch
        {
            "tcp" => "tcp",
            "udp" => "udp",
            _ => throw DriverException.Unsupported(Protocol, "open",
                $"channel.transport must be tcp|udp for FINS, got '{raw}'"),
        };
    }

    private static int ResolvePort(Channel channel)
    {
        if (channel.Port == 0) return FinsConstants.DefaultPort;

        if (channel.Port is < 1 or > 65535)
            throw DriverException.Unsupported(Protocol, "open",
                $"channel.port must be 0..65535, got {channel.Port}");

        return channel.Port;
    }

    private static byte ParseNode(Device device, string key, int min, bool required)
    {
        var raw = device.Label(key);
        if (raw is null)
        {
            if (required)
                throw DriverException.Unsupported(Protocol, "open",
                    $"labels.{key} is required for FINS; expected {min}..{MaxNode}");

            return 0;
        }

        if (!TryParseNumber(raw, out var value) || value < min || value > MaxNode)
            throw DriverException.Unsupported(Protocol, "open",
                $"labels.{key} must be {min}..{MaxNode} (decimal, 0x-hex, or h-suffixed hex), " +
                $"got '{raw}'");

        return (byte)value;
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
