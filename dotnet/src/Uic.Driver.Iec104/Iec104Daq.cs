using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Domain;

namespace Uic.Driver.Iec104;

/// <summary>
/// IEC 60870-5-104 主站驱动（Snet <c>IDaq</c> 形态）。
///
/// Task 4 先落最小可实例化骨架：配置解析、工厂注册与单例池接线；连接/读写
/// 在后续 Task 逐项实现。所有方法都返回 OperateResult，不把异常穿过抽象层。
/// </summary>
public sealed class Iec104Daq : DaqAbstract<Iec104Daq, Iec104Basics>
{
    private const string Protocol = "iec104";

    private readonly Iec104Basics _basics;
    private bool _connected;

    public Iec104Daq() : this(new Iec104Basics()) { }

    public Iec104Daq(Iec104Basics basics) => _basics = basics ?? new Iec104Basics();

    public override Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("iec104: 连接尚未实现"));

    public override Task<SnetData.OperateResult> OffAsync(
        bool hardClose = false, CancellationToken token = default)
    {
        _connected = false;
        return Task.FromResult(SnetData.OperateResult.CreateSuccessResult("off"));
    }

    public override Task<SnetData.OperateResult> ReadAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("iec104: 读取尚未实现"));

    public override Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
        CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("iec104: 写入尚未实现"));

    public override Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("iec104 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok"));

    public override Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
        => Task.FromResult(_connected
            ? SnetData.OperateResult.CreateSuccessResult("connected")
            : SnetData.OperateResult.CreateFailureResult("disconnected"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("iec104 无底层对象", null));
}
