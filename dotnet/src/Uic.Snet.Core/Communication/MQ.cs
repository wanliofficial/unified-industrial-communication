using Snet.Model.data;

namespace Snet.Core.communication;

/// <summary>进程内消息总线（子项目 0 桩）：发布即成功，不做实际分发。</summary>
public sealed class MessageBus
{
    public static MessageBus Instance { get; } = new();

    public OperateResult Publish(string topic, object? payload)
        => OperateResult.CreateSuccessResult("MessageBus 已发布（子项目 0 桩）", payload);

    public Task<OperateResult> PublishAsync(string topic, object? payload, CancellationToken token = default)
        => Task.FromResult(Publish(topic, payload));
}

/// <summary>MQ 编排入口（子项目 0 桩）：真正接 Kafka/MQTT 等在 MQ 子项目。</summary>
public sealed class MQ
{
    public static MQ Instance { get; } = new();

    public OperateResult Publish(string topic, object? payload)
        => OperateResult.CreateSuccessResult("MQ 已发布（子项目 0 桩）", payload);

    public Task<OperateResult> PublishAsync(string topic, object? payload, CancellationToken token = default)
        => Task.FromResult(Publish(topic, payload));

    public OperateResult Consume(string topic)
        => OperateResult.CreateFailureResult("MQ 消费未实现（子项目 0 桩）");
}