using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Modbus;

/// <summary>
/// Modbus 协议工厂：把「设备 + 通道」翻成 <see cref="ModbusBasics"/>，再经
/// <c>ModbusDaq.InstanceAsync</c> 的单例池取实例。
///
/// TCP/RTU/ASCII 共用同一个驱动类型，只在 <see cref="ModbusBasics.Link"/> 上分叉：
/// 三种链路的 PDU 编解码、异常码分类、批量窗口完全一致，拆成三个驱动类只会让
/// 「TCP 修了、RTU 忘了」成为常态。字符设备（分帧层）仍按链路各自实现。
///
/// 走单例池而不是每次 <c>new ModbusDaq</c>：<c>On/Off</c> 负责切连接状态、实例常驻；
/// 重连时由工厂取回同一实例再 <c>On</c>，符合 Snet 的生命周期模型。
/// </summary>
public sealed class ModbusFactory : IDaqFactory
{
    private readonly string _protocol;

    private ModbusFactory(string protocol, ModbusLink link)
    {
        _protocol = protocol;
        Link = link;
    }

    private ModbusLink Link { get; }

    public string Protocol => _protocol;

    public static ModbusFactory Tcp() => new("modbus-tcp", ModbusLink.Tcp);

    public static ModbusFactory Udp() => new("modbus-udp", ModbusLink.Udp);

    public static ModbusFactory Rtu() => new("modbus-rtu", ModbusLink.Rtu);

    public static ModbusFactory Ascii() => new("modbus-ascii", ModbusLink.Ascii);

    public static ModbusFactory RtuOverTcp() => new("modbus-rtu-over-tcp", ModbusLink.RtuOverTcp);

    public static ModbusFactory AsciiOverTcp() => new("modbus-ascii-over-tcp", ModbusLink.AsciiOverTcp);

    public IDaq Create(Device device, Channel channel)
        => ModbusDaq.InstanceAsync(ModbusBasics.From(device, channel, Link)).GetAwaiter().GetResult();
}