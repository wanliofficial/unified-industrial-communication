using Uic.Tests;
using Snet.Model.@enum;

namespace Snet;

/// <summary>
/// 枚举契约。
///
/// 这些数值是 Snet 线与协议组包的唯一共同语言：数值一旦漂移，
/// 网关与驱动「各自自测通过」却互相读不懂。所以逐个钉死数值，
/// 尤其是 6 组「别名不等」——它们是不同枚举值，不是随手写的别名。
/// </summary>
internal static class EnumsTests
{
    public static void Register(List<TestCase> tests)
    {
        // 断言方法是 void 体；TestCase 要的是 Func<TestContext,Task>，包一层即可，
        // 避免每个用例都写 task 状态机。运行器同步 await 完成。
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };

        tests.Add(new TestCase("snet/enums/datatype_scalar_values", V(DataTypeScalarValues)));
        tests.Add(new TestCase("snet/enums/datatype_array_values", V(DataTypeArrayValues)));
        tests.Add(new TestCase("snet/enums/datatype_aliases_are_distinct", V(DataTypeAliasesAreDistinct)));
        tests.Add(new TestCase("snet/enums/qualitytype_values", V(QualityTypeValues)));
        tests.Add(new TestCase("snet/enums/encodingtype_codepages", V(EncodingTypeCodePages)));
        tests.Add(new TestCase("snet/enums/addresstype_values", V(AddressTypeValues)));
        tests.Add(new TestCase("snet/enums/dataformat_values", V(DataFormatValues)));
        tests.Add(new TestCase("snet/enums/language_and_response_plugin", V(LanguageResponsePlugin)));
        tests.Add(new TestCase("snet/enums/json_is_name_string", V(JsonIsNameString)));
    }

    private static void DataTypeScalarValues(TestContext t)
    {
        t.Equal(0, (int)DataType.None, "None");
        t.Equal(1, (int)DataType.Byte, "Byte");
        t.Equal(2, (int)DataType.Bool, "Bool");
        t.Equal(3, (int)DataType.Double, "Double");
        t.Equal(4, (int)DataType.Float, "Float");
        t.Equal(5, (int)DataType.Single, "Single");
        t.Equal(6, (int)DataType.Short, "Short");
        t.Equal(7, (int)DataType.Int16, "Int16");
        t.Equal(8, (int)DataType.Ushort, "Ushort");
        t.Equal(9, (int)DataType.UInt16, "UInt16");
        t.Equal(10, (int)DataType.Int, "Int");
        t.Equal(11, (int)DataType.Int32, "Int32");
        t.Equal(12, (int)DataType.Uint, "Uint");
        t.Equal(13, (int)DataType.UInt32, "UInt32");
        t.Equal(14, (int)DataType.Long, "Long");
        t.Equal(15, (int)DataType.Int64, "Int64");
        t.Equal(16, (int)DataType.Ulong, "Ulong");
        t.Equal(17, (int)DataType.UInt64, "UInt64");
        t.Equal(18, (int)DataType.DateTime, "DateTime");
        t.Equal(19, (int)DataType.Date, "Date");
        t.Equal(20, (int)DataType.Time, "Time");
        t.Equal(21, (int)DataType.String, "String");
        t.Equal(22, (int)DataType.Char, "Char");
    }

    private static void DataTypeArrayValues(TestContext t)
    {
        t.Equal(23, (int)DataType.ByteArray, "ByteArray");
        t.Equal(24, (int)DataType.BoolArray, "BoolArray");
        t.Equal(25, (int)DataType.DoubleArray, "DoubleArray");
        t.Equal(26, (int)DataType.FloatArray, "FloatArray");
        t.Equal(27, (int)DataType.SingleArray, "SingleArray");
        t.Equal(28, (int)DataType.ShortArray, "ShortArray");
        t.Equal(29, (int)DataType.Int16Array, "Int16Array");
        t.Equal(30, (int)DataType.UshortArray, "UshortArray");
        t.Equal(31, (int)DataType.UInt16Array, "UInt16Array");
        t.Equal(32, (int)DataType.IntArray, "IntArray");
        t.Equal(33, (int)DataType.Int32Array, "Int32Array");
        t.Equal(34, (int)DataType.UintArray, "UintArray");
        t.Equal(35, (int)DataType.UInt32Array, "UInt32Array");
        t.Equal(36, (int)DataType.LongArray, "LongArray");
        t.Equal(37, (int)DataType.Int64Array, "Int64Array");
        t.Equal(38, (int)DataType.UlongArray, "UlongArray");
        t.Equal(39, (int)DataType.UInt64Array, "UInt64Array");

        // 40 个值：标量 0-22 + 数组 23-39，不能多也不能少。
        t.Equal(40, Enum.GetValues<DataType>().Length, "DataType 总数应为 40");
    }

    private static void DataTypeAliasesAreDistinct(TestContext t)
    {
        // 6 组「前向兼容别名」在 Snet 里是不同枚举值，不相等。
        // 这不是笔误：读写行为相同，但数值参与序列化与线格式，必须钉死。
        t.Ok(DataType.Single != DataType.Float, "Single(5) != Float(4)");
        t.Ok(DataType.Int16 != DataType.Short, "Int16(7) != Short(6)");
        t.Ok(DataType.Int32 != DataType.Int, "Int32(11) != Int(10)");
        t.Ok(DataType.UInt32 != DataType.Uint, "UInt32(13) != Uint(12)");
        t.Ok(DataType.Int64 != DataType.Long, "Int64(15) != Long(14)");
        t.Ok(DataType.UInt64 != DataType.Ulong, "UInt64(17) != Ulong(16)");
        t.Ok(DataType.SingleArray != DataType.FloatArray, "SingleArray(27) != FloatArray(26)");
    }

    private static void QualityTypeValues(TestContext t)
    {
        t.Equal(-1, (int)QualityType.None, "None");
        t.Equal(0, (int)QualityType.Exception, "Exception");
        t.Equal(1, (int)QualityType.Normal, "Normal");
        t.Equal(2, (int)QualityType.DataTypeError, "DataTypeError");
        t.Equal(3, (int)QualityType.ParseUnknown, "ParseUnknown");
        t.Equal(4, (int)QualityType.ParseError, "ParseError");
        t.Equal(6, Enum.GetValues<QualityType>().Length, "QualityType 总数应为 6");
    }

    private static void EncodingTypeCodePages(TestContext t)
    {
        t.Equal(0, (int)EncodingType.ANSI, "ANSI");
        t.Equal(936, (int)EncodingType.GB2312, "GB2312");
        t.Equal(1200, (int)EncodingType.Unicode, "Unicode");
        t.Equal(1201, (int)EncodingType.BigEndianUnicode, "BigEndianUnicode");
        t.Equal(20127, (int)EncodingType.ASCII, "ASCII");
        t.Equal(12000, (int)EncodingType.UTF32, "UTF32");
        t.Equal(12001, (int)EncodingType.BigEndianUTF32, "BigEndianUTF32");
        t.Equal(65001, (int)EncodingType.UTF8, "UTF8");
        t.Equal(8, Enum.GetValues<EncodingType>().Length, "EncodingType 总数应为 8");
    }

    private static void AddressTypeValues(TestContext t)
    {
        t.Equal(0, (int)AddressType.Reality, "Reality");
        t.Equal(1, (int)AddressType.VirtualStatic, "VirtualStatic");
        t.Equal(2, (int)AddressType.VirtualDynamic_Random, "VirtualDynamic_Random");
        t.Equal(3, (int)AddressType.VirtualDynamic_RandomScope, "VirtualDynamic_RandomScope");
        t.Equal(4, (int)AddressType.VirtualDynamic_Order, "VirtualDynamic_Order");
        t.Equal(5, (int)AddressType.VirtualDynamic_OrderScope, "VirtualDynamic_OrderScope");
        t.Equal(6, Enum.GetValues<AddressType>().Length, "AddressType 总数应为 6");
    }

    private static void DataFormatValues(TestContext t)
    {
        t.Equal(0, (int)DataFormat.ABCD, "ABCD");
        t.Equal(1, (int)DataFormat.BADC, "BADC");
        t.Equal(2, (int)DataFormat.CDAB, "CDAB");
        t.Equal(3, (int)DataFormat.DCBA, "DCBA");
        t.Equal(4, Enum.GetValues<DataFormat>().Length, "DataFormat 总数应为 4");
    }

    private static void LanguageResponsePlugin(TestContext t)
    {
        t.Equal(0, (int)LanguageType.zh, "LanguageType.zh");
        t.Equal(1, (int)LanguageType.en, "LanguageType.en");
        t.Equal(0, (int)ResponseType.Bytes, "ResponseType.Bytes");
        t.Equal(1, (int)ResponseType.Content, "ResponseType.Content");
        t.Equal(2, (int)ResponseType.ContentWithTopic, "ResponseType.ContentWithTopic");
        t.Equal(0, (int)PluginType.Daq, "PluginType.Daq");
        t.Equal(1, (int)PluginType.Mq, "PluginType.Mq");
    }

    private static void JsonIsNameString(TestContext t)
    {
        // 线上格式用名称字符串，故 Float 不能悄悄变成 "4"。
        var json = System.Text.Json.JsonSerializer.Serialize(DataType.Float);
        t.Equal("\"Float\"", json, "DataType 走名称字符串");
        var q = System.Text.Json.JsonSerializer.Serialize(QualityType.Normal);
        t.Equal("\"Normal\"", q, "QualityType 走名称字符串");
    }
}