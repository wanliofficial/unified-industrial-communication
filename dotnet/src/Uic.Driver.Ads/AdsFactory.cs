using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Ads;

/// <summary>
/// ADS 协议工厂：把「设备 + 通道」翻成 <see cref="AdsBasics"/>，再经
/// <c>AdsDaq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new</c>：TCP 会话必须跨轮采集存活，且句柄缓存挂在实例上；
/// 每次采集都新建等于每轮重连并丢掉已取到的符号句柄，退化成「每点每轮两次往返」。
/// </summary>
public sealed class AdsFactory : IDaqFactory
{
    public string Protocol => "ads";

    public IDaq Create(Device device, Channel channel)
        => AdsDaq.InstanceAsync(AdsBasics.From(device, channel)).GetAwaiter().GetResult();
}