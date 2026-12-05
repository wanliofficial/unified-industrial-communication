using Uic.Tests;
using Snet.Model.@event;

namespace Snet;

/// <summary>
/// 事件基础设施契约。
///
/// 事件是驱动把「数据/状态/语言」推给订阅者的唯一通道。这里钉住 Snet 的四条铁律：
/// 顺序等待、取消静默、异常隔离到回调、快照语义——漏一条就会在并发场景下
/// 出现「偶发丢事件」或「一个订阅者拖垮其余订阅者」。
/// </summary>
internal static class EventTests
{
    private sealed class ProbeArgs : EventArgsAsync
    {
        public ProbeArgs(CancellationToken ct = default) : base(ct) { }
    }

    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/event/handlers_run_in_registration_order", HandlersRunInRegistrationOrder));
        tests.Add(new TestCase("snet/event/operation_canceled_is_silent", OperationCanceledIsSilent));
        tests.Add(new TestCase("snet/event/other_exception_routed_to_callback", OtherExceptionRoutedToCallback));
        tests.Add(new TestCase("snet/event/remove_handler_stops_firing", RemoveHandlerStopsFiring));
        tests.Add(new TestCase("snet/event/takeover_replaces_snapshot", TakeoverReplacesSnapshot));
        tests.Add(new TestCase("snet/event/null_handler_and_empty", NullHandlerAndEmpty));
        tests.Add(new TestCase("snet/event/args_create_or_default", V(ArgsCreateOrDefault)));
    }

    private static async Task HandlersRunInRegistrationOrder(TestContext t)
    {
        var order = new List<int>();
        var w = new EventingWrapperAsync<ProbeArgs>("ctx", null);
        EventHandlerAsync<ProbeArgs> h1 = (s, e) => { order.Add(1); return Task.CompletedTask; };
        EventHandlerAsync<ProbeArgs> h2 = async (s, e) => { await Task.Yield(); order.Add(2); };
        EventHandlerAsync<ProbeArgs> h3 = (s, e) => { order.Add(3); return Task.CompletedTask; };
        w.AddHandler(h1); w.AddHandler(h2); w.AddHandler(h3);

        await w.InvokeAsync(null, new ProbeArgs());

        t.Equal("1,2,3", string.Join(",", order), "按注册顺序、逐个 await");
    }

    private static async Task OperationCanceledIsSilent(TestContext t)
    {
        var ran = new List<int>();
        var w = new EventingWrapperAsync<ProbeArgs>("ctx", null);
        EventHandlerAsync<ProbeArgs> cancel = (s, e) => throw new OperationCanceledException();
        EventHandlerAsync<ProbeArgs> after = (s, e) => { ran.Add(2); return Task.CompletedTask; };
        w.AddHandler(cancel); w.AddHandler(after);

        await w.InvokeAsync(null, new ProbeArgs());

        t.Equal("2", string.Join(",", ran), "取消异常被静默，后续 handler 仍执行");
    }

    private static async Task OtherExceptionRoutedToCallback(TestContext t)
    {
        Exception? captured = null;
        string? capturedCtx = null;
        var ran = new List<int>();
        var w = new EventingWrapperAsync<ProbeArgs>("my-ctx",
            (ex, ctx, ct) => { captured = ex; capturedCtx = ctx; return Task.CompletedTask; });
        EventHandlerAsync<ProbeArgs> boom = (s, e) => throw new InvalidOperationException("boom");
        EventHandlerAsync<ProbeArgs> after = (s, e) => { ran.Add(2); return Task.CompletedTask; };
        w.AddHandler(boom); w.AddHandler(after);

        await w.InvokeAsync(null, new ProbeArgs());

        t.Ok(captured is InvalidOperationException, "普通异常被交给 onException");
        t.Equal("my-ctx", capturedCtx, "回调收到构造时的 context");
        t.Equal("2", string.Join(",", ran), "回调成功处理后继续触发后续 handler");
    }

    private static async Task RemoveHandlerStopsFiring(TestContext t)
    {
        var count = 0;
        EventHandlerAsync<ProbeArgs> h = (s, e) => { count++; return Task.CompletedTask; };
        var w = new EventingWrapperAsync<ProbeArgs>("ctx", null);
        w.AddHandler(h);
        await w.InvokeAsync(null, new ProbeArgs());
        w.RemoveHandler(h);
        await w.InvokeAsync(null, new ProbeArgs());

        t.Equal(1, count, "移除后不再触发");
        t.Ok(w.IsEmpty, "移除最后一个后 IsEmpty");
    }

    private static async Task TakeoverReplacesSnapshot(TestContext t)
    {
        var ran = new List<string>();
        EventHandlerAsync<ProbeArgs> fromA = (s, e) => { ran.Add("A"); return Task.CompletedTask; };
        var a = new EventingWrapperAsync<ProbeArgs>("A", null);
        a.AddHandler(fromA);

        var b = new EventingWrapperAsync<ProbeArgs>("B", null);
        b.Takeover(in a);

        await b.InvokeAsync(null, new ProbeArgs());
        t.Equal("A", string.Join(",", ran), "接管后 b 持有 a 的订阅");
    }

    private static async Task NullHandlerAndEmpty(TestContext t)
    {
        var w = new EventingWrapperAsync<ProbeArgs>("ctx", null);
        t.Ok(w.IsEmpty, "初始为空");
        w.AddHandler(null);
        w.RemoveHandler(null);
        t.Ok(w.IsEmpty, "null 增删均为无操作");
        await w.InvokeAsync(null, new ProbeArgs()); // 空触发不抛
        t.Ok(true, "空触发安全");
    }

    private static void ArgsCreateOrDefault(TestContext t)
    {
        var none = EventArgsAsync.CreateOrDefault();
        t.Ok(ReferenceEquals(none, EventArgsAsync.Empty), "不可取消 → 返回 Empty 单例");

        using var cts = new CancellationTokenSource();
        var withCt = EventArgsAsync.CreateOrDefault(cts.Token);
        t.Ok(!ReferenceEquals(withCt, EventArgsAsync.Empty), "可取消 → 新实例");
        t.Equal(cts.Token, withCt.CancellationToken, "令牌透传");
    }
}