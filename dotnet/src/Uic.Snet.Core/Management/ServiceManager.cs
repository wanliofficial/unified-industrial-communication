using Snet.Core.extend;

namespace Snet.Core.management;

/// <summary>
/// 组件生命周期管理器（子项目 0 桩）：包一个 <see cref="CoreUnify{O,D}"/>，
/// 对外只暴露 Start/Stop。真正要做的「启动即 On、停止即 Off 并等待在途任务」
/// 等语义在子项目 1 接线。
/// </summary>
public sealed class ServiceManager<O, D>
    where O : class, new()
    where D : class, new()
{
    private readonly CoreUnify<O, D> _unify;

    public ServiceManager(CoreUnify<O, D> unify)
    {
        _unify = unify;
    }

    public bool IsRunning { get; private set; }

    public void Start() => IsRunning = true;

    public void Stop() => IsRunning = false;

    public CoreUnify<O, D> Unify => _unify;
}