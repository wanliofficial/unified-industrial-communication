using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Virtual;

/// <summary>
/// 虚拟协议的工厂：把 <see cref="Device"/>/<see cref="Channel"/> 翻成
/// <see cref="VirtualBasics"/>，再经 <c>VirtualDaq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new VirtualDaq</c>：Snet 的生命周期模型是「一份配置一条会话」，
/// <c>On/Off</c> 用来切换连接状态、实例本身常驻。若每次新建，两台配置相同的设备会各自
/// 拿到一条连接，与「按配置值复用同一实例」的模型相悖；<see cref="VirtualBasics"/> 里带上
/// <see cref="Device.Id"/> 又保证了不同设备不会被误判为同一配置。
/// </summary>
public sealed class VirtualFactory : IDaqFactory
{
    public string Protocol => "virtual";

    public IDaq Create(Device device, Channel channel)
        => VirtualDaq.InstanceAsync(VirtualBasics.From(device)).GetAwaiter().GetResult();
}