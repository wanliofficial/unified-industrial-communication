using Snet.Model.data;

namespace Snet.Core.communication;

/// <summary>
/// 内置 WebApi 服务（子项目 0 桩）：只保证 Start/Stop/Status 的签名存在且安全，
/// 真正的 HTTP 宿主在 WebApi 子项目里实现。
/// </summary>
public sealed class WebAPI
{
    public static WebAPI Instance { get; } = new();

    private bool _running;

    public OperateResult Start(WAModel model)
    {
        _running = true;
        return OperateResult.CreateSuccessResult("WebAPI 已启动（子项目 0 桩）");
    }

    public Task<OperateResult> StartAsync(WAModel model, CancellationToken token = default)
        => Task.FromResult(Start(model));

    public OperateResult Stop()
    {
        _running = false;
        return OperateResult.CreateSuccessResult("WebAPI 已停止（子项目 0 桩）");
    }

    public Task<OperateResult> StopAsync(CancellationToken token = default)
        => Task.FromResult(Stop());

    public OperateResult Status()
        => OperateResult.CreateSuccessResult("WebAPI 状态（子项目 0 桩）", _running);
}