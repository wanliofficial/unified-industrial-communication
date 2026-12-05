using System.Reflection;
using Uic.Tests;
using Snet.Model.@interface;
using Snet.Model.data;
using Snet.Model.@enum;
using Snet.Model.@event;

namespace Snet;

/// <summary>
/// IDaq 与 15 个组件接口的契约。
///
/// 这里用反射钉住「IDaq 组合了哪些能力」以及若干关键签名：
/// 驱动的所有调用点都编译期绑定到这些签名，一旦漏一个接口或改错返回类型，
/// 下游不是「行为微妙变化」而是整块编译失败/运行时绑定到错误重载。
/// 反射断言能在接口层就拦住这类回归，而不必等到 Task 10 的 DaqAbstract 才暴露。
/// </summary>
internal static class InterfaceTests
{
    private static readonly Type[] ComponentInterfaces =
    {
        typeof(IOn), typeof(IOff), typeof(IRead), typeof(IWrite), typeof(ISubscribe),
        typeof(IStatus), typeof(IEvent), typeof(IArgs), typeof(IInstance), typeof(ILog),
        typeof(IWA), typeof(IObject), typeof(ILanguage), typeof(IClone), typeof(IPacker),
    };

    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/interface/idaq_composes_15", V(IdaqComposes15)));
        tests.Add(new TestCase("snet/interface/subscribe_is_event", V(SubscribeIsEvent)));
        tests.Add(new TestCase("snet/interface/read_signature", V(ReadSignature)));
        tests.Add(new TestCase("snet/interface/write_overloads", V(WriteOverloads)));
        tests.Add(new TestCase("snet/interface/language_returns_raw", V(LanguageReturnsRaw)));
        tests.Add(new TestCase("snet/interface/packer_six_methods", V(PackerSixMethods)));
        tests.Add(new TestCase("snet/interface/event_six_events", V(EventSixEvents)));
        tests.Add(new TestCase("snet/interface/log_and_instance", V(LogAndInstance)));
        tests.Add(new TestCase("snet/interface/logmodel_defaults", V(LogModelDefaults)));
    }

    private static void IdaqComposes15(TestContext t)
    {
        var implemented = typeof(IDaq).GetInterfaces();
        foreach (var i in ComponentInterfaces)
            t.Ok(implemented.Contains(i), $"IDaq : {i.Name}");

        t.Ok(typeof(IDisposable).IsAssignableFrom(typeof(IDaq)), "IDaq : IDisposable");
        t.Ok(typeof(IAsyncDisposable).IsAssignableFrom(typeof(IDaq)), "IDaq : IAsyncDisposable");
    }

    private static void SubscribeIsEvent(TestContext t)
    {
        t.Ok(typeof(IEvent).IsAssignableFrom(typeof(ISubscribe)), "ISubscribe : IEvent");
    }

    private static void ReadSignature(TestContext t)
    {
        var read = typeof(IRead).GetMethod("Read", new[] { typeof(Address) });
        t.Ok(read is not null, "IRead.Read(Address)");
        t.Equal(typeof(OperateResult), read!.ReturnType, "Read 返回 OperateResult");

        var readAsync = typeof(IRead).GetMethod("ReadAsync", new[] { typeof(Address), typeof(CancellationToken) });
        t.Ok(readAsync is not null, "IRead.ReadAsync(Address, CancellationToken)");
        t.Equal(typeof(Task<OperateResult>), readAsync!.ReturnType, "ReadAsync 返回 Task<OperateResult>");
    }

    private static void WriteOverloads(TestContext t)
    {
        var writes = typeof(IWrite).GetMethods().Where(m => m.Name == "Write").ToArray();
        var writeAsync = typeof(IWrite).GetMethods().Where(m => m.Name == "WriteAsync").ToArray();
        t.Equal(3, writes.Length, "Write 3 组重载");
        t.Equal(3, writeAsync.Length, "WriteAsync 3 组重载");

        // 三组写入形态都应存在：裸值 / 值+编码 / WriteModel。
        t.Ok(writes.Any(m => m.GetParameters()[0].ParameterType == typeof(System.Collections.Concurrent.ConcurrentDictionary<string, object>)), "裸值重载");
        t.Ok(writes.Any(m => m.GetParameters()[0].ParameterType == typeof(System.Collections.Concurrent.ConcurrentDictionary<string, (object, EncodingType?)>)), "值+编码重载");
        t.Ok(writes.Any(m => m.GetParameters()[0].ParameterType == typeof(System.Collections.Concurrent.ConcurrentDictionary<string, WriteModel>)), "WriteModel 重载");
    }

    private static void LanguageReturnsRaw(TestContext t)
    {
        t.Equal(typeof(LanguageType), typeof(ILanguage).GetMethod("GetLanguage")!.ReturnType, "GetLanguage 返回 LanguageType");
        var getValue = typeof(ILanguage).GetMethod("GetLanguageValue")!;
        t.Equal(typeof(string), getValue.ReturnType, "GetLanguageValue 返回 string");
        t.Equal(typeof(bool), typeof(ILanguage).GetMethod("SetLanguage")!.ReturnType, "SetLanguage 返回 bool");
        t.Ok(typeof(ILanguage).GetProperty("LanguageOperate") is not null, "LanguageOperate 属性");
    }

    private static void PackerSixMethods(TestContext t)
    {
        var methods = typeof(IPacker).GetMethods().Where(m => m.Name is "Packer" or "PackerAsync" or "UnPacker" or "UnPackerAsync").ToArray();
        t.Equal(6, methods.Length, "IPacker 共 6 个方法（3 对同步/异步）");
        t.Ok(methods.Any(m => m.Name == "Packer"), "Packer 同步");
        t.Ok(methods.Any(m => m.Name == "PackerAsync"), "Packer 异步");
        t.Equal(4, methods.Count(m => m.Name is "UnPacker" or "UnPackerAsync"), "UnPacker 两对（单点+字典）");
    }

    private static void EventSixEvents(TestContext t)
    {
        var events = typeof(IEvent).GetEvents();
        t.Equal(6, events.Length, "IEvent 6 个事件");
        t.Ok(events.Any(e => e.Name == "OnDataEvent" && e.EventHandlerType == typeof(EventHandler<EventDataResult>)), "OnDataEvent");
        t.Ok(events.Any(e => e.Name == "OnDataEventAsync" && e.EventHandlerType == typeof(EventHandlerAsync<EventDataResult>)), "OnDataEventAsync");
    }

    private static void LogAndInstance(TestContext t)
    {
        t.Equal(4, typeof(ILog).GetMethods().Count(m => m.Name == "LogOperateSet"), "LogOperateSet 4 组重载");
        t.Ok(typeof(ILog).GetMethod("LogOperateGet") is not null, "LogOperateGet");

        var creates = typeof(IInstance).GetMethods().Where(m => m.Name == "CreateInstance").ToArray();
        t.Ok(creates.Any(m => m.IsGenericMethodDefinition), "CreateInstance<T> 泛型");
        t.Ok(creates.Any(m => !m.IsGenericMethodDefinition && m.GetParameters()[0].ParameterType == typeof(string)), "CreateInstance(string)");
    }

    private static void LogModelDefaults(TestContext t)
    {
        var m = new LogModel();
        t.Ok(m.Out, "Out 默认 true");
        t.Ok(m.ConsoleOut is null, "ConsoleOut 默认 null");
        t.Equal("logs", m.FolderName, "FolderName 默认 logs");
        t.Equal("details", m.GrassrootsDefaultFolderName, "GrassrootsDefaultFolderName 默认 details");
        t.Equal(".log", m.FileSuffix, "FileSuffix 默认 .log");
        t.Equal(AppContext.BaseDirectory, m.FileLocation, "FileLocation 默认程序目录");
        t.Equal("yyyy-MM-dd HH:mm:ss.ffffff", m.InfoTimeFormat, "InfoTimeFormat 默认含微秒");
        t.Equal(30, m.HistoryTime, "HistoryTime 默认 30 天");
        t.Ok(m.Notice is null && m.NoticeAsync is null, "通知回调默认 null");
    }
}