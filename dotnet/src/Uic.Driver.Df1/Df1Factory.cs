using Snet.Model.@interface;
using Uic.Codec.Df1;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Df1;

/// <summary>
/// Allen-Bradley DF1 协议工厂：把「设备 + 通道」翻成 <see cref="Df1Basics"/>，再经
/// <c>Df1Daq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new</c>：DF1 会话必须跨轮采集存活（串口/串口服务器连接），
/// 每次采集新建等于每轮重连一次。单例键含 <see cref="Df1Basics.DeviceId"/> 与链路/校验配置，
/// 保证「一设备一会话、串行采集」，且 BCC 与 CRC 两条通道不共用实例。
/// </summary>
public sealed class Df1Factory : IDaqFactory
{
    public string Protocol => Df1Constants.ProtocolName;

    public IDaq Create(Device device, Channel channel)
        => Df1Daq.InstanceAsync(Df1Basics.From(device, channel)).GetAwaiter().GetResult();
}
