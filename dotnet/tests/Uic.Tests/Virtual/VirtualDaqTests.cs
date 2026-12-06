using System.Collections.Concurrent;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Driver.Virtual;

namespace Uic.Tests;

/// <summary>
/// Snet 形态虚拟驱动（<see cref="VirtualDaq"/>）用例。
///
/// 它对 1b 阶段其余驱动是样板：断言的是「<c>Address.AddressArray</c> → 逐点 <c>AddressValue</c>」
/// 「6 态质量」「按地址名写/读回」「故障注入映射」这些新契约，而不是旧 <c>IConn</c> 的
/// <c>DriverException.Kind/Temporary</c>。旧路径的行为由 <see cref="VirtualDriverTests"/> 继续钉住，
/// 1c 删除旧驱动时再合并。
/// </summary>
internal static class VirtualDaqTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("virtualdaq/const_reads_baseline", ConstReadsBaseline));
        tests.Add(new TestCase("virtualdaq/sine_within_range", SineWithinRange));
        tests.Add(new TestCase("virtualdaq/array_elements_are_phase_shifted", ArrayElementsPhaseShifted));
        tests.Add(new TestCase("virtualdaq/fault_timeout_at_nth_read", FaultTimeoutAtNthRead));
        tests.Add(new TestCase("virtualdaq/fault_disconnect_is_persistent", FaultDisconnectIsPersistent));
        tests.Add(new TestCase("virtualdaq/fault_bad_marks_point_exception", FaultBadMarksPointException));
        tests.Add(new TestCase("virtualdaq/fault_address_marks_data_type_error", FaultAddressMarksDataTypeError));
        tests.Add(new TestCase("virtualdaq/const_write_reads_back", ConstWriteReadsBack));
        tests.Add(new TestCase("virtualdaq/on_off_toggles_status", OnOffTogglesStatus));
        tests.Add(new TestCase("virtualdaq/string_bool_datetime_shapes", StringBoolDatetimeShapes));
    }

    private static async Task ConstReadsBaseline(TestContext t)
    {
        var daq = await Open(t, new VirtualBasics { Mode = Waveform.Const, Baseline = 5 });

        var result = await daq.ReadAsync(Addr(("a", SnetEnum.DataType.UInt16, 1)), t.Ct);

        t.Ok(result.Status, "读成功");
        var dict = Dict(result);
        t.Equal(5d, Convert.ToDouble(dict["a"].ResultValue), "常量波形取 baseline");
        t.Equal(SnetEnum.QualityType.Normal, dict["a"].Quality, "好点质量 Normal");
    }

    private static async Task SineWithinRange(TestContext t)
    {
        var daq = await Open(t, new VirtualBasics { Mode = Waveform.Sine, Baseline = 50, Amplitude = 100 });

        var result = await daq.ReadAsync(Addr(("a", SnetEnum.DataType.Float, 1)), t.Ct);
        var value = Convert.ToDouble(Dict(result)["a"].ResultValue);

        t.Ok(value >= -50 && value <= 150, $"正弦值落在 [baseline-amplitude, baseline+amplitude]，实际 {value}");
    }

    private static async Task ArrayElementsPhaseShifted(TestContext t)
    {
        var daq = await Open(t, new VirtualBasics { Mode = Waveform.Ramp, Baseline = 0, Amplitude = 100, PeriodSeconds = 1000 });

        var result = await daq.ReadAsync(Addr(("a", SnetEnum.DataType.Float, 3)), t.Ct);
        var values = Dict(result)["a"].ResultValue as double[];

        t.Ok(values is { Length: 3 }, "三元素点位产出长度 3 的数组");
        t.Ok(Math.Abs(values![1] - values[0]) > 1e-9, "元素带相位差，不是全等的复制");
        t.Ok(values.All(v => v >= 0 && v <= 100), "每个元素都落在波形量程内");
    }

    private static async Task FaultTimeoutAtNthRead(TestContext t)
    {
        var daq = await Open(t, new VirtualBasics { Fault = InjectedFault.Timeout, FaultAt = 2 });

        var first = await daq.ReadAsync(Addr(("a", SnetEnum.DataType.UInt16, 1)), t.Ct);
        t.Ok(first.Status, "第 1 次读正常");

        var second = await daq.ReadAsync(Addr(("a", SnetEnum.DataType.UInt16, 1)), t.Ct);
        t.Ok(!second.Status, "第 2 次读按 faultAt 失败");
        t.Contains(second.Message ?? "", "timeout", "消息说明是注入的超时");

        var third = await daq.ReadAsync(Addr(("a", SnetEnum.DataType.UInt16, 1)), t.Ct);
        t.Ok(third.Status, "第 3 次读恢复，故障只注入一次");
    }

    private static async Task FaultDisconnectIsPersistent(TestContext t)
    {
        var daq = new VirtualDaq(new VirtualBasics { Fault = InjectedFault.Disconnect });

        var on = await daq.OnAsync(t.Ct);
        t.Ok(!on.Status, "断连时上线失败");

        for (var i = 1; i <= 2; i++)
        {
            var read = await daq.ReadAsync(Addr(("a", SnetEnum.DataType.UInt16, 1)), t.Ct);
            t.Ok(!read.Status, $"第 {i} 次读仍然失败（持续断连）");
            t.Contains(read.Message ?? "", "disconnect", "消息说明是断开");
        }
    }

    private static async Task FaultBadMarksPointException(TestContext t)
    {
        var daq = await Open(t, new VirtualBasics { Fault = InjectedFault.Bad });

        var result = await daq.ReadAsync(Addr(("a", SnetEnum.DataType.UInt16, 1)), t.Ct);

        t.Ok(result.Status, "坏值不整批失败");
        var av = Dict(result)["a"];
        t.Equal(SnetEnum.QualityType.Exception, av.Quality, "坏点质量 Exception");
        t.Equal(null, av.ResultValue, "坏点不带一个看起来可用的值");
        t.Contains(av.Message ?? "", "injected", "带上注入原因");
    }

    private static async Task FaultAddressMarksDataTypeError(TestContext t)
    {
        var daq = await Open(t, new VirtualBasics { Fault = InjectedFault.Address, FaultAt = 1 });

        var result = await daq.ReadAsync(Addr(("a", SnetEnum.DataType.UInt16, 1)), t.Ct);

        t.Ok(result.Status, "地址错是点级问题，不整批失败");
        t.Equal(SnetEnum.QualityType.DataTypeError, Dict(result)["a"].Quality, "地址错质量 DataTypeError");
    }

    private static async Task ConstWriteReadsBack(TestContext t)
    {
        var daq = await Open(t, new VirtualBasics { Mode = Waveform.Const, Baseline = 5 });
        var address = Addr(("a", SnetEnum.DataType.UInt16, 1), ("b", SnetEnum.DataType.UInt16, 1));

        var write = await daq.WriteAsync(new ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)>
        {
            ["a"] = (42d, null),
        }, t.Ct);
        t.Ok(write.Status, "写入被接受");

        var result = await daq.ReadAsync(address, t.Ct);
        var dict = Dict(result);
        t.Equal(42d, Convert.ToDouble(dict["a"].ResultValue), "回读到刚写入的值");
        t.Equal(5d, Convert.ToDouble(dict["b"].ResultValue), "另一个点不受影响");
    }

    private static async Task OnOffTogglesStatus(TestContext t)
    {
        var daq = new VirtualDaq();

        t.Ok(!(await daq.GetStatusAsync(t.Ct)).Status, "上线前状态为断开");
        t.Ok((await daq.OnAsync(t.Ct)).Status, "上线成功");
        t.Ok((await daq.GetStatusAsync(t.Ct)).Status, "上线后状态为连接");
        t.Ok((await daq.OffAsync().ConfigureAwait(false)).Status, "下线成功");
        t.Ok(!(await daq.GetStatusAsync(t.Ct)).Status, "下线后状态为断开");
    }

    private static async Task StringBoolDatetimeShapes(TestContext t)
    {
        var daq = await Open(t, new VirtualBasics { Mode = Waveform.Const, Baseline = 0, Amplitude = 0 });

        var result = await daq.ReadAsync(Addr(
            ("s", SnetEnum.DataType.String, 1),
            ("b", SnetEnum.DataType.Bool, 1),
            ("d", SnetEnum.DataType.DateTime, 1)), t.Ct);

        var dict = Dict(result);
        t.Ok(dict["s"].ResultValue is string, "String 点位产出字符串");
        t.Ok(dict["b"].ResultValue is bool, "Bool 点位产出布尔");
        t.Ok(dict["d"].ResultValue is DateTimeOffset, "DateTime 点位产出时间");
    }

    // ── 辅助 ────────────────────────────────────────────────────────────

    private static async Task<VirtualDaq> Open(TestContext t, VirtualBasics basics)
    {
        var daq = new VirtualDaq(basics);
        var on = await daq.OnAsync(t.Ct);
        t.Ok(on.Status, $"上线应成功（{basics.Fault}）");
        return daq;
    }

    private static IDictionary<string, SnetData.AddressValue> Dict(SnetData.OperateResult result)
        => (IDictionary<string, SnetData.AddressValue>)result.ResultData!;

    private static SnetData.Address Addr(params (string Name, SnetEnum.DataType Type, ushort Length)[] points)
        => new()
        {
            AddressArray = points.Select(p => new SnetData.AddressDetails
            {
                AddressName = p.Name,
                AddressDataType = p.Type,
                Length = p.Length,
            }).ToList(),
        };
}