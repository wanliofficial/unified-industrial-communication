using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Fins;

/// <summary>
/// FINS 协议工厂：把「设备 + 通道」翻成 <see cref="FinsBasics"/>，再经
/// <c>FinsDaq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new</c>：TCP 会话必须跨轮采集存活，断线重连由实例内的
/// <c>EnsureLinkAsync</c> 负责；每次采集都新建等于每轮重连并重新做节点握手。
/// </summary>
public sealed class FinsFactory : IDaqFactory
{
    public string Protocol => "fins";

    public IDaq Create(Device device, Channel channel)
        => FinsDaq.InstanceAsync(FinsBasics.From(device, channel)).GetAwaiter().GetResult();
}
