using Uic.Tests;
using Snet.Model.data;
using Snet.Model.@enum;

namespace Snet;

/// <summary>
/// 结果模型契约。
///
/// OperateResult 是所有操作（读/写/连接/组包）唯一的返回信封。这里钉住继承链、
/// 工厂默认值（RunTime=8ms 是 Snet 的既定常数，不是「真的耗时」）以及
/// GetSource/GetDetails 的解构语义——它们一旦漂移，上层所有 `if (result.Status)`
/// 分支都会悄悄走向错误的路径。
/// </summary>
internal static class ResultTests
{
    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/result/success_defaults", V(SuccessDefaults)));
        tests.Add(new TestCase("snet/result/success_with_typed_data", V(SuccessWithTypedData)));
        tests.Add(new TestCase("snet/result/failure_defaults", V(FailureDefaults)));
        tests.Add(new TestCase("snet/result/getsource_is_type_checked", V(GetSourceIsTypeChecked)));
        tests.Add(new TestCase("snet/result/getdetails_overloads", V(GetDetailsOverloads)));
        tests.Add(new TestCase("snet/result/tostring_is_json", V(ToStringIsJson)));
        tests.Add(new TestCase("snet/result/event_data_result", V(EventDataResultCase)));
        tests.Add(new TestCase("snet/result/event_language_result", V(EventLanguageResultCase)));
        tests.Add(new TestCase("snet/result/custom_exception_carries_site", V(CustomExceptionCarriesSite)));
        tests.Add(new TestCase("snet/result/time_defaults_to_now", V(TimeDefaultsToNow)));
    }

    private static void SuccessDefaults(TestContext t)
    {
        var r = OperateResult.CreateSuccessResult("ok");
        t.Ok(r.Status, "成功 Status=true");
        t.Equal("ok", r.Message, "消息原样透传");
        t.Equal(8, r.RunTime, "工厂默认 RunTime=8ms");
        t.Ok(r.ResultData is null, "无数据时为 null");
    }

    private static void SuccessWithTypedData(TestContext t)
    {
        var payload = new { Value = 42 };
        var r = OperateResult.CreateSuccessResult("ok", payload);
        t.Ok(ReferenceEquals(payload, r.GetSource<object>()), "GetSource 取回同一引用");
        t.Equal(8, r.RunTime, "带数据仍默认 8ms");

        var r2 = OperateResult.CreateSuccessResult("ok", 7, runTime: 12);
        t.Equal(12, r2.RunTime, "显式 runTime 生效");
        t.Equal(7, r2.GetSource<int>(), "值类型取回");
    }

    private static void FailureDefaults(TestContext t)
    {
        var r = OperateResult.CreateFailureResult("bad");
        t.Ok(!r.Status, "失败 Status=false");
        t.Equal("bad", r.Message, "失败消息");
        t.Equal(8, r.RunTime, "失败也默认 8ms");
    }

    private static void GetSourceIsTypeChecked(TestContext t)
    {
        var r = OperateResult.CreateSuccessResult("ok", "hello");
        t.Equal(default(int), r.GetSource<int>(), "类型不符 → default");
        t.Equal("hello", r.GetSource<string>(), "类型相符 → 取回");
    }

    private static void GetDetailsOverloads(TestContext t)
    {
        var r = new ResultModel(true, "msg", 123);

        t.Ok(r.GetDetails(out object? d1), "out object 返回 Status");
        t.Equal(123, d1, "out object 载荷");
        t.Ok(r.GetDetails(out int d2), "out T 返回 Status");
        t.Equal(123, d2, "out T 载荷");

        t.Ok(r.GetDetails(out object? d3, out string? m1), "out data,msg");
        t.Equal(123, d3, "data");
        t.Equal("msg", m1, "msg");
        t.Ok(r.GetDetails(out string? m2, out object? d4), "out msg,data");
        t.Equal("msg", m2, "msg");
        t.Equal(123, d4, "data");

        t.Ok(r.GetDetails(out string? m3, out int d5), "out msg,T");
        t.Equal("msg", m3, "msg");
        t.Equal(123, d5, "T");
    }

    private static void ToStringIsJson(TestContext t)
    {
        var json = OperateResult.CreateSuccessResult("ok").ToString();
        t.Contains(json, "\"Status\"", "JSON 含 Status 字段");
        t.Contains(json, "\"Message\"", "JSON 含 Message 字段");
        t.Ok(!json.Contains("CancellationToken", StringComparison.Ordinal), "取消令牌被忽略");
    }

    private static void EventDataResultCase(TestContext t)
    {
        var ok = EventDataResult.CreateSuccessResult("done", 5);
        t.Ok(ok.GetDetails(out EventDataResult full), "GetDetails(out EventDataResult)");
        t.Ok(ReferenceEquals(full, ok), "返回自身");
        t.Equal(5, ok.GetSource<int>(), "数据透传");

        var bad = EventDataResult.CreateFailureResult("no");
        t.Ok(!bad.Status, "失败");
    }

    private static void EventLanguageResultCase(TestContext t)
    {
        var ok = EventLanguageResult.CreateSuccessResult("切换", LanguageType.en);
        t.Ok(ok.Status, "成功");
        t.Equal(LanguageType.en, ok.Language, "带语言");
        t.Ok(ok.GetDetails(out string? msg, out LanguageType? lang), "GetDetails msg,lang");
        t.Equal("切换", msg, "msg");
        t.Equal(LanguageType.en, lang, "lang");

        var bad = EventLanguageResult.CreateFailureResult("err");
        t.Ok(!bad.Status, "失败");
    }

    private static void CustomExceptionCarriesSite(TestContext t)
    {
        var ex = CustomException.Create("oops");
        var text = ex.Message;
        t.Contains(text, "the CustomExceptionCarriesSite method", "含方法名（CallerMemberName）");
        t.Contains(text, "line exception: oops", "含固定尾段与原始消息");
    }

    private static void TimeDefaultsToNow(TestContext t)
    {
        var before = DateTime.Now.AddMinutes(-1);
        var r = OperateResult.CreateSuccessResult("ok");
        t.Ok(r.Time >= before && r.Time <= DateTime.Now.AddMinutes(1), "Time 默认为当前时间");
    }
}