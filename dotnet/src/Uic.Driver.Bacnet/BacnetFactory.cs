using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Bacnet;

/// <summary>
/// BACnet 协议工厂：把「设备 + 通道」翻成 <see cref="BacnetBasics"/>，再经
/// <c>BacnetDaq.InstanceAsync</c> 的单例池取实例。
///
/// BACnet/IP 只有 UDP 一种链路（Annex J），没有「换链路就换分帧」的分叉可拆。
/// 走单例池而不是每次 <c>new BacnetDaq</c>：invoke-id 计数与链路需要跨轮延续，
/// 否则每次采集都换一个 invoke-id 序列，抓包时更难对齐、也没有必要。
/// </summary>
public sealed class BacnetFactory : IDaqFactory
{
    public string Protocol => "bacnet";

    public IDaq Create(Device device, Channel channel)
        => BacnetDaq.InstanceAsync(BacnetBasics.From(device, channel)).GetAwaiter().GetResult();
}