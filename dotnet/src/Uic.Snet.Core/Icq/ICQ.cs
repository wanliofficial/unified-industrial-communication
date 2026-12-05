using Snet.Model.data;

namespace Snet.Core.icq;

/// <summary>
/// 进程间通信队列（子项目 0 桩）：签名存在、发送即成功，接收尚未实现。
/// 真正的共享缓存/跨进程通道在 Caching 子项目里落地。
/// </summary>
public sealed class ICQ
{
    public static ICQ Instance { get; } = new();

    public OperateResult Send(string channel, byte[] data)
        => OperateResult.CreateSuccessResult("ICQ 已发送（子项目 0 桩）", data);

    public Task<OperateResult> SendAsync(string channel, byte[] data, CancellationToken token = default)
        => Task.FromResult(Send(channel, data));

    public OperateResult Receive(string channel)
        => OperateResult.CreateFailureResult("ICQ 接收未实现（子项目 0 桩）");
}