using Uic.Domain;

namespace Uic.Driver.Modbus;

public enum ModbusLink
{
    Tcp,
    Rtu,
    Ascii,
    Udp,
    RtuOverTcp,
    AsciiOverTcp,
}

/// <summary>
/// Modbus 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，
/// 交给 <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 为什么把链路参数摊平成值类型：单例池按「配置值相等」复用实例。若直接持有
/// <see cref="Channel"/> 这个可变类，比较会穿过它的全部属性；而这里只需要真正影响
/// 「怎么连、怎么收发一帧」的字段。摊平后，改一个无关字段（如显示名）不会白白换掉
/// 一条连接。
///
/// <see cref="DeviceId"/> 必须参与比较：否则两台设备只要链路参数恰好相同，就会被判等、
/// 复用同一个 <c>IDaq</c>，把「每设备一条会话、串行采集」的模型破坏成「两台设备抢一条会话」。
/// </summary>
public sealed class ModbusBasics
{
    public string DeviceId { get; init; } = "";
    public ModbusLink Link { get; init; }
    public int UnitId { get; init; } = 1;

    /// <summary>
    /// 厂商地址映射档位（设备标签 <c>profile</c>）。<see cref="ModbusProfile.None"/> 表示
    /// 不启用：<c>addressName</c> 走既有 <c>area:offset</c> 文法，行为与加 profile 之前逐字节一致。
    ///
    /// 必须参与单例键：同一条通道上「一台 DVP、一台 AS300」时，若 profile 不进比较，
    /// 两台会复用同一个 <see cref="ModbusDaq"/>，点表就按第一台的换算表解释。
    /// </summary>
    public ModbusProfile Profile { get; init; } = ModbusProfile.None;

    public string? Host { get; init; }
    public int Port { get; init; }

    public string? SerialPort { get; init; }
    public int Baud { get; init; } = 9600;
    public int DataBits { get; init; } = 8;
    public string Parity { get; init; } = "none";
    public string StopBits { get; init; } = "one";
    public int ReadTimeoutMs { get; init; } = 1000;

    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    public static ModbusBasics From(Device device, Channel channel, ModbusLink link) => new()
    {
        DeviceId = device.Id,
        Link = link,
        UnitId = device.UnitId,
        Profile = ModbusProfiles.Parse(device.Label("profile")),
        Host = channel.Host,
        Port = channel.Port,
        SerialPort = channel.Serial?.Port,
        Baud = channel.Serial?.Baud ?? 9600,
        DataBits = channel.Serial?.DataBits ?? 8,
        Parity = channel.Serial?.Parity ?? "none",
        StopBits = channel.Serial?.StopBits ?? "one",
        ReadTimeoutMs = channel.Serial?.ReadTimeoutMs ?? 1000,
        ConnectTimeout = channel.ConnectTimeout,
    };

    /// <summary>
    /// 还原分帧层需要的通道视图。只带链路真正用到的字段：
    /// TCP 要 host/port/connectTimeout，串口要 serial 参数；其余（并发、IdleTimeout 等）
    /// 属于调度器，不该被分帧层看见。
    /// </summary>
    public Channel ToChannel()
    {
        var serial = Link is ModbusLink.Rtu or ModbusLink.Ascii;

        return new Channel
        {
            Id = DeviceId,
            Protocol = ProtocolOf(Link),
            Transport = serial ? "serial" : Link == ModbusLink.Udp ? "udp" : "tcp",
            Host = Host,
            Port = Port,
            ConnectTimeout = ConnectTimeout,
            Serial = serial
                ? new SerialOptions
                {
                    Port = SerialPort ?? string.Empty,
                    Baud = Baud,
                    DataBits = DataBits,
                    Parity = Parity,
                    StopBits = StopBits,
                    ReadTimeoutMs = ReadTimeoutMs,
                }
                : null,
        };
    }

    public IModbusFraming CreateFraming()
    {
        var channel = ToChannel();

        return Link switch
        {
            ModbusLink.Tcp => new TcpFraming(channel, UnitId),
            ModbusLink.Udp => new UdpFraming(channel, UnitId),
            ModbusLink.Rtu => new RtuFraming(new SerialFramingChannel(channel), UnitId),
            ModbusLink.Ascii => new AsciiFraming(new SerialFramingChannel(channel), UnitId),
            ModbusLink.RtuOverTcp => new RtuFraming(new StreamFramingChannel(channel), UnitId),
            ModbusLink.AsciiOverTcp => new AsciiFraming(new StreamFramingChannel(channel), UnitId),
            _ => throw new ArgumentOutOfRangeException(nameof(Link), Link, "unknown modbus link"),
        };
    }

    private static string ProtocolOf(ModbusLink link) => link switch
    {
        ModbusLink.Tcp => "modbus-tcp",
        ModbusLink.Udp => "modbus-udp",
        ModbusLink.Rtu => "modbus-rtu",
        ModbusLink.Ascii => "modbus-ascii",
        ModbusLink.RtuOverTcp => "modbus-rtu-over-tcp",
        ModbusLink.AsciiOverTcp => "modbus-ascii-over-tcp",
        _ => "modbus",
    };
}