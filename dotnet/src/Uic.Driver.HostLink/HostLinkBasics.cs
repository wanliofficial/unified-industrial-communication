using System.Globalization;
using Uic.Codec.HostLink;
using Uic.Domain;

namespace Uic.Driver.HostLink;

/// <summary>
/// OMRON Host Link 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，
/// 交给 <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 与其它协议摊平链路字段的理由一致：单例池按「配置值相等」复用实例，直接持有可变的
/// <see cref="Channel"/> 会让比较穿过它的全部属性。摊平后只留真正影响
/// 「怎么连、发给哪个单元」的字段。
///
/// <see cref="DeviceId"/> 必须参与比较：否则两台只要单元号相同的 PLC 就会被判等、
/// 复用同一个 <c>IDaq</c>，把「每设备一条会话」破坏成「两台设备抢一条串口」。
///
/// <see cref="Mode"/> 决定负载格式：<c>fins</c>（FA 帧，支持位与全部内存区）或
/// <c>cmode</c>（RR/RD/WR/WD，只有字访问、只有 CIO/DM）。两者共用同一套 ASCII 外壳，
/// 但命令语义完全不同——放进同一个实例键里，改一个 <c>mode</c> 就必须换一条会话。
/// </summary>
public sealed class HostLinkBasics
{
    private const string Protocol = HostLinkConstants.ProtocolName;

    /// <summary>单次请求的时延预算：整次「发一帧 + 收一帧」共用。</summary>
    public TimeSpan Timeout { get; init; } = TimeSpan.FromSeconds(1);

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }

    /// <summary>serial | tcp。Host Link 既走 RS-232/422，也常经串口服务器转 TCP。</summary>
    public string Transport { get; init; } = "serial";

    public int Port { get; init; }
    public SerialOptions? Serial { get; init; }

    /// <summary>PLC 的 Host Link 单元号 0..31（BCD 两位）。写进每一帧的单元号字段。</summary>
    public byte Unit { get; init; }

    /// <summary>fins | cmode。</summary>
    public string Mode { get; init; } = "fins";

    /// <summary>FA 帧的响应等待时间 0..15（单位 10 ms）。C-mode 不使用。</summary>
    public byte Wait { get; init; }

    public bool IsFins => Mode == "fins";

    /// <summary>从 <see cref="Device"/>/<see cref="Channel"/> 解析运行时配置。非法标签在构造期拒绝。</summary>
    public static HostLinkBasics From(Device device, Channel channel)
    {
        var transport = ParseTransport(channel.Transport);

        var unit = ParseNumber(device, "unit", min: 0, max: HostLinkConstants.MaxUnit, required: false, fallback: 0);
        var wait = ParseNumber(device, "wait", min: 0, max: HostLinkConstants.MaxWait, required: false, fallback: 0);
        var mode = ParseMode(device.Label("mode"));

        if (transport == "serial" && channel.Serial is null)
            throw DriverException.Unsupported(Protocol, "open",
                "channel.serial is required for Host Link over serial");

        if (transport == "tcp" && channel.Port is < 1 or > 65535)
            throw DriverException.Unsupported(Protocol, "open",
                $"channel.port must be 1..65535 for Host Link over TCP, got {channel.Port}");

        return new HostLinkBasics
        {
            DeviceId = device.Id,
            Host = channel.Host,
            Transport = transport,
            Port = channel.Port,
            Serial = channel.Serial,
            Unit = (byte)unit,
            Mode = mode,
            Wait = (byte)wait,
            Timeout = device.Timeout ?? channel.Timeout,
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
        Serial = Serial,
        Timeout = Timeout,
        ConnectTimeout = ConnectTimeout,
    };

    private static string ParseTransport(string? raw)
    {
        var transport = (raw ?? string.Empty).Trim().ToLowerInvariant();
        return transport switch
        {
            "serial" => "serial",
            "tcp" => "tcp",
            _ => throw DriverException.Unsupported(Protocol, "open",
                $"channel.transport must be serial|tcp for Host Link, got '{raw}'"),
        };
    }

    private static string ParseMode(string? raw)
    {
        var mode = (raw ?? "fins").Trim().ToLowerInvariant();
        return mode switch
        {
            "fins" => "fins",
            "cmode" => "cmode",
            _ => throw DriverException.Unsupported(Protocol, "open",
                $"labels.mode must be fins|cmode for Host Link, got '{raw}'"),
        };
    }

    private static int ParseNumber(Device device, string key, int min, int max, bool required, int fallback)
    {
        var raw = device.Label(key);
        if (raw is null)
        {
            if (required)
                throw DriverException.Unsupported(Protocol, "open",
                    $"labels.{key} is required for Host Link; expected {min}..{max}");

            return fallback;
        }

        if (!TryParseNumber(raw, out var value) || value < min || value > max)
            throw DriverException.Unsupported(Protocol, "open",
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
}
