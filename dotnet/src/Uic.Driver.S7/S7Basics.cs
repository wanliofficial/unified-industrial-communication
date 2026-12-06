using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.S7;

/// <summary>
/// S7 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 摊平链路字段的原因与 ModbusBasics 一致：单例池按「配置值相等」复用实例，直接持有可变的
/// <see cref="Channel"/> 会让比较穿过它的全部属性；摊平后只留真正影响「怎么连、怎么握手」的
/// 字段，改一个无关字段（如显示名）不会白白换掉一条连接。
///
/// Rack/Slot/RequestedPdu 来自设备标签且必须校验范围：现场最常见的故障就是把 S7-300 的 rack
/// 写成 9、或 pduSize 手滑填 1500。越界若被静默截断，设备会去连一个根本不存在的机架，现象是
/// 「连上了但读不出」，比直接报错难查得多——所以这里在构造期就拒绝，消息点名是哪个标签、合法
/// 范围是多少。
///
/// DeviceId 必须参与比较：否则两台只要机架/槽位相同的 PLC 就会被判等、复用同一个 <c>IDaq</c>，
/// 把「每设备一条会话、串行采集」的模型破坏成「两台 PLC 抢一条会话」。
/// </summary>
public sealed class S7Basics
{
    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }
    public int Port { get; init; } = 102;

    public int Rack { get; init; }
    public int Slot { get; init; } = 1;

    /// <summary>请求的 PDU 长度。PLC 只回它真正的上限，请求大一点、以回应为准比自己猜安全。</summary>
    public int RequestedPdu { get; init; } = 480;

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    public static S7Basics From(Device device, Channel channel) => new()
    {
        DeviceId = device.Id,
        Host = channel.Host,
        Port = channel.Port,
        Rack = ParseLabel(device, "rack", 0, 0, 7),
        Slot = ParseLabel(device, "slot", 1, 0, 31),
        RequestedPdu = ParseLabel(device, "pduSize", 480, 240, 960),
        ConnectTimeout = channel.ConnectTimeout,
    };

    /// <summary>
    /// 解析并校验设备级标签。取值越界时点名是哪个标签、给出合法范围——
    /// 截断会让设备去连一个不存在的机架，现象是「连上了但读不出」，比直接报错难查得多。
    /// </summary>
    private static int ParseLabel(Device device, string key, int fallback, int min, int max)
    {
        var raw = device.Label(key);
        if (raw is null) return fallback;

        if (!int.TryParse(raw, out var value) || value < min || value > max)
            throw new DriverException(ErrorKind.Unsupported, "s7", "open",
                $"labels.{key} must be {min}..{max}, got '{raw}'");

        return value;
    }

    /// <summary>
    /// 还原分帧层需要的通道视图。只带链路真正用到的字段：host/port/connectTimeout。
    /// 其余（并发、IdleTimeout 等）属于调度器，不该被分帧层看见。
    /// </summary>
    public Channel ToChannel()
    {
        return new Channel
        {
            Id = DeviceId,
            Protocol = "s7",
            Transport = "tcp",
            Host = Host,
            Port = Port,
            ConnectTimeout = ConnectTimeout,
        };
    }
}
