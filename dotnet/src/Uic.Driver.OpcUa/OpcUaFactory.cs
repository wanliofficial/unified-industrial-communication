using Microsoft.Extensions.Logging;
using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.OpcUa;

/// <summary>
/// OPC UA 协议工厂：把「设备 + 通道 + 数据目录」翻成 <see cref="OpcUaBasics"/>，再经
/// <c>OpcUaDaq.InstanceAsync</c> 的单例池取实例。
///
/// 为什么工厂要拿数据目录：OPC UA 的连接身份包含客户端证书，而证书默认放在
/// <c>&lt;dataDir&gt;/opcua-client-pki</c>。引擎的 <see cref="IDaqFactory"/> 只有
/// 设备与通道，数据目录只能由组合根在建表时交给工厂。
///
/// 为什么工厂要拿 loggerFactory：池化的 <see cref="OpcUaDaq"/> 在 Create 之前就已存在，
/// 日志只能在取回后注入；按 <c>uic.device.&lt;id&gt;</c> 建分类，与旧驱动一致。
/// 未注入时驱动退回 <c>NullLogger</c>，单测与 <c>uic check</c> 不产生日志开销。
/// </summary>
public sealed class OpcUaFactory : IDaqFactory
{
    private readonly string? _dataDir;
    private readonly ILoggerFactory? _logs;

    public OpcUaFactory(string? dataDir = null, ILoggerFactory? logs = null)
    {
        _dataDir = dataDir;
        _logs = logs;
    }

    public string Protocol => OpcUaValues.Protocol;

    public IDaq Create(Device device, Channel channel)
    {
        var daq = OpcUaDaq.InstanceAsync(OpcUaBasics.From(device, channel, _dataDir))
            .GetAwaiter().GetResult();

        if (_logs is not null) daq.Log = _logs.CreateLogger($"uic.device.{device.Id}");

        return daq;
    }
}