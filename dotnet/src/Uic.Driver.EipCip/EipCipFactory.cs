using Snet.Model.@interface;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.EipCip;

/// <summary>
/// EtherNet/IP + CIP 协议工厂：把「设备 + 通道」翻成 <see cref="EipCipBasics"/>，
/// 再经 <c>EipCipDaq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new</c>：TCP 会话（Register Session 的 handle）必须跨轮采集
/// 存活，断线重连由实例内的 <c>EnsureSessionAsync</c> 负责；每次采集都新建等于每轮
/// 重连并重开会话。
/// </summary>
public sealed class EipCipFactory : IDaqFactory
{
    public string Protocol => EipConstants.ProtocolName;

    public IDaq Create(Device device, Channel channel)
        => EipCipDaq.InstanceAsync(EipCipBasics.From(device, channel)).GetAwaiter().GetResult();
}