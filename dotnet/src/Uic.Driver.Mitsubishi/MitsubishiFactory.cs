using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Mitsubishi;

/// <summary>
/// 三菱 MC 3E 协议工厂：把「设备 + 通道」翻成 <see cref="MitsubishiBasics"/>，再经
/// <c>MitsubishiDaq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new</c>：TCP 会话必须跨轮采集存活，断线重连由实例内的
/// <c>EnsureSession</c> 负责；每次采集都新建等于每轮重连一次。
/// </summary>
public sealed class MitsubishiFactory : IDaqFactory
{
    public string Protocol => "mitsubishi-mc-3e";

    public IDaq Create(Device device, Channel channel)
        => MitsubishiDaq.InstanceAsync(MitsubishiBasics.From(device, channel)).GetAwaiter().GetResult();
}