using System.Collections.Concurrent;
using System.Reflection;
using Uic.Tests;
using Snet.Core.extend;
using Snet.Model.data;

namespace Snet;

/// <summary>
/// CoreUnify 单例池契约。
///
/// 单例池是「同一份配置只服务一个连接」的根基：配置相同必须拿回同一实例，
/// 否则会出现两条 TCP 连接同时打同一个 PLC；配置不同必须各自独立，
/// 否则改一个设备的参数会悄悄改到另一个。这里钉住深比较、克隆不入池、
/// 按身份释放、255 上限四条。
/// </summary>
internal static class CoreUnifyTests
{
    /// <summary>普通类（不重写 Equals）：只有深比较能识别「值相等但引用不同」。</summary>
    public sealed class TestCfg
    {
        public string Ip { get; set; } = "";
        public int Port { get; set; }
        public TestCfg() { }
        public TestCfg(string ip, int port) { Ip = ip; Port = port; }
    }

    public sealed class TestOp : CoreUnify<TestOp, TestCfg>
    {
        public TestOp() { }
        public TestOp(TestCfg cfg) { Cfg = cfg; }
        public TestCfg? Cfg { get; }
    }

    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/coreunify/same_values_same_instance", SameValuesSameInstance));
        tests.Add(new TestCase("snet/coreunify/different_config_different_instance", DifferentConfigDifferentInstance));
        tests.Add(new TestCase("snet/coreunify/clone_not_in_pool", V(CloneNotInPool)));
        tests.Add(new TestCase("snet/coreunify/dispose_removes_by_identity", DisposeRemovesByIdentity));
        tests.Add(new TestCase("snet/coreunify/safe_file_name", V(SafeFileNameCase)));
        tests.Add(new TestCase("snet/coreunify/max_255_cap", MaxCap));
    }

    private static void ResetPool(TestContext t)
    {
        var field = typeof(CoreUnify<TestOp, TestCfg>)
            .GetField("objList", BindingFlags.NonPublic | BindingFlags.Static)!;
        var pool = (ConcurrentDictionary<TestCfg, TestOp>)field.GetValue(null)!;
        pool.Clear();
        t.Ok(pool.IsEmpty, "池已清空");
    }

    private static async Task SameValuesSameInstance(TestContext t)
    {
        ResetPool(t);
        var a = await TestOp.InstanceAsync(new TestCfg("1.1.1.1", 502));
        var b = await TestOp.InstanceAsync(new TestCfg("1.1.1.1", 502));
        t.Ok(ReferenceEquals(a, b), "配置值相等（引用不同）→ 同一实例");
    }

    private static async Task DifferentConfigDifferentInstance(TestContext t)
    {
        ResetPool(t);
        var a = await TestOp.InstanceAsync(new TestCfg("1.1.1.1", 502));
        var b = await TestOp.InstanceAsync(new TestCfg("1.1.1.1", 503));
        t.Ok(!ReferenceEquals(a, b), "端口不同 → 不同实例");
    }

    private static void CloneNotInPool(TestContext t)
    {
        ResetPool(t);
        var a = TestOp.Instance(new TestCfg("1.1.1.1", 502));
        var r = a.CloneThis();
        t.Ok(r.Status, "CloneThis 成功");
        var clone = r.ResultData as TestOp;
        t.Ok(clone is not null, "ResultData 是 TestOp");
        t.Ok(!ReferenceEquals(a, clone), "克隆是新引用");
        t.Ok(!PoolContains(clone!), "克隆不在池中");
    }

    private static async Task DisposeRemovesByIdentity(TestContext t)
    {
        ResetPool(t);
        var a = await TestOp.InstanceAsync(new TestCfg("1.1.1.1", 502));
        var b = await TestOp.InstanceAsync(new TestCfg("2.2.2.2", 502));

        a.Dispose();

        t.Ok(!PoolContains(a), "A 已从池中移除");
        t.Ok(PoolContains(b), "B 仍在池中（按身份移除，未误删）");
        var b2 = await TestOp.InstanceAsync(new TestCfg("2.2.2.2", 502));
        t.Ok(ReferenceEquals(b, b2), "同配置仍拿到 B");
    }

    private static void SafeFileNameCase(TestContext t)
    {
        t.Equal("c.txt", CoreUnify<TestOp, TestCfg>.SafeFileName("a/b\\c.txt"), "取最后一段");
        t.Equal("", CoreUnify<TestOp, TestCfg>.SafeFileName(null), "null → 空串");
        t.Equal("", CoreUnify<TestOp, TestCfg>.SafeFileName(""), "空串 → 空串");
    }

    private static async Task MaxCap(TestContext t)
    {
        ResetPool(t);
        for (var i = 0; i < 255; i++)
            await TestOp.InstanceAsync(new TestCfg("10.0.0.1", i + 1));

        var field = typeof(CoreUnify<TestOp, TestCfg>)
            .GetField("objList", BindingFlags.NonPublic | BindingFlags.Static)!;
        var pool = (ConcurrentDictionary<TestCfg, TestOp>)field.GetValue(null)!;
        t.Equal(255, pool.Count, "已灌满 255");

        var overflow = await TestOp.InstanceAsync(new TestCfg("10.0.0.1", 999));
        t.Equal(255, pool.Count, "第 256 个不再入池");
        t.Ok(PoolContains(overflow), "触顶返回已登记实例");
    }

    private static bool PoolContains(TestOp op)
    {
        var field = typeof(CoreUnify<TestOp, TestCfg>)
            .GetField("objList", BindingFlags.NonPublic | BindingFlags.Static)!;
        var pool = (ConcurrentDictionary<TestCfg, TestOp>)field.GetValue(null)!;
        return pool.Values.Any(v => ReferenceEquals(v, op));
    }
}