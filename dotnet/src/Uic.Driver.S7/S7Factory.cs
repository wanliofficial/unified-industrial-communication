using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.S7;

/// <summary>
/// S7 协议工厂：把「设备 + 通道」翻成 <see cref="S7Basics"/>，再经
/// <c>S7Daq.InstanceAsync</c> 的单例池取实例。
///
/// 与 Modbus 不同，S7 只有 TCP 一种链路、一种驱动类型：COTP 分帧、PDU 协商、
/// 位/字节寻址在同一条会话里完成，没有「换链路就换分帧」的分叉可拆。
///
/// 走单例池而不是每次 <c>new S7Daq</c>：会话（<c>_stream</c>、协商出的 PDU）
/// 必须跨轮采集存活。每次采集都新建实例等于「每轮重新握手」，握手有三个来回，
/// 会把采集周期拖成协议的往返时间。重连由 <c>On/Off</c> 与实例内的
/// <c>EnsureSession</c> 负责。
/// </summary>
public sealed class S7Factory : IDaqFactory
{
    public string Protocol => "s7";

    public IDaq Create(Device device, Channel channel)
        => S7Daq.InstanceAsync(S7Basics.From(device, channel)).GetAwaiter().GetResult();
}