using System.Collections.Concurrent;
using Uic.Tests;
using Snet.Core.data;
using Snet.Model.data;
using Snet.Model.@enum;

namespace Snet;

/// <summary>
/// ResultData 契约。
///
/// ReadAsync 的 ResultData 是 ConcurrentDictionary&lt;string, AddressValue&gt;。
/// 这里钉住「单值取标量、多值取字典」「全 Normal/None 才算成功」以及
/// ModelToAddress 的转回语义——它们是子项目 1 引擎判健康状态的依据。
/// </summary>
internal static class ResultDataTests
{
    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/resultdata/single_value", V(SingleValue)));
        tests.Add(new TestCase("snet/resultdata/multi_value", V(MultiValue)));
        tests.Add(new TestCase("snet/resultdata/issuccess_buckets", V(IsSuccessBuckets)));
        tests.Add(new TestCase("snet/resultdata/empty_safe", V(EmptySafe)));
        tests.Add(new TestCase("snet/resultdata/array_variant", V(ArrayVariant)));
        tests.Add(new TestCase("snet/resultdata/model_to_address", V(ModelToAddressCase)));
    }

    private static AddressValue Av(string name, QualityType q, object? v) =>
        new AddressValue(q, v, null, null).SET(new AddressDetails(name, DataType.Float));

    private static void SingleValue(TestContext t)
    {
        var d = new ResultData { ["a"] = Av("a", QualityType.Normal, 5f) };
        t.Ok(d.IsSuccess, "单点 Normal → 成功");
        t.Equal(5f, d.ResultValue, "单值取标量");
        t.Ok(ReferenceEquals(d.Values.First(), d.ToAddressValue()), "单值 ToAddressValue 返回该点");
    }

    private static void MultiValue(TestContext t)
    {
        var d = new ResultData
        {
            ["a"] = Av("a", QualityType.Normal, 1f),
            ["b"] = Av("b", QualityType.Normal, 2f),
        };
        t.Ok(d.IsSuccess, "多点全正常 → 成功");
        t.Ok(d.ResultValue is IDictionary<string, object?> map && map.Count == 2, "多值取字典");
        t.Ok(!ReferenceEquals(d.ToAddressValue(), d.Values.First()), "多值 ToAddressValue 新建点");
    }

    private static void IsSuccessBuckets(TestContext t)
    {
        t.Ok(new ResultData { ["e"] = Av("e", QualityType.Exception, null) }.IsSuccess == false, "含 Exception → 失败");
        t.Ok(new ResultData { ["n"] = Av("n", QualityType.None, null) }.IsSuccess, "None 视为成功（尚未处理≠坏）");
        t.Ok(new ResultData { ["p"] = Av("p", QualityType.ParseError, null) }.IsSuccess == false, "ParseError → 失败");
    }

    private static void EmptySafe(TestContext t)
    {
        var d = new ResultData();
        t.Ok(d.ToAddressValue() is not null, "空字典 ToAddressValue 不抛");
    }

    private static void ArrayVariant(TestContext t)
    {
        var arr = new ResultDataArray
        {
            Av("a", QualityType.Normal, 1f),
            Av("b", QualityType.Normal, 2f),
        };
        t.Ok(arr.IsSuccess, "数组变体全正常");
        t.Ok(arr.ResultValue is object?[] values && values.Length == 2, "数组变体取值数组");
    }

    private static void ModelToAddressCase(TestContext t)
    {
        var d = new ResultData
        {
            ["a"] = Av("a", QualityType.Normal, 1f),
            ["b"] = Av("b", QualityType.Normal, 2f),
        };
        var addr = ModelToAddress.ToAddress(d);
        t.Equal(2, addr.AddressArray.Count, "转回 Address 含同点数");
        t.Ok(addr.AddressArray.All(x => x.AddressName is "a" or "b"), "地址名保留");
    }
}