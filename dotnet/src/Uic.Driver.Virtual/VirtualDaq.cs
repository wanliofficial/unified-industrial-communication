using System.Collections.Concurrent;
using System.Diagnostics;
using System.Globalization;
using Snet.Core;
using SnetEnum = Snet.Model.@enum;
using SnetData = Snet.Model.data;

namespace Uic.Driver.Virtual;

/// <summary>
/// 虚拟设备驱动（Snet 形态）：<see cref="DaqAbstract{O,D}"/> 的样板实现，
/// 不依赖硬件与网络，用于无真机开发、CI 回归与故障注入。
///
/// 与旧 <see cref="VirtualDriver"/> 的关系：行为一致（波形 + 五类故障注入 + 常量回读），
/// 但接口从 <c>IDriver/IConn</c> 换成了 <c>IDaq</c>：读要按 <c>Address.AddressArray</c>
/// 逐点产出 <c>AddressValue</c>（键为地址名）、写按地址名收值，质量用 6 态 <c>QualityType</c>。
/// 它是 1b 阶段其余驱动迁移的对照样板。
/// </summary>
public sealed class VirtualDaq : DaqAbstract<VirtualDaq, VirtualBasics>
{
    private readonly VirtualBasics _basics;
    private readonly double _period;
    private readonly long _started = Stopwatch.GetTimestamp();
    private readonly Dictionary<string, object?> _written = new(StringComparer.Ordinal);
    private readonly object _lock = new();

    private int _reads;
    private bool _connected;

    /// <summary>供 <c>InstanceAsync</c> 的 <c>new()</c> 约束使用；实际实例由带参构造创建。</summary>
    public VirtualDaq() : this(new VirtualBasics()) { }

    public VirtualDaq(VirtualBasics basics)
    {
        _basics = basics ?? new VirtualBasics();
        _period = _basics.PeriodSeconds > 0 ? _basics.PeriodSeconds : 60;
    }

    public override Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        if (_basics.Fault == InjectedFault.Disconnect)
            return Task.FromResult(SnetData.OperateResult.CreateFailureResult("injected disconnect"));

        _connected = true;
        return Task.FromResult(SnetData.OperateResult.CreateSuccessResult("on"));
    }

    public override Task<SnetData.OperateResult> OffAsync(bool hardClose = false, CancellationToken token = default)
    {
        _connected = false;
        return Task.FromResult(SnetData.OperateResult.CreateSuccessResult("off"));
    }

    public override Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
        => Task.FromResult(_connected
            ? SnetData.OperateResult.CreateSuccessResult("connected")
            : SnetData.OperateResult.CreateFailureResult("disconnected"));

    public override Task<SnetData.OperateResult> ReadAsync(SnetData.Address address, CancellationToken token = default)
    {
        // 断连是持续状态：不是「第 N 次抖一下」，而是每次读都失败。
        if (_basics.Fault == InjectedFault.Disconnect)
            return Task.FromResult(SnetData.OperateResult.CreateFailureResult("injected disconnect"));

        int n;
        lock (_lock) n = ++_reads;

        var atFault = _basics.FaultAt > 0 && n == _basics.FaultAt;

        // 链路级故障：整批读失败（上层据此重试/熔断）。
        if (atFault && _basics.Fault is InjectedFault.Drop or InjectedFault.Timeout)
            return Task.FromResult(SnetData.OperateResult.CreateFailureResult("injected timeout"));

        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        double elapsed;
        lock (_lock) elapsed = Stopwatch.GetElapsedTime(_started).TotalSeconds;

        var index = 0;
        foreach (var details in address.AddressArray)
        {
            var name = details.AddressName ?? index.ToString(CultureInfo.InvariantCulture);

            // 点级故障：整批成功，只把该点标成坏质量（异常/地址错）。
            if (_basics.Fault == InjectedFault.Bad)
            {
                result[name] = Bad(name, SnetEnum.QualityType.Exception, "injected bad value");
                index++;
                continue;
            }

            if (atFault && _basics.Fault == InjectedFault.Address)
            {
                result[name] = Bad(name, SnetEnum.QualityType.DataTypeError, "injected address error");
                index++;
                continue;
            }

            var length = Math.Max(1, (int)details.Length);
            object value = _basics.Mode == Waveform.Const && _written.TryGetValue(name, out var written) && written is not null
                ? written
                : Shape(details.AddressDataType, name, index, length, elapsed);

            result[name] = new SnetData.AddressValue(SnetEnum.QualityType.Normal, value, null, null)
            {
                AddressName = name,
            };
            index++;
        }

        return Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok", result));
    }

    public override Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
        CancellationToken token = default)
    {
        if (_basics.Fault == InjectedFault.Disconnect)
            return Task.FromResult(SnetData.OperateResult.CreateFailureResult("injected disconnect"));

        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        lock (_lock)
        {
            foreach (var kvp in values)
            {
                _written[kvp.Key] = kvp.Value.value;
                result[kvp.Key] = new SnetData.AddressValue(SnetEnum.QualityType.Normal, kvp.Value.value, null, null)
                {
                    AddressName = kvp.Key,
                };
            }
        }

        return Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok", result));
    }

    public override Task<SnetData.OperateResult> SubscribeAsync(SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("virtual 不支持订阅"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("virtual 不支持订阅"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("virtual 无底层对象", null));

    // ── 值生成 ──────────────────────────────────────────────────────────

    private static SnetData.AddressValue Bad(string name, SnetEnum.QualityType quality, string message)
        => new(quality, null, null, message) { AddressName = name };

    private object Shape(SnetEnum.DataType type, string name, int index, int length, double t)
    {
        if (length > 1)
        {
            var values = new double[length];
            for (var i = 0; i < length; i++)
                values[i] = IsFloat(type) ? Wave(index, i, t) : Math.Round(Wave(index, i, t));
            return values;
        }

        var single = Wave(index, 0, t);

        if (type == SnetEnum.DataType.Bool) return single > _basics.Baseline;
        if (type is SnetEnum.DataType.String or SnetEnum.DataType.Char) return $"dev-{_basics.DeviceId}-{name}";
        if (type is SnetEnum.DataType.DateTime or SnetEnum.DataType.Date or SnetEnum.DataType.Time)
            return DateTimeOffset.UtcNow;
        if (type == SnetEnum.DataType.ByteArray) return Array.Empty<byte>();

        return IsFloat(type) ? single : Math.Round(single);
    }

    /// <summary>
    /// 第 <paramref name="index"/> 个点的第 <paramref name="element"/> 个元素。
    /// 点与点、元素与元素之间各错开 1/10 个周期：完全同步的话，看不出
    /// 「数组被展开渲染」还是「只取了第一个元素」，也看不出多点是否在各自变化。
    /// </summary>
    private double Wave(int index, int element, double t)
    {
        var phase = index * 0.1 + element * 0.1;

        return _basics.Mode switch
        {
            Waveform.Sine => _basics.Baseline + _basics.Amplitude * Math.Sin(2 * Math.PI * t / _period + phase),
            Waveform.Ramp => _basics.Baseline + _basics.Amplitude * (((t / _period) + phase) % 1.0),
            Waveform.Random => _basics.Baseline + _basics.Amplitude * Random.Shared.NextDouble(),
            _ => _basics.Baseline,
        };
    }

    private static bool IsFloat(SnetEnum.DataType type)
        => type is SnetEnum.DataType.Float or SnetEnum.DataType.Single or SnetEnum.DataType.Double;
}