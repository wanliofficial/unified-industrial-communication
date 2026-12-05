using System.Collections.Concurrent;
using Uic.Tests;
using Snet.Core;
using Snet.Core.communication;
using Snet.Core.icq;
using Snet.Core.instance;
using Snet.Core.management;
using Snet.Model.data;
using Snet.Model.@enum;
using Snet.Model.@interface;

namespace Snet;

/// <summary>
/// 运行时桩与收口探针。
///
/// 子项目 0 要让「已经能完整继承 IDaq」这件事先在编译层成立，而不引入重型运行时。
/// FullProbe 特意把各桩（LogManager / WebAPI / MessageBus / MQ / ICQ / ObjectBase /
/// EventManager / ServiceManager / InstanceManager）都接进来：任何一个桩方法缺失，
/// 这个探针就编译不过——这是本任务唯一有意义的「断言」。
/// </summary>
internal static class FullProbeTests
{
    public sealed class FullCfg
    {
        public string Ip { get; set; } = "";
        public FullCfg() { }
        public FullCfg(string ip) { Ip = ip; }
    }

    public sealed class FullProbe : DaqAbstract<FullProbe, FullCfg>
    {
        public FullProbe() { }
        public FullProbe(FullCfg cfg) { }

        public override Task<OperateResult> OnAsync(CancellationToken token = default)
        {
            LogManager.Debug($"FullProbe.On {typeof(FullProbe).Name}");
            return Task.FromResult(OperateResult.CreateSuccessResult("on"));
        }

        public override Task<OperateResult> OffAsync(bool hardClose = false, CancellationToken token = default)
            => Task.FromResult(OperateResult.CreateSuccessResult("off"));

        public override Task<OperateResult> ReadAsync(Address address, CancellationToken token = default)
            => Task.FromResult(OperateResult.CreateSuccessResult("read", address));

        public override Task<OperateResult> WriteAsync(
            ConcurrentDictionary<string, (object value, EncodingType? encodingType)> values, CancellationToken token = default)
            => Task.FromResult(OperateResult.CreateSuccessResult("write", values));

        public override Task<OperateResult> SubscribeAsync(Address address, CancellationToken token = default)
            => Task.FromResult(OperateResult.CreateSuccessResult("sub", address));

        public override Task<OperateResult> UnSubscribeAsync(Address address, CancellationToken token = default)
            => Task.FromResult(OperateResult.CreateSuccessResult("unsub", address));

        public override Task<OperateResult> GetStatusAsync(CancellationToken token = default)
            => Task.FromResult(OperateResult.CreateSuccessResult("status", true));

        public override Task<OperateResult> GetBaseObjectAsync(CancellationToken token = default)
            => Task.FromResult(ObjectBaseHelper.GetBaseObject(this));

        // 叠加桩：WebAPI / MessageBus / MQ / ICQ / EventManager 全部走一遍。
        public override OperateResult WAOn(WAModel wAModel)
        {
            var r = WebAPI.Instance.Start(wAModel);
            MessageBus.Instance.Publish("wa/on", wAModel);
            MQ.Instance.Publish("wa/on", wAModel);
            ICQ.Instance.Send("wa/on", new byte[] { 0x01 });
            EventManager.Instance.RaiseDataAsync(EventDataResult.CreateSuccessResult("wa/on")).GetAwaiter().GetResult();
            return r;
        }
    }

    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/stubs/fullprobe_compiles_and_is_idaq", V(FullProbeCompiles)));
        tests.Add(new TestCase("snet/stubs/fullprobe_runs", V(FullProbeRuns)));
        tests.Add(new TestCase("snet/stubs/logmanager_is_safe", V(LogManagerIsSafe)));
        tests.Add(new TestCase("snet/stubs/instance_manager_roundtrip", V(InstanceManagerRoundtrip)));
        tests.Add(new TestCase("snet/stubs/service_manager_lifecycle", V(ServiceManagerLifecycle)));
        tests.Add(new TestCase("snet/stubs/communication_stubs", V(CommunicationStubs)));
        tests.Add(new TestCase("snet/stubs/event_and_language_manager", V(EventAndLanguageManager)));
    }

    private static void FullProbeCompiles(TestContext t)
    {
        var probe = FullProbe.Instance(new FullCfg("3.3.3.3"));
        t.Ok(probe is IDaq, "FullProbe 是 IDaq");
        t.Ok(probe is ILog && probe is ILanguage && probe is IWA && probe is IObject, "叠加 ILog/ILanguage/IWA/IObject");
    }

    private static void FullProbeRuns(TestContext t)
    {
        var probe = FullProbe.Instance(new FullCfg("3.3.3.4"));
        t.Ok(probe.On().Status, "On 成功");
        t.Ok(probe.GetBaseObject().Status, "GetBaseObject 成功");
        t.Ok(probe.WAOn(new WAModel()).Status, "WAOn 走桩成功");
    }

    private static void LogManagerIsSafe(TestContext t)
    {
        LogManager.Debug("snet stub debug");
        LogManager.Trace("snet stub trace");
        LogManager.Info("snet stub info");
        LogManager.Warning("snet stub warning");
        LogManager.Error("snet stub error");
        t.Ok(true, "LogManager 写日志不抛");
    }

    private static void InstanceManagerRoundtrip(TestContext t)
    {
        var probe = FullProbe.Instance(new FullCfg("3.3.3.5"));
        InstanceManager.Register("probe-1", probe);
        t.Ok(ReferenceEquals(probe, InstanceManager.Get("probe-1")), "注册-取回同引用");
        t.Ok(InstanceManager.Remove("probe-1"), "移除成功");
        t.Ok(InstanceManager.Get("probe-1") is null, "移除后取回 null");

        var window = new InstanceWindow();
        window.Register("w1", probe);
        t.Ok(ReferenceEquals(probe, window.Get("w1")), "InstanceWindow 注册-取回同引用");
    }

    private static void ServiceManagerLifecycle(TestContext t)
    {
        var probe = FullProbe.Instance(new FullCfg("3.3.3.6"));
        var sm = new ServiceManager<FullProbe, FullCfg>(probe);
        t.Ok(!sm.IsRunning, "初始未运行");
        sm.Start();
        t.Ok(sm.IsRunning, "Start 后运行");
        sm.Stop();
        t.Ok(!sm.IsRunning, "Stop 后停止");
    }

    private static void CommunicationStubs(TestContext t)
    {
        t.Ok(WebAPI.Instance.Start(new WAModel()).Status, "WebAPI.Start 成功");
        t.Ok(MessageBus.Instance.Publish("t", 1).Status, "MessageBus.Publish 成功");
        t.Ok(MQ.Instance.Publish("t", 1).Status, "MQ.Publish 成功");
        t.Ok(ICQ.Instance.Send("t", new byte[] { 1 }).Status, "ICQ.Send 成功");
    }

    private static void EventAndLanguageManager(TestContext t)
    {
        EventManager.Instance.RaiseDataAsync(EventDataResult.CreateSuccessResult("e")).GetAwaiter().GetResult();
        t.Ok(EventManager.Instance is IEventManager, "EventManager 实现 IEventManager");

        LanguageManager.Instance.SetLanguage(LanguageType.en);
        t.Equal(LanguageType.en, LanguageManager.Instance.GetLanguage(), "语言管理器往返");
    }
}