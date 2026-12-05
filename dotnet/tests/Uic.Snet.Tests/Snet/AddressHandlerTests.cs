using Uic.Tests;
using Snet.Core.handler;
using Snet.Model.data;
using Snet.Model.@enum;

namespace Snet;

/// <summary>
/// 地址处理管道前两段契约（空值检查 + DataTypeConvert）。
///
/// 真实 Snet 的入口是 AddressDetails.ExecuteDispose(value, message)，返回单个
/// AddressValue（而非批量 OperateResult）。这里钉住三条：空值→Exception（不是普通坏值）、
/// 标量/数组按声明类型解析、类型不符→DataTypeError（不抛出）。这三条决定了下游
/// 「读到一个空/坏点」是被如实标记，还是被静默当成好数据。
/// </summary>
internal static class AddressHandlerTests
{
    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/addresshandler/null_is_exception", V(NullIsException)));
        tests.Add(new TestCase("snet/addresshandler/blank_is_exception", V(BlankIsException)));
        tests.Add(new TestCase("snet/addresshandler/converts_scalar", V(ConvertsScalar)));
        tests.Add(new TestCase("snet/addresshandler/converts_array_from_json", V(ConvertsArrayFromJson)));
        tests.Add(new TestCase("snet/addresshandler/type_mismatch_is_datatype_error", V(TypeMismatchIsDataTypeError)));
        tests.Add(new TestCase("snet/addresshandler/copies_details", V(CopiesDetails)));
        tests.Add(new TestCase("snet/addresshandler/shutdown_is_safe", V(ShutdownIsSafe)));
    }

    private static void NullIsException(TestContext t)
    {
        var r = new AddressDetails("D1", DataType.Int32).ExecuteDispose(null, "空值");
        t.Ok(r is not null, "返回 AddressValue");
        t.Equal(QualityType.Exception, r!.Quality, "null → Exception");
    }

    private static void BlankIsException(TestContext t)
    {
        var r = new AddressDetails("D1", DataType.Int32).ExecuteDispose("   ", "空白");
        t.Equal(QualityType.Exception, r!.Quality, "空白 → Exception");
    }

    private static void ConvertsScalar(TestContext t)
    {
        var r = new AddressDetails("D1", DataType.Int32).ExecuteDispose("42", "正常");
        t.Equal(QualityType.Normal, r!.Quality, "成功 → Normal");
        t.Equal(42, r.ResultValue, "字符串 42 → int 42");
        t.Equal("正常", r.Message, "消息透传");
        t.Equal("42", r.OriginalValue, "原始值保留");
    }

    private static void ConvertsArrayFromJson(TestContext t)
    {
        var r = new AddressDetails("D1", DataType.IntArray).ExecuteDispose("[1,2,3]", "数组");
        t.Ok(r!.ResultValue is int[] a && a.Length == 3 && a[2] == 3, "JSON 数组 → int[]");
        t.Equal(QualityType.Normal, r.Quality, "数组成功 → Normal");
    }

    private static void TypeMismatchIsDataTypeError(TestContext t)
    {
        var r = new AddressDetails("D1", DataType.Int32).ExecuteDispose("abc", "坏值");
        t.Equal(QualityType.DataTypeError, r!.Quality, "类型不符 → DataTypeError");
        t.Ok(r.ResultValue is null, "失败时不产出结果值");
    }

    private static void CopiesDetails(TestContext t)
    {
        var details = new AddressDetails("D100", DataType.Float, length: 2, encodingType: EncodingType.ANSI)
        {
            AddressAnotherName = "温度",
        };
        var r = details.ExecuteDispose("1.5", "ok");
        t.Equal("D100", r!.AddressName, "AddressName 复制");
        t.Equal(DataType.Float, r.AddressDataType, "DataType 复制");
        t.Equal((ushort)2, r.Length, "Length 复制");
        t.Equal("温度", r.AddressAnotherName, "别名复制");
    }

    private static void ShutdownIsSafe(TestContext t)
    {
        AddressHandler.Shutdown();
        t.Ok(true, "Shutdown 不抛");
    }
}