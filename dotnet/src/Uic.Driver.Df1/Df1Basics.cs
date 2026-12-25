using System.Globalization;
using Uic.Codec.Df1;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Df1;

/// <summary>
/// DF1 全双工运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 摊平而不是直接持有 <see cref="Channel"/>：单例池按「配置值相等」复用实例，
/// 持有一条可变对象会让比较穿过它的全部属性；改一个显示名就白白换掉一条连接。
///
/// <see cref="DeviceId"/> 必须参与比较（理由同 MC）：否则两台只要地址相同的 PLC
/// 会被判等、共用一条会话，把「每设备一条会话、串行采集」破坏成「两台设备抢一条会话」。
///
/// <see cref="Checksum"/> 是**模块侧设置**（SLC 通道 0 的「校验」选项），主站必须跟随；
/// 它进单例键，BCC 与 CRC 两条通道才不会共用一条会话。
/// </summary>
public sealed class Df1Basics
{
    public string DeviceId { get; init; } = "";

    /// <summary>协议名，统一从 codec 取（注册表、错误消息、单例键共用一份）。</summary>
    public string Protocol { get; init; } = Df1Constants.ProtocolName;

    // ── 链路 ────────────────────────────────────────────────────────────

    public string? Host { get; init; }
    public int Port { get; init; }

    /// <summary>非 null 表示走串口（<c>channel.transport: serial</c>）。</summary>
    public string? SerialPort { get; init; }
    public int Baud { get; init; } = 9600;
    public int DataBits { get; init; } = 8;
    public string Parity { get; init; } = "none";
    public string StopBits { get; init; } = "one";
    public int ReadTimeoutMs { get; init; } = Df1Constants.DefaultTimeoutMs;

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);
    public bool IsSerial => SerialPort is not null;

    // ── 应用层 ──────────────────────────────────────────────────────────

    /// <summary>目标节点号（<c>DST</c>），SLC 通道 0 的 DF1 节点号。</summary>
    public byte Station { get; init; } = Df1Constants.DefaultStation;

    /// <summary>本机节点号（<c>SRC</c>）；<c>0</c> = 由接口模块填自己的节点号（p.6-4）。</summary>
    public byte Source { get; init; }

    /// <summary>链路层校验方式，必须与 PLC 通道配置一致。</summary>
    public Df1ChecksumKind Checksum { get; init; } = Df1ChecksumKind.Bcc;

    /// <summary>NAK 重发与 ENQ 次数上限（手册缺省 3，p.4-6）。</summary>
    public int Retries { get; init; } = Df1Constants.DefaultRetries;

    /// <summary>单步（等 ACK / 等回包 / 等一个事件）超时。</summary>
    public int TimeoutMs { get; init; } = Df1Constants.DefaultTimeoutMs;

    public int MaxReadBytes { get; init; } = Df1Constants.DefaultReadBytes;
    public int MaxWriteBytes { get; init; } = Df1Constants.DefaultWriteBytes;

    /// <summary>探活地址。缺省 <c>N7:0</c>（SLC/MicroLogix 的缺省整数文件）。</summary>
    public Df1Address Probe { get; init; } = Df1Address.Parse(Df1Constants.DefaultProbeAddress, Df1Constants.ProtocolName);

    // ── 解析 ────────────────────────────────────────────────────────────

    public static Df1Basics From(Device device, Channel channel)
    {
        var protocol = channel.Protocol;

        var serial = channel.Serial;
        if (serial is null)
        {
            if (string.IsNullOrWhiteSpace(channel.Host))
                throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                    "ab-df1 needs channel.host for a TCP serial-server transport " +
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
            Baud = serial?.Baud ?? 9600,
            DataBits = serial?.DataBits ?? 8,
            Parity = serial?.Parity ?? "none",
            StopBits = serial?.StopBits ?? "one",
            ReadTimeoutMs = serial?.ReadTimeoutMs ?? Df1Constants.DefaultTimeoutMs,
            ConnectTimeout = channel.ConnectTimeout,
            Station = (byte)ParseLabel(
                device, "stationNo", Df1Constants.DefaultStation, 0, Df1Constants.MaxStation, protocol),
            Source = (byte)ParseLabel(device, "srcNo", 0, 0, Df1Constants.MaxStation, protocol),
            Checksum = ParseChecksum(device, protocol),
            Retries = ParseLabel(device, "retries", Df1Constants.DefaultRetries, 1, 10, protocol),
            TimeoutMs = ParseLabel(device, "timeoutMs", Df1Constants.DefaultTimeoutMs, 50, 60000, protocol),
            MaxReadBytes = ParseLabel(
                device, "maxReadBytes", Df1Constants.DefaultReadBytes, 2, 250, protocol),
            MaxWriteBytes = ParseLabel(
                device, "maxWriteBytes", Df1Constants.DefaultWriteBytes, 2, 250, protocol),
            Probe = Df1Address.Parse(device.Label("probeAddress") ?? Df1Constants.DefaultProbeAddress, protocol),
        };
    }

    /// <summary>测试与诊断用：只给节点参数，链路留空。</summary>
    public static Df1Basics Loopback(byte station = 1, byte source = 0)
        => new() { Station = station, Source = source };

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

    /// <summary>
    /// 校验方式：<c>bcc</c>（缺省）或 <c>crc</c>。写错这个值不会「读不到」——
    /// 从站会一直 NAK 或主站一直判校验错，两种都表现为「连上了但每帧都失败」。
    /// 所以非法值在构造期点名合法集。
    /// </summary>
    private static Df1ChecksumKind ParseChecksum(Device device, string protocol)
    {
        var raw = device.Label("checksum");
        if (raw is null) return Df1ChecksumKind.Bcc;

        return raw.Trim().ToLowerInvariant() switch
        {
            "bcc" => Df1ChecksumKind.Bcc,
            "crc" => Df1ChecksumKind.Crc,
            _ => throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                $"labels.checksum must be \"bcc\" or \"crc\" (the SLC channel 0 checksum setting), got '{raw}'"),
        };
    }

    /// <summary>
    /// 解析并校验设备级标签。越界时点名标签与合法范围；支持十进制与 <c>0x</c>/<c>h</c>
    /// 十六进制（节点号在手册里常写作八进制，配置里统一写十进制，避免 017 这种歧义）。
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
