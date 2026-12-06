using Snet.Model.@interface;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// 协议工厂注册表用例。
///
/// 只测注册/查找这一层纯逻辑，不真正 <c>Create</c> 出 <c>IDaq</c>——那要每个协议各自的
/// 配置与传输，不属于注册表的职责范围。注册本身错了（重复协议被静默覆盖、
/// 未注册协议返回 null），会在运行时表现成「两台设备串了」或「协议少了却不报错」，
/// 是最难查的一类问题，所以这里把边界钉死。
/// </summary>
internal static class DaqRegistryTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("daq/registry_register_and_get", RegisterAndGet));
        tests.Add(new TestCase("daq/registry_rejects_duplicate_protocol", RejectsDuplicateProtocol));
        tests.Add(new TestCase("daq/registry_get_unregistered_throws", GetUnregisteredThrows));
        tests.Add(new TestCase("daq/registry_try_get", TryGet));
        tests.Add(new TestCase("daq/registry_protocols_sorted", ProtocolsSorted));
        tests.Add(new TestCase("daq/registry_protocol_lookup_is_case_insensitive", CaseInsensitive));
    }

    private static Task RegisterAndGet(TestContext t)
    {
        var registry = new DaqRegistry();
        var factory = new StubFactory("virtual");

        registry.Register(factory);

        t.Ok(ReferenceEquals(factory, registry.Get("virtual")), "Get 取回注册过的同一个工厂");
        return Task.CompletedTask;
    }

    /// <summary>
    /// 同一协议注册两次必须拒绝，并保留第一个。
    ///
    /// 「先写表再抛」会留下第二个覆盖第一个的半残状态；这里不只看抛没抛，
    /// 还断言取回的仍是第一个——这才是「拒绝时不破坏既有条目」的凭证。
    /// </summary>
    private static Task RejectsDuplicateProtocol(TestContext t)
    {
        var registry = new DaqRegistry();
        var first = new StubFactory("modbus-tcp");
        var second = new StubFactory("modbus-tcp");

        registry.Register(first);
        var ex = t.Throws<InvalidOperationException>(() => registry.Register(second), "重复协议被拒");

        t.Contains(ex.Message, "modbus-tcp", "错误消息指出冲突的协议名");
        t.Ok(ReferenceEquals(first, registry.Get("modbus-tcp")), "被拒后取回的仍是第一个工厂");
        return Task.CompletedTask;
    }

    private static Task GetUnregisteredThrows(TestContext t)
    {
        var registry = new DaqRegistry();

        var ex = t.Throws<KeyNotFoundException>(() => registry.Get("nope"), "未注册协议抛错");
        t.Contains(ex.Message, "nope", "错误消息指出缺失的协议名");
        return Task.CompletedTask;
    }

    private static Task TryGet(TestContext t)
    {
        var registry = new DaqRegistry();
        var factory = new StubFactory("s7");
        registry.Register(factory);

        t.Ok(registry.TryGet("s7", out var hit) && ReferenceEquals(hit, factory), "已注册协议 TryGet 成功");
        t.Ok(!registry.TryGet("missing", out _), "未注册协议 TryGet 返回 false");
        return Task.CompletedTask;
    }

    private static Task ProtocolsSorted(TestContext t)
    {
        var registry = new DaqRegistry();
        registry.Register(new StubFactory("s7"));
        registry.Register(new StubFactory("bacnet"));
        registry.Register(new StubFactory("modbus-tcp"));

        t.Equal("bacnet,modbus-tcp,s7", string.Join(",", registry.Protocols), "协议名按序排列");
        return Task.CompletedTask;
    }

    /// <summary>
    /// 协议名大小写不敏感：配置里写 "Virtual" 与工厂声明的 "virtual" 是同一协议。
    /// 否则「改了大小写就找不到驱动」会变成一类无从排查的启动失败。
    /// </summary>
    private static Task CaseInsensitive(TestContext t)
    {
        var registry = new DaqRegistry();
        var factory = new StubFactory("virtual");
        registry.Register(factory);

        t.Ok(ReferenceEquals(factory, registry.Get("VIRTUAL")), "大小写不同的协议名命中了同一个工厂");
        t.Ok(registry.TryGet("Virtual", out _), "TryGet 也大小写不敏感");
        return Task.CompletedTask;
    }

    /// <summary>最小工厂桩：本组用例只测注册表，不真正造 IDaq。</summary>
    private sealed class StubFactory(string protocol) : IDaqFactory
    {
        public string Protocol { get; } = protocol;

        public IDaq Create(Device device, Channel channel) =>
            throw new NotSupportedException("本用例只测注册表，不创建实例");
    }
}