using Uic.Codec.Mqtt;
using Uic.Domain;

namespace Uic.Driver.Mqtt;

/// <summary>
/// MQTT 南向的运行时配置：从 <see cref="Device"/>（必要时 <see cref="Channel"/>）解析出来，
/// 交给 <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 摊平链路字段的原因与 Modbus/S7/Bacnet/OPC UA 一致：单例池按「配置值相等」复用实例，
/// 只有真正影响「连哪个 Broker、订阅什么」的字段才该参与比较。
///
/// <see cref="DeviceId"/> 必须参与比较：否则两台订阅同一 Broker 的设备会被判等、
/// 复用同一个 <c>IDaq</c>，把「每条消息按主题分发到它订阅的点位」的模型破坏掉——
/// 两台的点位表不同，混用一份缓存会把 A 设备的值写进 B 设备。
/// </summary>
public sealed class MqttBasics
{
    public string DeviceId { get; init; } = "";

    public string Host { get; init; } = "";

    public int Port { get; init; } = 1883;

    /// <summary>订阅 QoS：0 或 1；QoS2 不支持（见 <see cref="MqttConnOptions"/>）。</summary>
    public int Qos { get; init; } = 1;

    /// <summary>默认 JSON 字段路径。点位没有写 <c>address.property</c> 时用它。</summary>
    public string PayloadField { get; init; } = "value";

    /// <summary>
    /// 超过多少秒没有收到新报文就把缓存值判为 stale。0 表示不按时间过期，
    /// 只区分「收到过」与「从未收到」。
    /// </summary>
    public int StaleAfterSeconds { get; init; }

    /// <summary>客户端 ID。留空时协议层用 <c>uic-&lt;设备 id&gt;</c>，因此不参与比较。</summary>
    public string? ClientId { get; init; }

    public int KeepAliveSeconds { get; init; } = 30;

    public int ReconnectDelayMs { get; init; } = 2_000;

    public bool TlsEnabled { get; init; }

    /// <summary>CA 证书路径。未启用 TLS 时恒为 null（配置了却不用会在解析期报错，不进这里）。</summary>
    public string? TlsCaFile { get; init; }

    public bool TlsInsecureSkipVerify { get; init; }

    /// <summary>把设备标签解析成运行时配置。校验与默认值全部在 <see cref="MqttConnOptions"/> 里。</summary>
    public static MqttBasics From(Device device, Channel? channel)
    {
        var options = MqttConnOptions.From(device, channel);

        return new MqttBasics
        {
            DeviceId = device.Id,
            Host = options.Client.Host,
            Port = options.Client.Port,
            Qos = options.Client.Qos,
            PayloadField = options.PayloadField,
            StaleAfterSeconds = options.StaleAfterSeconds,
            ClientId = options.Client.ClientId,
            KeepAliveSeconds = options.Client.KeepAliveSeconds,
            ReconnectDelayMs = options.Client.ReconnectDelayMs,
            TlsEnabled = options.Client.Tls.Enabled,
            TlsCaFile = options.Client.Tls.CaFile,
            TlsInsecureSkipVerify = options.Client.Tls.InsecureSkipVerify,
        };
    }
}
