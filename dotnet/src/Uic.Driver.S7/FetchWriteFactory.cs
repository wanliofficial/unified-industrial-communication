using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.S7;

/// <summary>
/// Fetch/Write 协议工厂：把「设备 + 通道」翻成 <see cref="FetchWriteBasics"/>，再经
/// <c>FetchWriteDaq.InstanceAsync</c> 的单例池取实例。
///
/// 与 <see cref="S7Factory"/> 并列而不是合并：两者是**不同的线上协议**（S5 协议族 vs
/// ISO-on-TCP 上的 S7comm），连的是同一台 PLC 的不同服务。合并成一个工厂会让
/// 「协议名 → 帧格式」的映射变成运行期分支，配置校验也就查不出「这台 CP 只开了
/// Fetch/Write」这类现场问题。
///
/// 走单例池而不是每次 <c>new</c>：会话（<c>_stream</c>）必须跨轮采集存活。
/// Fetch/Write 虽然没有握手，但每轮重开 TCP 仍要多一个三次握手 + 探活往返。
/// 重连由 <c>On/Off</c> 与实例内的 <c>EnsureSession</c> 负责。
/// </summary>
public sealed class FetchWriteFactory : IDaqFactory
{
    public string Protocol => FetchWriteBasics.Protocol;

    public IDaq Create(Device device, Channel channel)
        => FetchWriteDaq.InstanceAsync(FetchWriteBasics.From(device, channel)).GetAwaiter().GetResult();
}
