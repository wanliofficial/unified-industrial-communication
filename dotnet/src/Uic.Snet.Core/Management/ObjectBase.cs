using Snet.Model.@interface;
using Snet.Model.data;

namespace Snet.Core.management;

/// <summary>
/// 底层对象访问助手（子项目 0 桩）。
///
/// 驱动常需要把原始 Socket/SerialPort 暴露给高级调用方（诊断、绕过抽象层）。
/// 这里只落「把 owner 包成成功结果」的骨架，具体驱动在覆盖 GetBaseObjectAsync 时
/// 返回真正的底层句柄。
/// </summary>
public static class ObjectBaseHelper
{
    public static OperateResult GetBaseObject(object owner)
        => OperateResult.CreateSuccessResult("底层对象（子项目 0 桩）", owner);

    public static Task<OperateResult> GetBaseObjectAsync(object owner, CancellationToken token = default)
        => Task.FromResult(GetBaseObject(owner));
}

/// <summary>
/// 实现 <see cref="IObject"/> 的基类骨架（子项目 0 桩），供非 DaqAbstract 组件复用。
/// </summary>
public abstract class ObjectBase : IObject
{
    public virtual OperateResult GetBaseObject() => ObjectBaseHelper.GetBaseObject(this);

    public virtual Task<OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => ObjectBaseHelper.GetBaseObjectAsync(this, token);
}