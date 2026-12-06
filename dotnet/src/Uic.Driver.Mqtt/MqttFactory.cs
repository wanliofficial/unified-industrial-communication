using Microsoft.Extensions.Logging;
using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Mqtt;

/// <summary>
/// MQTT 协议工厂：把「设备 + 通道」翻成 <see cref="MqttBasics"/>，再经
/// <c>MqttDaq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new MqttDaq</c>：协议层维护重连退避与订阅状态，
/// 实例常驻比「每轮采集重建一条 Broker 连接」便宜得多，也符合 Snet 的生命周期模型
/// （<c>OnAsync</c> 切连接状态、实例不销毁）。
///
/// 工厂要拿三样池给不了的东西：设备点位（订阅什么主题）、logger（协议层日志）、
/// 单调时钟（过期判定）。池按配置复用实例时这些都跟着「当前设备」走，
/// 因此每次 Create 都重新绑定，而不是构造期一次性写死。
/// </summary>
public sealed class MqttFactory : IDaqFactory
{
    private readonly ILoggerFactory? _logs;
    private readonly TimeProvider? _time;

    public MqttFactory(ILoggerFactory? logs = null, TimeProvider? time = null)
    {
        _logs = logs;
        _time = time;
    }

    public string Protocol => MqttConnOptions.Protocol;

    public IDaq Create(Device device, Channel channel)
    {
        var daq = MqttDaq.InstanceAsync(MqttBasics.From(device, channel)).GetAwaiter().GetResult();

        if (_logs is not null) daq.Log = _logs.CreateLogger($"uic.device.{device.Id}");

        // 点位与时钟跟着当前设备走：池按配置复用实例，两台设备若端点相同会拿到同一条
        // 连接对象，但订阅的点位表必须各自独立（一条连接服务一台设备的点位）。
        daq.Bind(device.Points.Where(p => p.Enabled).ToArray(), _time, channel);

        return daq;
    }
}
