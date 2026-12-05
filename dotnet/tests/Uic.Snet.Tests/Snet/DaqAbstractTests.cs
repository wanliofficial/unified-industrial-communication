using System.Collections.Concurrent;
using System.Text;
using Uic.Tests;
using Snet.Core;
using Snet.Core.handler;
using Snet.Model.data;
using Snet.Model.@enum;
using Snet.Model.@interface;

namespace Snet;

/// <summary>
/// DaqAbstract 与编码助手契约。
///
/// DaqAbstract 把 IDaq 的「主机/连接/读写/订阅」压成 8 个抽象方法，具体驱动只实现
/// 这 8 个即可获得完整 IDaq 能力（同步包装、便捷写重载、组包委托）。这里钉住：
/// 同步包装确实落到异步实现、WriteModel 便捷重载在类型不匹配时返回失败结果
/// （而不是把异常抛穿）、以及 CodePages 已注册（否则 936 在 Linux 上直接不可用）。
/// </summary>
internal static class DaqAbstractTests
{
    public sealed class FakeCfg
    {
        public string Ip { get; set; } = "";
        public FakeCfg() { }
        public FakeCfg(string ip) { Ip = ip; }
    }

    public sealed class FakeDev : DaqAbstract<FakeDev, FakeCfg>
    {
        public FakeDev() { }
        public FakeDev(FakeCfg cfg) { }

        public override Task<OperateResult> OnAsync(CancellationToken token = default)
            => Task.FromResult(OperateResult.CreateSuccessResult("on"));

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
            => Task.FromResult(OperateResult.CreateSuccessResult("status"));

        public override Task<OperateResult> GetBaseObjectAsync(CancellationToken token = default)
            => Task.FromResult(OperateResult.CreateSuccessResult("object", this));
    }

    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/daqabstract/sync_wrappers", V(SyncWrappers)));
        tests.Add(new TestCase("snet/daqabstract/writemodel_conversion_failure", WriteModelConversionFailure));
        tests.Add(new TestCase("snet/daqabstract/writemodel_success", WriteModelSuccess));
        tests.Add(new TestCase("snet/daqabstract/encoding_gb2312", V(EncodingGb2312)));
        tests.Add(new TestCase("snet/daqabstract/handler_singletons", V(HandlerSingletons)));
        tests.Add(new TestCase("snet/daqabstract/is_idaq", V(IsIdaq)));
    }

    private static void SyncWrappers(TestContext t)
    {
        _ = new FakeDev();
        var dev = FakeDev.Instance(new FakeCfg("1.1.1.1"));
        var addr = new Address { AddressArray = new List<AddressDetails> { new("D1", DataType.Int16) } };

        t.Ok(dev.On().Status, "On() 落到 OnAsync");
        t.Ok(dev.Off().Status, "Off() 落到 OffAsync");
        t.Ok(dev.Read(addr).Status, "Read(Address) 落到 ReadAsync");
        t.Ok(dev.GetStatus().Status, "GetStatus() 落到 GetStatusAsync");
        t.Ok(dev.GetBaseObject().Status, "GetBaseObject() 落到 GetBaseObjectAsync");
    }

    private static async Task WriteModelConversionFailure(TestContext t)
    {
        var dev = FakeDev.Instance(new FakeCfg("1.1.1.1"));
        var dict = new ConcurrentDictionary<string, WriteModel>();
        dict["k1"] = new WriteModel { Value = "abc", AddressDataType = DataType.Int32 };

        var r = await dev.WriteAsync(dict);

        t.Ok(!r.Status, "无效值 → 失败结果");
        t.Contains(r.Message ?? "", "k1", "消息含 key");
        t.Contains(r.Message ?? "", "地址数据类型转换异常", "消息含固定文案");
    }

    private static async Task WriteModelSuccess(TestContext t)
    {
        var dev = FakeDev.Instance(new FakeCfg("1.1.1.1"));
        var dict = new ConcurrentDictionary<string, WriteModel>();
        dict["k1"] = new WriteModel { Value = 42, AddressDataType = DataType.Int32 };

        var r = await dev.WriteAsync(dict);

        t.Ok(r.Status, "合法值 → 成功");
    }

    private static void EncodingGb2312(TestContext t)
    {
        _ = new FakeDev(); // 触发 DaqAbstract 静态构造 → Register CodePages
        var enc = EncodingHelper.GetEncoding(EncodingType.GB2312);
        var bytes = enc.GetBytes("测试");
        t.Ok(bytes.Length > 0, "有字节输出");
        t.Equal("测试", enc.GetString(bytes), "GB2312 往返一致");
    }

    private static void HandlerSingletons(TestContext t)
    {
        t.Ok(ReferenceEquals(PackerHandler.Instance("X"), PackerHandler.Instance("X")), "PackerHandler 同名单例");
        t.Ok(ReferenceEquals(BytesHandler.Instance("X"), BytesHandler.Instance("X")), "BytesHandler 同名单例");
        t.Ok(!ReferenceEquals(PackerHandler.Instance("X"), PackerHandler.Instance("Y")), "不同名不同实例");
    }

    private static void IsIdaq(TestContext t)
    {
        var dev = FakeDev.Instance(new FakeCfg("2.2.2.2"));
        t.Ok(dev is IDaq, "FakeDev 可赋给 IDaq");
        t.Ok(dev is IAsyncDisposable, "实现 IAsyncDisposable");
    }
}