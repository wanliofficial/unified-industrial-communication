using System.Globalization;
using Uic.Codec.Ppi;
using Uic.Codec.S7;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Ppi;

/// <summary>
/// PPI 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 摊平而不是直接持有 <see cref="Channel"/>：单例池按「配置值相等」复用实例，
/// 持有一条可变对象会让比较穿过它的全部属性；改一个显示名就白白换掉一条连接。
///
/// <see cref="DeviceId"/> 必须参与比较（理由同 MC/DF1）：否则两台地址相同的 PLC
/// 会被判等、共用一条会话，把「每设备一条会话、串行采集」破坏成「两台设备抢一条会话」。
/// </summary>
public sealed class PpiBasics
{
    public string DeviceId { get; init; } = "";

    /// <summary>协议名，统一从 codec 取（注册表、错误消息、单例键共用一份）。</summary>
    public string Protocol { get; init; } = PpiConstants.ProtocolName;

    // ── 链路 ────────────────────────────────────────────────────────────

    public string? Host { get; init; }
    public int Port { get; init; }

    /// <summary>非 null 表示走串口（<c>channel.transport: serial</c>）。</summary>
    public string? SerialPort { get; init; }

    /// <summary>波特率，S7-200 出厂默认 187.5 kbaud。</summary>
    public int Baud { get; init; } = 187500;

    public int DataBits { get; init; } = 8;

    /// <summary>校验：PPI 标准是偶校验（8/E/1）。</summary>
    public string Parity { get; init; } = "even";

    public string StopBits { get; init; } = "one";
    public int ReadTimeoutMs { get; init; } = PpiConstants.DefaultTimeoutMs;

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);
    public bool IsSerial => SerialPort is not null;

    // ── 应用层 ──────────────────────────────────────────────────────────

    /// <summary>从站（PLC）PPI 地址 = 链路帧的 DA。</summary>
    public byte Station { get; init; } = PpiConstants.DefaultStation;

    /// <summary>主站（PC/PPI 电缆）地址 = 链路帧的 SA。</summary>
    public byte Master { get; init; } = PpiConstants.DefaultMaster;

    public int Retries { get; init; } = PpiConstants.DefaultRetries;
    public int TimeoutMs { get; init; } = PpiConstants.DefaultTimeoutMs;

    public int MaxReadBytes { get; init; } = PpiConstants.MaxReadBytes;
    public int MaxWriteBytes { get; init; } = PpiConstants.MaxWriteBytes;

    /// <summary>探活地址。缺省 VW0（V 内存字 0）。</summary>
    public S7Address Probe { get; init; } = PpiAddress.Parse(PointAddress.Register("v", 0));

    // ── 解析 ────────────────────────────────────────────────────────────

    public static PpiBasics From(Device device, Channel channel)
    {
        var protocol = channel.Protocol;

        var serial = channel.Serial;
        if (serial is null)
        {
            if (string.IsNullOrWhiteSpace(channel.Host))
                throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                    "siemens-ppi needs channel.host for a TCP serial-server transport " +
                    "(or channel.transport \"serial\" with channel.serial for a local port)");

            if (channel.Port is < 1 or > 65535)
                throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                    $"channel.port must be 1..65535 for a TCP serial server, got {channel.Port}");
        }

        return new()
        {
            DeviceId = device.Id,
            Protocol = protocol,
            Host = channel.Host,
            Port = channel.Port,
            SerialPort = serial?.Port,
            Baud = serial?.Baud ?? 187500,
            DataBits = serial?.DataBits ?? 8,
            Parity = serial?.Parity ?? "even",
            StopBits = serial?.StopBits ?? "one",
            ReadTimeoutMs = serial?.ReadTimeoutMs ?? PpiConstants.DefaultTimeoutMs,
            ConnectTimeout = channel.ConnectTimeout,
            Station = (byte)ParseLabel(
                device, "stationNo", PpiConstants.DefaultStation, 0, PpiConstants.MaxStation, protocol),
            Master = (byte)ParseLabel(
                device, "masterNo", PpiConstants.DefaultMaster, 0, PpiConstants.MaxStation, protocol),
            Retries = ParseLabel(device, "retries", PpiConstants.DefaultRetries, 0, 10, protocol),
            TimeoutMs = ParseLabel(device, "timeoutMs", PpiConstants.DefaultTimeoutMs, 50, 60000, protocol),
            MaxReadBytes = ParseLabel(
                device, "maxReadBytes", PpiConstants.MaxReadBytes, 1, PpiConstants.MaxReadBytes, protocol),
            MaxWriteBytes = ParseLabel(
                device, "maxWriteBytes", PpiConstants.MaxWriteBytes, 1, PpiConstants.MaxWriteBytes, protocol),
            Probe = device.Label("probeAddress") is { } probe
                ? PpiAddress.Parse(ParsePointAddress(probe), protocol)
                : PpiAddress.Parse(PointAddress.Register("v", 0)),
        };
    }

    /// <summary>测试与诊断用：只给站号参数，链路留空。</summary>
    public static PpiBasics Loopback(byte station = 2, byte master = 0)
        => new() { Station = station, Master = master };

    /// <summary>还原分帧层需要的通道视图。只带链路真正用到的字段。</summary>
    public Channel ToChannel() => new()
    {
        Id = DeviceId,
        Protocol = Protocol,
        Transport = IsSerial ? "serial" : "tcp",
        Host = Host,
        Port = Port,
        Serial = IsSerial
            ? new SerialOptions
            {
                Port = SerialPort!,
                Baud = Baud,
                DataBits = DataBits,
                Parity = Parity,
                StopBits = StopBits,
                ReadTimeoutMs = ReadTimeoutMs,
            }
            : null,
        ConnectTimeout = ConnectTimeout,
    };

    private static PointAddress ParsePointAddress(string text)
        => Uic.Driver.AddressText.Parse(text);

    /// <summary>
    /// 解析并校验设备级标签。越界时点名标签与合法范围；支持十进制与 <c>0x</c>/<c>h</c>
    /// 十六进制（站号有时写成 hex）。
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
            return int.TryParse(
                text.AsSpan(0, text.Length - 1), NumberStyles.AllowHexSpecifier, CultureInfo.InvariantCulture, out value);

        return int.TryParse(text, NumberStyles.Integer, CultureInfo.InvariantCulture, out value);
    }
}
