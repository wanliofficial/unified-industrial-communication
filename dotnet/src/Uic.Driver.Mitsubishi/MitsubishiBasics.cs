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
    /// 厂商软元件表。与编码一样是**连接属性**：一条通道上的 PLC 属于哪一家，由协议名
    /// 声明，不从地址猜。放进单例键里，不同厂商的通道才不会共用同一个实例。
    /// </summary>
    public McProfile Profile { get; init; } = McProfiles.Melsec;

    /// <summary>
    /// 线上编码。它是**连接属性**而不是点位属性：同一条通道要么全说二进制、要么全说 ASCII，
    /// 一个端口不会两种都答。放进单例键里，二进制与 ASCII 两条通道才不会共用同一个实例。
    /// </summary>
    public McEncoding Encoding { get; init; } = McEncoding.Binary;

    /// <summary>
    /// 帧代际（3E / A 兼容 1E / iQ-R 4E）。同样是**连接属性**：一个端口只认一代帧，
    /// 3E 的 <c>50 00</c> 打到 1E 端口上是「连上了但永远无响应」，打到 iQ-R 的 4E 端口上
    /// 则是端码报错或读到错位的值。
    /// 放进单例键里，1E/4E 与 3E 两条通道才不会共用一条会话。
    /// </summary>
    public McFrameKind Frame { get; init; } = McFrameKind.Qna3E;

    /// <summary>
    /// 协议名（<c>mitsubishi-mc-3e</c> / <c>keyence-mc-3e-ascii</c> / …），用于错误消息与分帧层。
    /// </summary>
    public string Protocol { get; init; } = McProtocols.MitsubishiBinary;

    public byte Network { get; init; } = McConstants.DefaultNetwork;
    public byte Pc { get; init; } = McConstants.DefaultPc;
    public ushort IoModule { get; init; } = McConstants.DefaultIoModule;
    public byte Station { get; init; } = McConstants.DefaultStation;
    public ushort MonitorTimer { get; init; } = McConstants.DefaultMonitorTimer;

    /// <summary>
    /// 1C 的「消息等待」（0–15，单位 10 ms，p.345）。它占的是 3E 监视定时器在命令后面的
    /// 那个位置，所以两个标签不能同时存在——<see cref="Guard1cLabels"/> 已经把
    /// <c>monitorTimer</c> 拒掉。3E/1E 下恒为 0，不参与组帧。
    /// </summary>
    public int MessageWait { get; init; }

    /// <summary>
    /// 1C 的消息封装格式（<c>frameFormat</c>）：格式 1 或格式 4。格式 4 = 格式 1 的报文体
    /// + 尾部 <c>CR LF</c>（p.32）。它是**模块侧设置**，主站必须跟随；放进单例键里，
    /// 格式 1 与格式 4 两条通道才不会共用一条会话。3E/1E 下恒为格式 1，不参与组帧。
    /// </summary>
    public Mc1cFormat FrameFormat { get; init; } = Mc1cFormat.Format1;

    // 串口链路（只有 1C 用）。3E/1E 走 TCP，这几个字段为 null/默认值。
    public string? SerialPort { get; init; }
    public int Baud { get; init; } = 9600;
    public int DataBits { get; init; } = 8;
    public string Parity { get; init; } = "none";
    public string StopBits { get; init; } = "one";
    public int ReadTimeoutMs { get; init; } = 1000;

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    public McStation ToStation() => new(
        Network, Pc, IoModule, Station,
        Frame == McFrameKind.Mc1C ? (ushort)MessageWait : MonitorTimer);

    /// <summary>
    /// 按帧代际选 codec。1C 只有一种编码（见 <see cref="Mc1cCodec"/>），1E 有二进制与 ASCII
    /// 两种（见 <see cref="Mc1eCodecs"/>），4E 只有 iQ-R 二进制一种（见 <see cref="Mc4eCodec"/>），
    /// 3E 按编码分（<see cref="McCodecs"/>）。
    /// 1C 还要按厂商换表：同一套帧体，三菱与汇川的软元件表/编号基数/站号上限不同。
    /// </summary>
    public IMcCodec Codec() => Frame switch
    {
        McFrameKind.Mc1C => Mc1cCodec.For(FrameFormat, Mc1cProfiles.For(Profile)),
        McFrameKind.A1E => Mc1eCodecs.For(Encoding),
        McFrameKind.R4E => Mc4eCodec.Instance,
        _ => McCodecs.For(Encoding),
    };

    /// <summary>
    /// 解析 <c>addressName</c>。1C 的编号基数**按软元件区分**（三菱 <c>X/Y/B/W</c> 十六进制、
    /// 汇川 <c>X/Y</c> 八进制），其余代际一律十进制，所以这里要分流；
    /// <c>AddressText</c> 本身不背这条规则。
    /// </summary>
    public PointAddress ParseAddress(string? addressName)
        => Frame == McFrameKind.Mc1C
            ? Mc1cAddress.Parse(addressName, Mc1cProfiles.For(Profile), Protocol)
            : AddressText.Parse(addressName, Protocol);

    /// <summary>从 <see cref="Device"/>/<see cref="Channel"/> 解析运行时配置。越界/非法标签在构造期拒绝。</summary>
    public static MitsubishiBasics From(Device device, Channel channel)
    {
        var dialect = McProtocols.Resolve(channel.Protocol);
        var protocol = dialect.Protocol;

        if (dialect.Frame == McFrameKind.A1E) Guard1eLabels(device, protocol);
        if (dialect.Frame == McFrameKind.Mc1C) Guard1cLabels(device, channel, protocol);
        else if (channel.Serial is not null)
            throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                "only the computer link 1C frame runs over serial; 3E/1E/4E are TCP-only " +
                "(remove channel.serial or use protocol mitsubishi-1c / inovance-computer-link)");

        // frameFormat 只对 1C 有意义：3E/1E/4E 只有一种消息封装，出现该标签说明配置抄错了。
        if (dialect.Frame != McFrameKind.Mc1C && device.Label("frameFormat") is not null)
            throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                "labels.frameFormat only applies to the computer link 1C frame " +
                "(mitsubishi-1c / inovance-computer-link); 3E/1E/4E have a single message format");

        var serial = dialect.Frame == McFrameKind.Mc1C ? channel.Serial : null;
        var table = serial is null ? null : Mc1cProfiles.For(dialect.Profile);

        return new()
        {
            DeviceId = device.Id,
            Host = channel.Host,
            Port = serial is null ? ResolvePort(channel, protocol) : channel.Port,
            Profile = dialect.Profile,
            Encoding = dialect.Encoding,
            Frame = dialect.Frame,
            Protocol = protocol,
            Network = serial is null
                ? (byte)ParseLabel(device, "networkNo", McConstants.DefaultNetwork, 0, 0xFF, protocol)
                : (byte)0,
            Pc = serial is null
                ? (byte)ParseLabel(device, "pcNo", McConstants.DefaultPc, 0, 0xFF, protocol)
                : (byte)Guard1cPc(device, protocol, table!),
            IoModule = serial is null
                ? (ushort)ParseLabel(device, "ioNo", McConstants.DefaultIoModule, 0, 0xFFFF, protocol)
                : (ushort)0,
            Station = serial is null
                ? (byte)ParseLabel(device, "stationNo", McConstants.DefaultStation, 0, 0xFF, protocol)
                : (byte)ParseLabel(
                    device, "stationNo", McConstants.DefaultStation, 0, table!.MaxStation, protocol),
            MonitorTimer = serial is null
                ? (ushort)ParseLabel(device, "monitorTimer", McConstants.DefaultMonitorTimer, 0, 0xFFFF, protocol)
                : (ushort)0,
            MessageWait = serial is null
                ? 0
                : ParseLabel(device, "messageWait", 0, 0, Mc1cConstants.MaxMessageWait, protocol),
            FrameFormat = serial is null
                ? Mc1cFormat.Format1
                : ParseFrameFormat(device, protocol, table!.DefaultFormat),
            SerialPort = serial?.Port,
            Baud = serial?.Baud ?? 9600,
            DataBits = serial?.DataBits ?? 8,
            Parity = serial?.Parity ?? "none",
            StopBits = serial?.StopBits ?? "one",
            ReadTimeoutMs = serial?.ReadTimeoutMs ?? 1000,
            ConnectTimeout = channel.ConnectTimeout,
        };
    }

    /// <summary>
    /// 1C 的站参数只有站号与 PC 号：**没有**网络号、I/O 号、目标站号，也没有监视定时器
    /// （p.52 明写「1C frame and 1E frame do not have the setting of network No.」）。
    /// 从 3E 配置抄过来的 <c>networkNo</c> 若被静默丢掉，现场会以为跨网访问生效了。
    /// </summary>
    private static void Guard1cLabels(Device device, Channel channel, string protocol)
    {
        foreach (var key in new[] { "networkNo", "ioNo", "monitorTimer" })
        {
            if (device.Label(key) is null) continue;

            throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                $"labels.{key} does not exist in a computer link 1C frame; " +
                "1C has only stationNo, pcNo, and messageWait (0..15, 10 ms units)");
        }

        if (channel.Serial is null)
            throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                "the computer link 1C frame is a serial protocol; set channel.transport to \"serial\" " +
                "and fill channel.serial");
    }

    /// <summary>
    /// PC 号（p.52 的 Network No., PC No.）：<c>FF</c> 本站、<c>01</c>–<c>78</c> 其它站、
    /// <c>7D</c> 指定的控制站、<c>7E</c> 当前运行的控制站。其余值（含 <c>00</c>）会让
    /// 模块直接不回包——手册原话是「Specifying improper value may result in no response」。
    ///
    /// 汇川/FX 系是另一条口径：这个字段是**固定字面量 FF**，写别的值是抄错了配置。
    /// </summary>
    private static int Guard1cPc(Device device, string protocol, Mc1cDeviceTable table)
    {
        var pc = ParseLabel(device, "pcNo", McConstants.DefaultPc, 0, 0xFF, protocol);

        if (table.FixedPc is { } fixedPc)
        {
            if (pc == fixedPc) return pc;

            throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                $"labels.pcNo is fixed at 0x{fixedPc:X2} in the {table.Profile.Name} computer link " +
                $"(FX series: the field is a literal, not a target station), got 0x{pc:X2}");
        }

        if (pc is McConstants.DefaultPc or 0x7D or 0x7E || pc is >= 0x01 and <= 0x78) return pc;

        throw new DriverException(ErrorKind.Unsupported, protocol, "open",
            $"labels.pcNo must be 0xFF (host station), 0x01..0x78 (other station), 0x7D, or 0x7E, " +
            $"got 0x{pc:X2}");
    }

    /// <summary>
    /// 1C 的消息封装格式（<c>frameFormat</c>）：<c>1</c> 或 <c>4</c>。格式是模块侧设置
    /// （D8120 b15 选协议），主站必须跟随；只做 1 与 4，其余值点名合法集。
    /// 缺省值按厂商：三菱 <c>1</c>（p.32），汇川 <c>4</c>（现场 HMI 常用）。
    /// </summary>
    private static Mc1cFormat ParseFrameFormat(Device device, string protocol, Mc1cFormat fallback)
    {
        var raw = device.Label("frameFormat");
        if (raw is null) return fallback;

        if (!TryParseNumber(raw, out var value) || value is not (1 or 4))
            throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                $"labels.frameFormat must be 1 or 4 (1C message format), got '{raw}'");

        return value == 4 ? Mc1cFormat.Format4 : Mc1cFormat.Format1;
    }

    /// <summary>
    /// 1E 的帧头只有 PC 号与监视定时器：**没有**网络号、I/O 号、目标站号。
    ///
    /// 从 3E 配置抄过来的 <c>networkNo: 1</c> 若被静默丢掉，现场会以为跨网访问生效了，
    /// 实际打的是本站——最难查的一类错。所以这里明确拒绝，并在消息里点名该删哪个标签。
    /// </summary>
    private static void Guard1eLabels(Device device, string protocol)
    {
        foreach (var key in new[] { "networkNo", "ioNo", "stationNo" })
        {
            if (device.Label(key) is null) continue;

            throw new DriverException(ErrorKind.Unsupported, protocol, "open",
                $"labels.{key} does not exist in an A-compatible 1E frame; " +
                "1E has only pcNo (network module station) and monitorTimer");
        }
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
        Transport = SerialPort is null ? "tcp" : "serial",
        Host = Host,
        Port = Port,
        Serial = SerialPort is null
            ? null
            : new SerialOptions
            {
                Port = SerialPort,
                Baud = Baud,
                DataBits = DataBits,
                Parity = Parity,
                StopBits = StopBits,
                ReadTimeoutMs = ReadTimeoutMs,
            },
        ConnectTimeout = ConnectTimeout,
    };
}