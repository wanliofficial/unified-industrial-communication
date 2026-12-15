using Uic.Codec.S7;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.S7;

/// <summary>
/// Fetch/Write 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 摊平链路字段的原因与 <see cref="S7Basics"/> 一致：单例池按「配置值相等」复用实例，
/// 直接持有可变的 <see cref="Channel"/> 会让比较穿过它的全部属性；摊平后只留真正影响
/// 「怎么连」的字段，改一个无关字段（如显示名）不会白白换掉一条连接。
///
/// 与 S7 的差别：Fetch/Write **没有握手**，所以没有 rack/slot/pduSize 这些协商参数。
/// 唯一可配的是端口——协议本身不约束端口（默认 102），现场有把 CP 配到别的端口的。
///
/// DeviceId 必须参与比较：否则两台只要 host/port 相同的 PLC 就会被判等、复用同一个
/// <c>IDaq</c>，把「每设备一条会话、串行采集」的模型破坏成「两台 PLC 抢一条会话」。
/// </summary>
public sealed class FetchWriteBasics
{
    /// <summary>协议默认端口。Fetch/Write 走 CP 的 102 端口，与 S7comm 同口。</summary>
    public const int DefaultPort = 102;

    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }
    public int Port { get; init; } = DefaultPort;

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    public static FetchWriteBasics From(Device device, Channel channel) => new()
    {
        DeviceId = device.Id,
        Host = channel.Host,
        Port = ResolvePort(channel),
        ConnectTimeout = channel.ConnectTimeout,
    };

    /// <summary>
    /// 端口解析。<c>Channel.Port == 0</c> 表示「配置里没写」——UI 与手写 JSON 都可能是这样，
    /// 直接拿去连会得到「端口 0」，现象是连不上而不是「配置缺字段」。所以这里兜默认值，
    /// 并把越界端口挡在连接之前。
    /// </summary>
    private static int ResolvePort(Channel channel)
    {
        if (channel.Port == 0) return DefaultPort;

        if (channel.Port is < 1 or > 65535)
            throw new DriverException(ErrorKind.Unsupported, Protocol, "open",
                $"channel.port must be 1..65535, got {channel.Port}");

        return channel.Port;
    }

    /// <summary>
    /// 解析 <c>addressName</c>。文法与 <c>s7</c> 驱动一致（<c>area:offset[.bit]</c>），
    /// 但区名只有 <c>db&lt;n&gt;</c> / <c>m</c> / <c>i</c> / <c>q</c>——T/C 的 ORG ID
    /// 未在官方 16 字节头文档中定义，明确拒绝而不是猜一个可能被当成别的区的编码。
    /// </summary>
    public FetchWriteAddress ParseAddress(string? addressName)
        => FetchWriteAddress.Parse(addressName, Protocol);

    public const string Protocol = "siemens-fetch-write";

    /// <summary>
    /// 还原分帧层需要的通道视图。只带链路真正用到的字段：host/port/connectTimeout。
    /// </summary>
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
