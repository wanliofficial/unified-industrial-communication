using Uic.Domain;
using Uic.Driver.Virtual;

namespace Uic.Tests;

/// <summary>
/// <see cref="VirtualFactory"/> 用例：`Device`/`Channel` → `VirtualBasics` → 单例池。
///
/// 最要紧的一条是「不同设备必须拿到不同实例」：单例池按配置值深比较复用，
/// 若 <see cref="VirtualBasics"/> 忘了带 <see cref="Device.Id"/>，两台波形/故障参数
/// 恰好相同的设备会被判为同一配置、共用同一个 <c>IDaq</c>——表现为「两台设备抢一条
/// 会话、串行错乱」，且只在「参数巧合相同」时复现，极难排查。所以这里把它钉死。
/// </summary>
internal static class VirtualFactoryTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("daq/virtual_factory_protocol", FactoryProtocol));
        tests.Add(new TestCase("daq/virtual_factory_reuses_same_device", ReusesSameDevice));
        tests.Add(new TestCase("daq/virtual_factory_distinct_device_ids_get_distinct_instances", DistinctDevicesGetDistinctInstances));
    }

    private static Task FactoryProtocol(TestContext t)
    {
        t.Equal("virtual", new VirtualFactory().Protocol, "协议名为 virtual");
        return Task.CompletedTask;
    }

    private static Task ReusesSameDevice(TestContext t)
    {
        var factory = new VirtualFactory();
        var channel = Channel0();
        var device = Device0("dev-a");

        var first = factory.Create(device, channel);
        var second = factory.Create(device, channel);

        t.Ok(ReferenceEquals(first, second), "同一设备两次 Create 取回同一实例（单例池复用）");
        return Task.CompletedTask;
    }

    /// <summary>
    /// 两台设备除 Id 外完全一致（同样的波形/故障/量程），也必须拿到不同实例。
    /// 这是 <see cref="VirtualBasics.DeviceId"/> 存在的唯一理由。
    /// </summary>
    private static Task DistinctDevicesGetDistinctInstances(TestContext t)
    {
        var factory = new VirtualFactory();
        var channel = Channel0();

        var a = factory.Create(Device0("dev-a"), channel);
        var b = factory.Create(Device0("dev-b"), channel);

        t.Ok(!ReferenceEquals(a, b), "不同 Device.Id → 不同实例（没被深比较误判为同一配置）");
        return Task.CompletedTask;
    }

    private static Channel Channel0() => new() { Id = "ch0", Protocol = "virtual" };

    private static Device Device0(string id) => new()
    {
        Id = id,
        ChannelId = "ch0",
        Labels = new Dictionary<string, string>(StringComparer.Ordinal)
        {
            ["mode"] = "const",
            ["baseline"] = "5",
        },
    };
}