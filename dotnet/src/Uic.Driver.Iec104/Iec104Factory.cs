using Snet.Model.@interface;
using Uic.Domain;

namespace Uic.Driver.Iec104;

/// <summary>
/// IEC 104 协议工厂：把「设备 + 通道」翻成 <see cref="Iec104Basics"/>，再经
/// <c>Iec104Daq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 new：TCP 会话与 N(S)/N(R) 序号必须跨轮采集存活，
/// 断线重连由实例内负责；每轮新建等于每轮重连并重做 STARTDT。
/// </summary>
public sealed class Iec104Factory : IDaqFactory
{
    public string Protocol => "iec104";

    public IDaq Create(Device device, Channel channel)
        => Iec104Daq.InstanceAsync(Iec104Basics.From(device, channel)).GetAwaiter().GetResult();
}
