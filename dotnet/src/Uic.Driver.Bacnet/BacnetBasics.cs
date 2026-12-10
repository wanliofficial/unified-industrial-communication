using Uic.Codec.Bacnet;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Bacnet;

/// <summary>
/// BACnet 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 摊平链路字段的原因与 Modbus/S7 一致：单例池按「配置值相等」复用实例，直接持有可变的
/// <see cref="Channel"/> 会让比较穿过它的全部属性；摊平后只留真正影响「怎么连、等多久」的
/// 字段，改一个无关字段（如显示名）不会白白换掉一条链路。
///
/// deviceInstance 是设备级标签且必须校验范围（-1..4194303，22 位线上字段）。-1 是
/// 「没配、不核对实例号」的哨兵值，必须接受；越界或非数字若被静默截断，设备会去核对一台
/// 根本不存在的实例，现象是「Who-Is 发了但永远等不到我要的那台 I-Am」，比当场报错难查得多。
///
/// DeviceId 必须参与比较：否则两台只要实例号相同的设备会被判等、复用同一个 <c>IDaq</c>。
/// </summary>
public sealed class BacnetBasics
{
    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }
    public int Port { get; init; } = 47808;

    /// <summary>-1 表示「没配、不核对实例号」；否则探活时只接受该实例的 I-Am。</summary>
    public int DeviceInstance { get; init; } = -1;

    /// <summary>单次请求的时延预算（Who-Is 与 ReadProperty/WriteProperty 共用）。</summary>
    public TimeSpan Timeout { get; init; } = TimeSpan.FromSeconds(1);

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    /// <summary>
    /// ReadPropertyMultiple 策略：<c>auto</c>（默认，同对象多点就批量，设备拒绝则逐点回退）、
    /// <c>off</c>（永不批量，逐点 ReadProperty）、<c>require</c>（只用 RPM，不支持即失败）。
    /// 参与单例比较：两套配置在是否批量上不同，不能判等复用同一个 <see cref="IDaq"/>。
    /// </summary>
    public string RpmMode { get; init; } = "auto";

    public static BacnetBasics From(Device device, Channel channel) => new()
    {
        DeviceId = device.Id,
        Host = channel.Host,
        Port = channel.Port,
        DeviceInstance = ParseLabel(device, "deviceInstance", -1, -1, BacnetObjectId.MaxInstance),
        Timeout = channel.Timeout,
        ConnectTimeout = channel.ConnectTimeout,
        RpmMode = ParseRpmMode(device),
    };

    /// <summary>
    /// 解析 <c>labels.rpm</c>。只接受 off/auto/require；拼错时明确报错，
    /// 不能静默回退到默认值——否则「想强制 RPM」的配置会悄悄变成逐点读而无人察觉。
    /// </summary>
    private static string ParseRpmMode(Device device)
    {
        var raw = device.Label("rpm");
        if (raw is null) return "auto";

        var mode = raw.Trim().ToLowerInvariant();
        return mode switch
        {
            "off" or "auto" or "require" => mode,
            _ => throw DriverException.Unsupported("bacnet", "open",
                $"labels.rpm must be off|auto|require, got '{raw}'"),
        };
    }

    /// <summary>
    /// 解析并校验设备级标签。越界/非数字时点名是哪个标签、给出合法范围——
    /// 截断会让设备去核对一个不存在的实例，现象是「发了 Who-Is 却等不到」，比直接报错难查。
    /// </summary>
    private static int ParseLabel(Device device, string key, int fallback, int min, int max)
    {
        var raw = device.Label(key);
        if (raw is null) return fallback;

        if (!int.TryParse(raw, out var value) || value < min || value > max)
            throw DriverException.Unsupported("bacnet", "open",
                $"labels.{key} must be {min}..{max}, got '{raw}'");

        return value;
    }

    /// <summary>
    /// 还原分帧层需要的通道视图。BACnet/IP 走 UDP；Timeout 是驱动的请求预算，
    /// ConnectTimeout 交给 UDP 字节流的读超时。其余字段属于调度器，不该被分帧层看见。
    /// </summary>
    public Channel ToChannel()
    {
        return new Channel
        {
            Id = DeviceId,
            Protocol = "bacnet",
            Transport = "udp",
            Host = Host,
            Port = Port,
            Timeout = Timeout,
            ConnectTimeout = ConnectTimeout,
        };
    }
}