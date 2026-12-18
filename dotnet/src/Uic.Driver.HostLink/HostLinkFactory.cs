using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.HostLink;

/// <summary>
/// Host Link 协议工厂：把「设备 + 通道」翻成 <see cref="HostLinkBasics"/>，再经
/// <c>HostLinkDaq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new</c>：串口与 TCP 会话都必须跨轮采集存活，
/// 每次采集都新建等于每轮重新打开串口 / 重连串口服务器。
///
/// 一个工厂同时覆盖 FA（<c>mode=fins</c>）与 C-mode（<c>mode=cmode</c>）：
/// 两者是同一个物理单元、同一套外壳，只是负载不同；拆成两个协议名会让
/// 「同一台 PLC 换个命令族」变成两条互不相干的会话。
/// </summary>
public sealed class HostLinkFactory : IDaqFactory
{
    public string Protocol => Uic.Codec.HostLink.HostLinkConstants.ProtocolName;

    public IDaq Create(Device device, Channel channel)
        => HostLinkDaq.InstanceAsync(HostLinkBasics.From(device, channel)).GetAwaiter().GetResult();
}
