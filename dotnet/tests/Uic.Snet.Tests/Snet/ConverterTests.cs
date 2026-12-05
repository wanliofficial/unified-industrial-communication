using Uic.Tests;
using Snet.Core.handler;
using Snet.Model.@enum;

namespace Snet;

/// <summary>
/// 字符串 ↔ 强类型转换契约。
///
/// 驱动在 WebApi/解析管道里拿到的都是字符串，必须能无歧义地落到地址声明的
/// 数据类型上。这里钉住三条：标量解析、数组走 JSON、未支持类型抛错（不静默返 null，
/// 否则「解析失败」会被当成「读到空值」混进正常数据）。
/// </summary>
internal static class ConverterTests
{
    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/converter/scalars", V(Scalars)));
        tests.Add(new TestCase("snet/converter/bool_variants", V(BoolVariants)));
        tests.Add(new TestCase("snet/converter/array_from_json", V(ArrayFromJson)));
        tests.Add(new TestCase("snet/converter/unsupported_throws", V(UnsupportedThrows)));
        tests.Add(new TestCase("snet/converter/convert_back", V(ConvertBack)));
    }

    private static void Scalars(TestContext t)
    {
        t.Equal(1.5f, ByteConverter.ConvertString("1.5", DataType.Float), "Float");
        t.Equal(1.5f, ByteConverter.ConvertString("1.5", DataType.Single), "Single 同行为");
        t.Equal((byte)65, ByteConverter.ConvertString("65", DataType.Byte), "Byte");
        t.Equal((short)-7, ByteConverter.ConvertString("-7", DataType.Int16), "Int16");
        t.Equal(-7, ByteConverter.ConvertString("-7", DataType.Int32), "Int32");
        t.Equal(-7L, ByteConverter.ConvertString("-7", DataType.Int64), "Int64");
        t.Equal(1.25d, ByteConverter.ConvertString("1.25", DataType.Double), "Double");
        t.Equal("hi", ByteConverter.ConvertString("hi", DataType.String), "String 原样");
    }

    private static void BoolVariants(TestContext t)
    {
        t.Equal(true, ByteConverter.ConvertString("true", DataType.Bool), "true");
        t.Equal(true, ByteConverter.ConvertString("1", DataType.Bool), "1 → true");
        t.Equal(false, ByteConverter.ConvertString("0", DataType.Bool), "0 → false");
    }

    private static void ArrayFromJson(TestContext t)
    {
        var arr = ByteConverter.ConvertString("[1,2,3]", DataType.IntArray);
        t.Ok(arr is int[] a && a.Length == 3, "IntArray 长度 3");
        t.Equal(3, ((int[])arr!)[2], "末元素=3");

        var bytes = ByteConverter.ConvertString("[0,255]", DataType.ByteArray);
        t.Ok(bytes is byte[] b && b.Length == 2 && b[1] == 255, "ByteArray");
    }

    private static void UnsupportedThrows(TestContext t)
    {
        var threw = false;
        try { ByteConverter.ConvertString("x", DataType.None); }
        catch (InvalidCastException) { threw = true; }
        t.Ok(threw, "None 未支持 → InvalidCastException");
    }

    private static void ConvertBack(TestContext t)
    {
        t.Equal("1.5", ByteConverter.ConvertBack(1.5f, DataType.Float), "Float → 字符串");
        t.Equal("65", ByteConverter.ConvertBack((byte)65, DataType.Byte), "Byte → 字符串");
        t.Equal("42", ByteConverter.ConvertBack(42, DataType.Int32), "Int32 → 字符串");
    }
}