using System.Collections.Concurrent;
using Uic.Tests;
using Snet.Core.handler;
using Snet.Model.data;
using Snet.Model.@enum;

namespace Snet;

/// <summary>
/// 组包/字节处理器骨架契约。
///
/// 子项目 0 只保证「可被 DaqAbstract 委托、语义可预期」：不支持协议时原样透传输入地址，
/// 解包空输入明确失败，字典解包按键为地址名重建（而不是把上游临时键漏给下游）。
/// 这些语义一旦漂移，真正的按协议拼包上线后会出现「地址对不上号」的静默错位。
/// </summary>
internal static class PackerTests
{
    private static AddressValue Av(string name, object? value = null)
        => new AddressValue(QualityType.Normal, value, null, null)
            .SET(new AddressDetails(name, DataType.Float));

    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/packer/passthrough_same_reference", V(PassthroughSameReference)));
        tests.Add(new TestCase("snet/packer/null_address_ok", V(NullAddressOk)));
        tests.Add(new TestCase("snet/packer/unpacker_null_point_fails", V(UnpackerNullPointFails)));
        tests.Add(new TestCase("snet/packer/unpacker_empty_dict_fails", V(UnpackerEmptyDictFails)));
        tests.Add(new TestCase("snet/packer/unpacker_rekeys_by_address_name", V(UnpackerRekeysByAddressName)));
        tests.Add(new TestCase("snet/packer/handler_singletons", V(HandlerSingletons)));
        tests.Add(new TestCase("snet/packer/byteshandler_transform_stub", V(BytesHandlerTransformStub)));
    }

    private static void PassthroughSameReference(TestContext t)
    {
        var addr = new Address { AddressArray = new List<AddressDetails> { new("D1", DataType.Int16) } };
        var r = PackerHandler.Instance("P").Packer(addr, "unsupported-protocol");
        t.Ok(r.Status, "透传成功");
        t.Ok(ReferenceEquals(addr, r.ResultData), "原样返回同一 Address 引用");
    }

    private static void NullAddressOk(TestContext t)
    {
        var r = PackerHandler.Instance("P").Packer(null, "unsupported-protocol");
        t.Ok(r.Status, "null 地址也成功透传");
        t.Ok(r.ResultData is null, "ResultData 为 null");
    }

    private static void UnpackerNullPointFails(TestContext t)
    {
        var r = PackerHandler.Instance("P").UnPacker((AddressValue)null!, false);
        t.Ok(!r.Status, "null 单点 → 失败");
    }

    private static void UnpackerEmptyDictFails(TestContext t)
    {
        var r = PackerHandler.Instance("P").UnPacker(new ConcurrentDictionary<string, AddressValue>(), false);
        t.Ok(!r.Status, "空点集 → 失败");
    }

    private static void UnpackerRekeysByAddressName(TestContext t)
    {
        var dict = new ConcurrentDictionary<string, AddressValue>();
        dict["k1"] = Av("a", 1f);
        dict["k2"] = Av("b", 2f);

        var r = PackerHandler.Instance("P").UnPacker(dict, false);
        t.Ok(r.Status, "解包成功");
        var result = r.ResultData as ConcurrentDictionary<string, AddressValue>;
        t.Ok(result is not null, "结果字典存在");
        t.Ok(result!.ContainsKey("a"), "键为 AddressName a（而非上游临时键 k1）");
        t.Ok(result.ContainsKey("b"), "键为 AddressName b");
        t.Equal("a", result["a"].AddressName, "AddressName 保留");
    }

    private static void HandlerSingletons(TestContext t)
    {
        t.Ok(ReferenceEquals(PackerHandler.Instance("X"), PackerHandler.Instance("X")), "PackerHandler 同名单例");
        t.Ok(ReferenceEquals(BytesHandler.Instance("X"), BytesHandler.Instance("X")), "BytesHandler 同名单例");
    }

    private static void BytesHandlerTransformStub(TestContext t)
    {
        var r = BytesHandler.Instance("B").Transform(Av("a", 1f));
        t.Ok(r.Status, "Transform 骨架成功");
        t.Ok(r.ResultData is AddressValue, "透传 AddressValue");
    }
}