using Snet.Model.@interface;
using Uic.Codec.Ppi;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Ppi;

/// <summary>
/// 西门子 S7-200 PPI 协议工厂：把「设备 + 通道」翻成 <see cref="PpiBasics"/>，再经
/// <c>PpiDaq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new</c>：PPI 是串口/串口服务器上的有状态链路，每次采集新建
/// 等于每轮重连一次。单例键含 <see cref="PpiBasics.DeviceId"/> 与链路/站号配置，
/// 保证「一设备一会话、串行采集」。
/// </summary>
public sealed class PpiFactory : IDaqFactory
{
    public string Protocol => PpiConstants.ProtocolName;

    public IDaq Create(Device device, Channel channel)
        => PpiDaq.InstanceAsync(PpiBasics.From(device, channel)).GetAwaiter().GetResult();
}
