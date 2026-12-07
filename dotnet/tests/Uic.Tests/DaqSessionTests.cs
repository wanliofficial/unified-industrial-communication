using System.Collections.Concurrent;
using SnetCore = Snet.Core;
using SnetEnum = Snet.Model.@enum;
using SnetData = Snet.Model.data;
using Uic.Domain;
using Uic.Driver;
using Uic.Engine;

namespace Uic.Tests;

/// <summary>
/// <see cref="DaqSession"/> 适配器用例：Snet 载荷 ↔ 引擎域模型。
///
/// 适配器是「引擎 ↔ Snet 驱动」之间唯一的缝，它错了整条采集链路都会错，
/// 而且错法往往很隐蔽（类型悄悄变成 double、质量永远 Good、回包键对不上）。
/// 所以这里对三段映射逐点断言，并用 <see cref="SnetCore.DaqAbstract{O,D}"/> 造一个真实形态的
/// <c>IDaq</c> 桩——不是手写 60 个接口成员的空壳，能真正走一遍 Snet 基类。
/// </summary>
internal static class DaqSessionTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("daq/session_maps_points_to_address", MapsPointsToAddress));
        tests.Add(new TestCase("daq/session_converts_result_value_types", ConvertsResultValueTypes));
        tests.Add(new TestCase("daq/session_maps_quality_types", MapsQualityTypes));
        tests.Add(new TestCase("daq/session_read_failure_marks_all_bad", ReadFailureMarksAllBad));
        tests.Add(new TestCase("daq/session_read_without_data_marks_bad", ReadWithoutDataMarksBad));
        tests.Add(new TestCase("daq/session_read_missing_key_marks_bad", ReadMissingKeyMarksBad));
        tests.Add(new TestCase("daq/session_write_success_without_data_marks_ok", WriteSuccessWithoutDataMarksOk));
        tests.Add(new TestCase("daq/session_write_failure_marks_all_bad", WriteFailureMarksAllBad));
        tests.Add(new TestCase("daq/session_write_uses_per_key_quality", WriteUsesPerKeyQuality));
        tests.Add(new TestCase("daq/session_write_missing_key_marks_bad", WriteMissingKeyMarksBad));
        tests.Add(new TestCase("daq/session_probe_requires_on_and_status", ProbeRequiresOnAndStatus));
        tests.Add(new TestCase("daq/session_dispose_calls_off", DisposeCallsOff));
        tests.Add(new TestCase("daq/session_subscription_pushes_samples", SubscriptionPushesSamples));
    }

    // ── 用例 ────────────────────────────────────────────────────────────

    private static async Task MapsPointsToAddress(TestContext t)
    {
        var daq = new FakeDaq
        {
            OnRead = EchoSuccess,
        };
        var session = new DaqSession(daq, "virtual");

        var spans = new[]
        {
            new ReadSpan("s0", new[]
            {
                Pr("p1", Uic.Domain.DataType.UInt16),
                Pr("p2", Uic.Domain.DataType.Bool),
                Pr("p3", Uic.Domain.DataType.Float64, count: 3),
            }),
        };

        await session.ReadAsync(spans, t.Ct);

        t.Ok(daq.LastAddress is not null, "读请求确实发出了 Address");
        var array = daq.LastAddress!.AddressArray;
        t.Equal("p1,p2,p3", string.Join(",", array.Select(a => a.AddressName)), "AddressName 取点位 Id");
        t.Equal(SnetEnum.DataType.UInt16, array[0].AddressDataType, "uint16 映射");
        t.Equal(SnetEnum.DataType.Bool, array[1].AddressDataType, "bool 映射");
        t.Equal(SnetEnum.DataType.Double, array[2].AddressDataType, "float64→Double");
        t.Equal((ushort)1, array[0].Length, "标量 Length=1");
        t.Equal((ushort)3, array[2].Length, "三元素数组 Length=3（元素个数，不是寄存器数）");

        // AddressExtendParam 是协议驱动的「无损承载点」：area/offset/bit/fileId/
        // ByteOrder/寄存器数都只能从这里拿。拿不到驱动就没法组帧（Modbus 的窗口、字节序全靠它）。
        // 去掉 AddressExtendParam = p 后，这里会立刻 FAIL，而不是等到某个协议驱动悄悄读空。
        t.Ok(array[0].AddressExtendParam is PointRef embedded
                && embedded.Id == "p1"
                && embedded.Address.Kind == AddressKind.Register
                && embedded.Address.Area == "holding"
                && embedded.Address.Offset == 0,
            "AddressExtendParam 带着完整点位（area/offset/寄存器数/字节序）");
    }

    /// <summary>
    /// Snet 的 ResultValue 是 object，装箱类型五花八门；适配器必须按**点位声明类型**归一，
    /// 而不是照抄 CLR 装箱类型，否则缩放/死区与北向类型名都会错。
    /// </summary>
    private static async Task ConvertsResultValueTypes(TestContext t)
    {
        await AssertValue(t, Uic.Domain.DataType.Int32, 42.0, dv =>
        {
            t.Equal(Uic.Domain.DataType.Int32, dv.Type, "int32 类型");
            t.Equal(42.0, dv.Num, "int32 数值");
        });

        await AssertValue(t, Uic.Domain.DataType.Bool, true, dv =>
        {
            t.Ok(dv.Bool == true, "bool 值");
            t.Equal(Uic.Domain.DataType.Bool, dv.Type, "bool 类型");
        });

        await AssertValue(t, Uic.Domain.DataType.String, "hello", dv =>
        {
            t.Equal("hello", dv.Text, "string 文本");
        });

        var bytes = new byte[] { 1, 2, 3 };
        await AssertValue(t, Uic.Domain.DataType.Bytes, bytes, dv =>
        {
            t.Equal(Uic.Domain.DataType.Bytes, dv.Type, "bytes 类型");
            t.Equal(Convert.ToBase64String(bytes), dv.Text, "bytes 存 base64");
        });

        var ts = new DateTimeOffset(2026, 12, 6, 1, 2, 3, TimeSpan.Zero);
        await AssertValue(t, Uic.Domain.DataType.DateTime, ts, dv =>
        {
            t.Equal(Uic.Domain.DataType.DateTime, dv.Type, "datetime 类型");
            t.Ok(dv.TryGetDateTime(out var parsed) && parsed == ts, "datetime 保真");
        });

        await AssertValue(t, Uic.Domain.DataType.Float64, new double[] { 1.5, 2.5 }, dv =>
        {
            t.Ok(dv.Array is not null, "数组值");
            t.Equal(2, dv.Array!.Count, "数组元素数");
            t.Close(2.5, dv.Array[1], 1e-9, "数组第二个元素");
        });
    }

    private static async Task MapsQualityTypes(TestContext t)
    {
        // 1c 收口后 DaqSession 不再折 9 态：Snet 的 6 态原样透传，否则 Parse* 会被
        // 悄悄降级成 bad，历史里「解析失败」与「链路坏」就再也分不开。
        t.Equal(QualityType.Normal, await QualityFor(t, SnetEnum.QualityType.Normal), "Normal→good");
        t.Equal(QualityType.None, await QualityFor(t, SnetEnum.QualityType.None), "None→uncertain");
        t.Equal(QualityType.Exception, await QualityFor(t, SnetEnum.QualityType.Exception), "Exception→bad");
        t.Equal(QualityType.ParseUnknown, await QualityFor(t, SnetEnum.QualityType.ParseUnknown),
            "ParseUnknown→parse_unknown（原样透传）");
        t.Equal(QualityType.ParseError, await QualityFor(t, SnetEnum.QualityType.ParseError),
            "ParseError→parse_error（原样透传）");
        // DataTypeError 是「配错了，不是设备坏了」：必须单独保留成 address_error，
        // 否则一个地址错的点位会和链路故障一起把整台设备推进熔断。
        t.Equal(QualityType.DataTypeError, await QualityFor(t, SnetEnum.QualityType.DataTypeError),
            "DataTypeError→address_error（不参与熔断）");
    }

    private static async Task ReadFailureMarksAllBad(TestContext t)
    {
        var daq = new FakeDaq
        {
            OnRead = _ => SnetData.OperateResult.CreateFailureResult("boom"),
        };
        var session = new DaqSession(daq, "virtual");

        var samples = await session.ReadAsync(new[] { Span(Pr("p1", Uic.Domain.DataType.UInt16)) }, t.Ct);

        t.Equal(1, samples.Count, "一个点一个结果");
        t.Equal(QualityType.Exception, samples[0].Quality, "整批失败 → 坏值");
        t.Contains(samples[0].Error ?? "", "boom", "错误消息透传");
    }

    private static async Task ReadWithoutDataMarksBad(TestContext t)
    {
        var daq = new FakeDaq
        {
            // 成功但没带逐点数据：拿不到值，只能标坏。
            OnRead = _ => SnetData.OperateResult.CreateSuccessResult("ok"),
        };
        var session = new DaqSession(daq, "virtual");

        var samples = await session.ReadAsync(new[] { Span(Pr("p1", Uic.Domain.DataType.UInt16)) }, t.Ct);

        t.Equal(QualityType.Exception, samples[0].Quality, "无数据成功 → 坏值");
        t.Contains(samples[0].Error ?? "", "read.no_value", "标明原因");
    }

    private static async Task ReadMissingKeyMarksBad(TestContext t)
    {
        var daq = new FakeDaq
        {
            // 回包只有 p2，缺 p1。
            OnRead = _ => Dict(SnetEnum.QualityType.Normal, ("p2", 1.0)),
        };
        var session = new DaqSession(daq, "virtual");

        var samples = await session.ReadAsync(new[] { Span(Pr("p1", Uic.Domain.DataType.UInt16)) }, t.Ct);

        t.Equal(QualityType.Exception, samples[0].Quality, "回包缺键 → 坏值");
    }

    private static async Task WriteSuccessWithoutDataMarksOk(TestContext t)
    {
        var daq = new FakeDaq
        {
            OnWrite = _ => SnetData.OperateResult.CreateSuccessResult("ok"),
        };
        var session = new DaqSession(daq, "virtual");

        var results = await session.WriteAsync(
            new[] { new WriteCommand(Pr("p1", Uic.Domain.DataType.UInt16), DataValue.Number(Uic.Domain.DataType.UInt16, 5)) },
            t.Ct);

        t.Equal(1, results.Count, "一个命令一个结果");
        t.Ok(results[0].Ok, "写入成功信封 → Ok");
    }

    private static async Task WriteFailureMarksAllBad(TestContext t)
    {
        var daq = new FakeDaq
        {
            OnWrite = _ => SnetData.OperateResult.CreateFailureResult("nope"),
        };
        var session = new DaqSession(daq, "virtual");

        var results = await session.WriteAsync(
            new[] { new WriteCommand(Pr("p1", Uic.Domain.DataType.UInt16), DataValue.Number(Uic.Domain.DataType.UInt16, 5)) },
            t.Ct);

        t.Ok(!results[0].Ok, "写入失败 → 非 Ok");
        t.Contains(results[0].Error ?? "", "nope", "失败消息透传");
    }

    private static async Task WriteUsesPerKeyQuality(TestContext t)
    {
        var daq = new FakeDaq
        {
            OnWrite = _ => Dict(SnetEnum.QualityType.Normal, ("p1", 1.0), ("p2", 2.0)),
        };
        var session = new DaqSession(daq, "virtual");

        var results = await session.WriteAsync(
            new[]
            {
                new WriteCommand(Pr("p1", Uic.Domain.DataType.UInt16), DataValue.Number(Uic.Domain.DataType.UInt16, 1)),
                new WriteCommand(Pr("p2", Uic.Domain.DataType.UInt16), DataValue.Number(Uic.Domain.DataType.UInt16, 2)),
            },
            t.Ct);

        t.Ok(results[0].Ok && results[1].Ok, "逐键 Normal → 都 Ok");

        // 反向：把回包质量改成 Exception，逐键质量必须反映失败。
        daq.OnWrite = _ => Dict(SnetEnum.QualityType.Exception, ("p1", 1.0), ("p2", 2.0));
        var bad = await session.WriteAsync(
            new[]
            {
                new WriteCommand(Pr("p1", Uic.Domain.DataType.UInt16), DataValue.Number(Uic.Domain.DataType.UInt16, 1)),
                new WriteCommand(Pr("p2", Uic.Domain.DataType.UInt16), DataValue.Number(Uic.Domain.DataType.UInt16, 2)),
            },
            t.Ct);
        t.Ok(!bad[0].Ok && !bad[1].Ok, "逐键 Exception → 都非 Ok");
    }

    private static async Task WriteMissingKeyMarksBad(TestContext t)
    {
        var daq = new FakeDaq
        {
            OnWrite = _ => Dict(SnetEnum.QualityType.Normal, ("p2", 2.0)),
        };
        var session = new DaqSession(daq, "virtual");

        var results = await session.WriteAsync(
            new[] { new WriteCommand(Pr("p1", Uic.Domain.DataType.UInt16), DataValue.Number(Uic.Domain.DataType.UInt16, 1)) },
            t.Ct);

        t.Ok(!results[0].Ok, "回包带逐点结果却缺键 → 失败");
        t.Contains(results[0].Error ?? "", "write.no_result", "标明原因");
    }

    private static async Task ProbeRequiresOnAndStatus(TestContext t)
    {
        var daq = new FakeDaq
        {
            OnResult = SnetData.OperateResult.CreateFailureResult("no on"),
        };
        var session = new DaqSession(daq, "virtual");
        await t.ThrowsAsync<DriverException>(() => session.ProbeAsync(t.Ct), "On 失败要抛");

        // On 成功但 GetStatus 失败，也必须抛——一半上线不算上线。
        daq.OnResult = SnetData.OperateResult.CreateSuccessResult("on");
        daq.StatusResult = SnetData.OperateResult.CreateFailureResult("no status");
        await t.ThrowsAsync<DriverException>(() => session.ProbeAsync(t.Ct), "GetStatus 失败要抛");

        // 两者都成功才通过。
        daq.StatusResult = SnetData.OperateResult.CreateSuccessResult("status");
        await session.ProbeAsync(t.Ct);
    }

    private static async Task DisposeCallsOff(TestContext t)
    {
        var daq = new FakeDaq();
        var session = new DaqSession(daq, "virtual");

        await session.DisposeAsync();

        t.Ok(daq.OffCalled, "释放会话要关链路（Off）");
    }

    /// <summary>
    /// 订阅链路：<c>SubscribeAsync</c> 建档 → 驱动抛 <c>OnDataEventAsync</c> →
    /// 适配器把 <c>dict&lt;AddressValue&gt;</c> 翻成 <see cref="RawSample"/> → 回调 → <see cref="PointCache"/>。
    ///
    /// 这是 OPC UA/MQTT 迁移（1b）里唯一能脱离真实协议栈验证的环节：用假 <c>IDaq</c>
    /// 直接触发事件，就能把「事件没挂上」「载荷没翻译」「退订没摘事件」三类错各自钉住。
    /// </summary>
    private static async Task SubscriptionPushesSamples(TestContext t)
    {
        var daq = new FakeDaq();
        var session = new DaqSession(daq, "virtual");

        var cache = new PointCache();
        var published = new List<Sample>();
        using var cacheSubscription = cache.Subscribe(s => published.Add(s));

        var received = new TaskCompletionSource<RawSample>(TaskCreationOptions.RunContinuationsAsynchronously);
        var callbacks = 0;

        var subscription = await ((ISubscriptionSession)session).SubscribeAsync(
            new[] { Pr("p1", Uic.Domain.DataType.UInt16) },
            sample =>
            {
                Interlocked.Increment(ref callbacks);
                received.TrySetResult(sample);

                // 引擎消费订阅的方式：把样本写进缓存，由缓存统一通知北向。
                cache.Publish(new Sample("d1", sample.PointId, sample.Value!, sample.Quality,
                    null, sample.DeviceTime, DateTimeOffset.UtcNow, 1), null);

                return ValueTask.CompletedTask;
            },
            t.Ct);

        t.Ok(daq.SubscribedAddress is not null, "订阅真的下发到了驱动");
        t.Equal("p1", daq.SubscribedAddress!.AddressArray[0].AddressName, "订阅地址名取点位 Id");
        t.Equal(TimeSpan.FromMilliseconds(250), subscription.PublishingInterval,
            "驱动回报的发布周期经 ResultData 带到订阅句柄");

        await daq.PushAsync(("p1", 42.0));

        var sample = await received.Task.WaitAsync(TimeSpan.FromSeconds(5), t.Ct);
        t.Equal("p1", sample.PointId, "推送样本带点位 Id");
        t.Equal(QualityType.Normal, sample.Quality, "QualityType.Normal → Good");
        t.Equal(42.0, sample.Value!.AsNumber(), "推送值按点位声明类型归一");

        var cached = cache.Get("d1", "p1");
        t.Ok(cached is not null && cached.Value!.AsNumber() == 42.0, "回调把样本写进了 PointCache");
        t.Equal(1, published.Count, "缓存订阅者收到了一次变化");

        await subscription.DisposeAsync();
        t.Ok(daq.UnsubscribedAddress is not null, "释放订阅会调 UnSubscribeAsync");

        // 退订后再推一条：事件处理程序必须已摘掉，否则回调会继续冲进已释放的消费方。
        await daq.PushAsync(("p1", 99.0));
        await Task.Delay(200, t.Ct);
        t.Equal(1, Volatile.Read(ref callbacks), "退订后事件处理程序已摘掉，不再回调");

        // 订阅本身失败：必须抛，且不能留下一个永不退订的事件处理程序。
        daq.SubscribeResult = SnetData.OperateResult.CreateFailureResult("no subscription");
        var failedCallbacks = 0;

        var failure = await t.ThrowsAsync<DriverException>(
            () => ((ISubscriptionSession)session).SubscribeAsync(
                new[] { Pr("p1", Uic.Domain.DataType.UInt16) },
                _ => { Interlocked.Increment(ref failedCallbacks); return ValueTask.CompletedTask; },
                t.Ct),
            "订阅失败要抛");

        t.Contains(failure.Message, "no subscription", "抛出的消息保留驱动的原因");

        await daq.PushAsync(("p1", 100.0));
        await Task.Delay(200, t.Ct);
        t.Equal(0, Volatile.Read(ref failedCallbacks), "失败的订阅不留悬空事件处理程序");
    }

    // ── 辅助 ────────────────────────────────────────────────────────────

    private static async Task AssertValue(
        TestContext t, Uic.Domain.DataType type, object value, Action<DataValue> check)
    {
        var daq = new FakeDaq
        {
            OnRead = _ => Dict(SnetEnum.QualityType.Normal, ("p1", value)),
        };
        var session = new DaqSession(daq, "virtual");

        var samples = await session.ReadAsync(new[] { Span(Pr("p1", type)) }, t.Ct);
        t.Ok(samples[0].Value is not null, $"{type} 值应非空");
        check(samples[0].Value!);
    }

    private static async Task<QualityType> QualityFor(TestContext t, SnetEnum.QualityType q)
    {
        var daq = new FakeDaq
        {
            OnRead = _ => Dict(q, ("p1", 1.0)),
        };
        var session = new DaqSession(daq, "virtual");
        var samples = await session.ReadAsync(new[] { Span(Pr("p1", Uic.Domain.DataType.UInt16)) }, t.Ct);
        return samples[0].Quality;
    }

    private static SnetData.OperateResult EchoSuccess(SnetData.Address address)
    {
        var dict = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        foreach (var d in address.AddressArray)
            dict[d.AddressName!] = new SnetData.AddressValue(SnetEnum.QualityType.Normal, 1.0, null, null)
            {
                AddressName = d.AddressName,
            };
        return SnetData.OperateResult.CreateSuccessResult("ok", dict);
    }

    private static SnetData.OperateResult Dict(
        SnetEnum.QualityType quality, params (string Name, object Value)[] entries)
    {
        var dict = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        foreach (var (name, value) in entries)
            dict[name] = new SnetData.AddressValue(quality, value, null, null) { AddressName = name };
        return SnetData.OperateResult.CreateSuccessResult("ok", dict);
    }

    private static PointRef Pr(string id, Uic.Domain.DataType type, int count = 0)
        => new(id, Address.Register("holding", 0), type, ByteOrder.ABCD, 1, count);

    private static ReadSpan Span(params PointRef[] points) => new("s0", points);

    private sealed class FakeBasics { }

    /// <summary>
    /// 真实形态的 IDaq 桩：借 <see cref="SnetCore.DaqAbstract{O,D}"/> 实现 15 个接口，
    /// 只覆写本用例需要的动作，其余动作退化为默认成功。
    /// </summary>
    private sealed class FakeDaq : SnetCore.DaqAbstract<FakeDaq, FakeBasics>
    {
        public Func<SnetData.Address, SnetData.OperateResult> OnRead { get; set; } =
            _ => SnetData.OperateResult.CreateSuccessResult("ok");

        public Func<ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)>, SnetData.OperateResult> OnWrite { get; set; } =
            _ => SnetData.OperateResult.CreateSuccessResult("ok");

        public SnetData.OperateResult OnResult { get; set; } = SnetData.OperateResult.CreateSuccessResult("on");
        public SnetData.OperateResult StatusResult { get; set; } = SnetData.OperateResult.CreateSuccessResult("status");
        public SnetData.Address? LastAddress { get; private set; }
        public bool OffCalled { get; private set; }

        public override Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
            => Task.FromResult(OnResult);

        public override Task<SnetData.OperateResult> OffAsync(bool hardClose = false, CancellationToken token = default)
        {
            OffCalled = true;
            return Task.FromResult(SnetData.OperateResult.CreateSuccessResult("off"));
        }

        public override Task<SnetData.OperateResult> ReadAsync(SnetData.Address address, CancellationToken token = default)
        {
            LastAddress = address;
            return Task.FromResult(OnRead(address));
        }

        public override Task<SnetData.OperateResult> WriteAsync(
            ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
            CancellationToken token = default)
            => Task.FromResult(OnWrite(values));

        public override Task<SnetData.OperateResult> SubscribeAsync(SnetData.Address address, CancellationToken token = default)
        {
            SubscribedAddress = address;
            return Task.FromResult(SubscribeResult);
        }

        public SnetData.OperateResult SubscribeResult { get; set; } =
            SnetData.OperateResult.CreateSuccessResult("sub", TimeSpan.FromMilliseconds(250));

        public override Task<SnetData.OperateResult> UnSubscribeAsync(SnetData.Address address, CancellationToken token = default)
        {
            UnsubscribedAddress = address;
            return Task.FromResult(SnetData.OperateResult.CreateSuccessResult("unsub"));
        }

        public SnetData.Address? SubscribedAddress { get; private set; }

        public SnetData.Address? UnsubscribedAddress { get; private set; }

        /// <summary>模拟协议栈的推送线程：把一次变化抛给 OnDataEventAsync 订阅者。</summary>
        public Task PushAsync(params (string Name, object Value)[] entries)
        {
            var dict = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
            foreach (var (name, value) in entries)
                dict[name] = new SnetData.AddressValue(SnetEnum.QualityType.Normal, value, null, null)
                {
                    AddressName = name,
                };

            return RaiseDataAsync(SnetData.EventDataResult.CreateSuccessResult("data", dict));
        }

        public override Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
        {
            return Task.FromResult(StatusResult);
        }

        public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
            => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("obj"));
    }
}