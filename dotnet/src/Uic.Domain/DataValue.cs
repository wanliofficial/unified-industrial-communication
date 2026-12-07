using System.Text.Json;
using System.Text.Json.Serialization;

namespace Uic.Domain;

/// <summary>
/// 一次读写的值。数值统一放 <see cref="Num"/>（超过 2^53 的整数用 <see cref="Text"/>），
/// 布尔与字符串各占一个字段，不做隐式混用。
///
/// 数组点位的值放在 <see cref="Array"/> 里，<see cref="Type"/> 仍然是**元素类型**：
/// 这样「元素是什么类型」与「有几个元素」是两个正交维度，不需要为一个浮点数组
/// 新造一个 <c>float32array</c> 类型名，读取方也不必维护「类型名 × 维度」的组合表。
/// </summary>
[JsonConverter(typeof(DataValueConverter))]
public sealed record DataValue
{
    public DataType Type { get; init; }
    public double? Num { get; init; }
    public bool? Bool { get; init; }
    public string? Text { get; init; }

    /// <summary>数组元素；为 null 表示标量。只有固定宽度的数值元素支持数组。</summary>
    public IReadOnlyList<double>? Array { get; init; }

    public static DataValue Number(DataType type, double value) => new() { Type = type, Num = value };
    public static DataValue Boolean(bool value) => new() { Type = DataType.Bool, Bool = value };
    public static DataValue String(string value) => new() { Type = DataType.String, Text = value };
    public static DataValue Bytes(ReadOnlySpan<byte> value) =>
        new() { Type = DataType.ByteArray, Text = Convert.ToBase64String(value) };

    /// <summary>数组值。元素类型与点位声明的 <c>dataType</c> 一致。</summary>
    public static DataValue Numbers(DataType elementType, IReadOnlyList<double> values) =>
        new() { Type = elementType, Array = values };

    public bool IsArray => Array is not null;

    /// <summary>元素个数：标量为 1，数组为元素数。</summary>
    public int Count => Array?.Count ?? 1;

    /// <summary>
    /// 时间值统一存成 ISO-8601 UTC 文本（毫秒精度）。用文本而不是 double：
    /// 1970 年至今的毫秒数约 1.8e12，仍在 2^53 以内，但把「UTC 时间」表达成数字
    /// 会让北向消费者必须自己猜时区与单位；文本形态在 REST/MQTT/日志里都能直接读。
    /// </summary>
    public static DataValue DateTime(DateTimeOffset value) => new()
    {
        Type = DataType.DateTime,
        Text = value.ToUniversalTime().ToString(
            "yyyy-MM-ddTHH:mm:ss.fffZ", System.Globalization.CultureInfo.InvariantCulture),
    };

    /// <summary>解析时间值。非法文本返回 false，由调用方决定是报错还是跳过。</summary>
    public bool TryGetDateTime(out DateTimeOffset value)
    {
        value = default;
        if (Type != DataType.DateTime || Text is null) return false;

        return System.DateTimeOffset.TryParse(
            Text,
            System.Globalization.CultureInfo.InvariantCulture,
            System.Globalization.DateTimeStyles.AssumeUniversal |
            System.Globalization.DateTimeStyles.AdjustToUniversal,
            out value);
    }

    /// <summary>
    /// 是否可参与数值运算（缩放、死区）。数组也算：它的元素是数值，
    /// 只是「有几个」不同——若这里判 false，数组会被当成非数值走整体相等比较，
    /// 死区就彻底失效了。
    /// </summary>
    public bool IsNumeric => Array is not null || Num.HasValue;
    public double AsNumber() => Num ?? (Bool == true ? 1d : 0d);
    public bool AsBool() => Bool ?? (Num.HasValue && Math.Abs(Num.Value) > double.Epsilon);

    /// <summary>
    /// 第 <paramref name="index"/> 个元素。标量只有下标 0。
    ///
    /// 刻意不提供 <c>AsNumbers()</c> 返回集合：采集热路径上每个样本都做一次
    /// 「标量 → 单元素列表」的分配毫无意义，调用方按「Count + NumberAt」遍历即可。
    /// </summary>
    public double NumberAt(int index) => Array is null ? AsNumber() : Array[index];

    /// <summary>
    /// 写后回读的比较口径。浮点按相对误差而不是精确相等：写 1500.0 读回 1499.9999
    /// 不应判为失败；类型不同则一律不等，避免把 uint16 的 1 当成 bool true。
    /// 数组逐元素比较，元素个数不同直接不等——少写一个寄存器不该算「写成功」。
    /// </summary>
    public bool Matches(DataValue other, double tolerance = 1e-6)
    {
        if (Type != other.Type) return false;

        if (Array is not null || other.Array is not null)
        {
            if (Array is null || other.Array is null) return false;
            if (Array.Count != other.Array.Count) return false;

            for (var i = 0; i < Array.Count; i++)
            {
                if (!SameNumber(Array[i], other.Array[i], tolerance)) return false;
            }

            return true;
        }

        if (Bool.HasValue || other.Bool.HasValue) return Bool == other.Bool;

        if (Num.HasValue && other.Num.HasValue)
            return SameNumber(Num.Value, other.Num.Value, tolerance);

        return string.Equals(Text, other.Text, StringComparison.Ordinal);
    }

    private static bool SameNumber(double a, double b, double tolerance)
    {
        // NaN 只能等于自身，否则「坏值」会被死区当成「没变化」永远不上报。
        if (double.IsNaN(a) || double.IsNaN(b)) return double.IsNaN(a) && double.IsNaN(b);

        var scale = Math.Max(1, Math.Max(Math.Abs(a), Math.Abs(b)));
        return Math.Abs(a - b) <= tolerance * scale;
    }

    public override string ToString() => Array is null
        ? Type switch
        {
            DataType.Bool => Bool?.ToString() ?? "null",
            DataType.String or DataType.ByteArray or DataType.DateTime => Text ?? "null",
            _ => Num?.ToString("R", System.Globalization.CultureInfo.InvariantCulture) ?? "null",
        }
        : "[" + string.Join(",", Array.Select(v =>
            v.ToString("R", System.Globalization.CultureInfo.InvariantCulture))) + "]";
}

/// <summary>
/// 把值序列化成 <c>{"type":"float32","num":42.5}</c> 的稳定形态。
/// 契约稳定性优先：字段名与类型名不随版本变化。
/// </summary>
public sealed class DataValueConverter : JsonConverter<DataValue>
{
    public override DataValue Read(ref Utf8JsonReader reader, Type typeToConvert, JsonSerializerOptions options)
    {
        using var doc = JsonDocument.ParseValue(ref reader);
        var root = doc.RootElement;

        var type = DataType.UInt16;
        if (root.TryGetProperty("type", out var t) && t.ValueKind == JsonValueKind.String)
        {
            type = JsonEnum.ParseDataType(t.GetString()!);
        }

        if (root.TryGetProperty("array", out var arr) && arr.ValueKind == JsonValueKind.Array)
        {
            var values = new List<double>(arr.GetArrayLength());
            foreach (var item in arr.EnumerateArray())
            {
                if (item.ValueKind != JsonValueKind.Number)
                {
                    // 数组里混进 null 或字符串说明生产方有 bug；宁可整体不解析，
                    // 也不要悄悄少一个元素——元素个数是数组语义的一部分。
                    throw new JsonException("array element must be a number");
                }

                values.Add(item.GetDouble());
            }

            return DataValue.Numbers(type, values);
        }

        if (root.TryGetProperty("bool", out var b) && b.ValueKind is JsonValueKind.True or JsonValueKind.False)
        {
            return DataValue.Boolean(b.GetBoolean());
        }

        if (root.TryGetProperty("text", out var s) && s.ValueKind == JsonValueKind.String)
        {
            return new DataValue { Type = type, Text = s.GetString() };
        }

        if (root.TryGetProperty("num", out var n))
        {
            return n.ValueKind switch
            {
                JsonValueKind.Number => DataValue.Number(type, n.GetDouble()),
                JsonValueKind.String when double.TryParse(
                    n.GetString(),
                    System.Globalization.NumberStyles.Float,
                    System.Globalization.CultureInfo.InvariantCulture,
                    out var d) => DataValue.Number(type, d),
                _ => new DataValue { Type = type },
            };
        }

        return new DataValue { Type = type };
    }

    public override void Write(Utf8JsonWriter writer, DataValue value, JsonSerializerOptions options)
    {
        writer.WriteStartObject();
        writer.WriteString("type", JsonEnum.ToWire(value.Type));

        // 数组只写 array，不写 num：两个字段同时出现会让消费方要决定「以谁为准」。
        if (value.Array is { } array)
        {
            writer.WriteStartArray("array");
            foreach (var item in array) writer.WriteNumberValue(item);
            writer.WriteEndArray();
        }
        else
        {
            if (value.Num.HasValue) writer.WriteNumber("num", value.Num.Value);
            if (value.Bool.HasValue) writer.WriteBoolean("bool", value.Bool.Value);
            if (value.Text is not null) writer.WriteString("text", value.Text);
        }

        writer.WriteEndObject();
    }
}

/// <summary>
/// 配置里的 <c>dataType</c> 与北向值里的 <c>type</c> 都必须走 <see cref="JsonEnum"/> 的同一套
/// 线名白名单，不能落到默认枚举转换器：默认 camelCase 会产出 <c>"uInt16"</c>（与文档/历史的
/// <c>"uint16"</c> 不一致），也不认识旧线名 <c>float32</c>/<c>float64</c>/<c>bytes</c>。
///
/// 读侧用 <see cref="JsonEnum.TryParseDataType"/> 而非 <see cref="JsonEnum.ParseDataType"/>：
/// 配置是用户输入，拼错的类型必须报错，不能被静默降级成 uint16。
/// </summary>
public sealed class DataTypeConverter : JsonConverter<DataType>
{
    public override DataType Read(ref Utf8JsonReader reader, Type typeToConvert, JsonSerializerOptions options)
    {
        if (reader.TokenType == JsonTokenType.Number) return (DataType)reader.GetInt32();

        var text = reader.GetString() ?? string.Empty;
        if (!JsonEnum.TryParseDataType(text, out var type))
            throw new JsonException($"unknown data type '{text}'");

        return type;
    }

    public override void Write(Utf8JsonWriter writer, DataType value, JsonSerializerOptions options)
        => writer.WriteStringValue(JsonEnum.ToWire(value));
}

public static class JsonEnum
{
    /// <summary>
    /// 40 个 Snet 数据类型 ↔ 稳定小写线名。
    ///
    /// 兼容旧线名：<c>float32</c>→Float、<c>float64</c>→Double、<c>bytes</c>→ByteArray
    /// 保持原样，历史 Parquet 与旧配置不用迁移。别名（Float/Single、Int16/Short…）
    /// 在 Snet 里是不相等的枚举值，因此各自有独立线名，绝不合并。
    /// </summary>
    public static string ToWire(DataType t) => t switch
    {
        DataType.None => "none",
        DataType.Byte => "byte",
        DataType.Bool => "bool",
        DataType.Double => "float64",
        DataType.Float => "float32",
        DataType.Single => "single",
        DataType.Short => "short",
        DataType.Int16 => "int16",
        DataType.Ushort => "ushort",
        DataType.UInt16 => "uint16",
        DataType.Int => "int",
        DataType.Int32 => "int32",
        DataType.Uint => "uint",
        DataType.UInt32 => "uint32",
        DataType.Long => "long",
        DataType.Int64 => "int64",
        DataType.Ulong => "ulong",
        DataType.UInt64 => "uint64",
        DataType.DateTime => "datetime",
        DataType.Date => "date",
        DataType.Time => "time",
        DataType.String => "string",
        DataType.Char => "char",
        DataType.ByteArray => "bytes",
        DataType.BoolArray => "boolarray",
        DataType.DoubleArray => "doublearray",
        DataType.FloatArray => "floatarray",
        DataType.SingleArray => "singlearray",
        DataType.ShortArray => "shortarray",
        DataType.Int16Array => "int16array",
        DataType.UshortArray => "ushortarray",
        DataType.UInt16Array => "uint16array",
        DataType.IntArray => "intarray",
        DataType.Int32Array => "int32array",
        DataType.UintArray => "uintarray",
        DataType.UInt32Array => "uint32array",
        DataType.LongArray => "longarray",
        DataType.Int64Array => "int64array",
        DataType.UlongArray => "ulongarray",
        DataType.UInt64Array => "uint64array",
        _ => "uint16",
    };

    // 大小写不敏感：旧版本配置写的是 "uInt16"，不能因为一次改名就拒绝启动。
    // 旧线名 bcd16/bcd32 已退出（Snet 无 BCD 类型）：读历史时按已解码的整数
    // 还原成 uint16/uint32，避免一条旧样本让整段查询失败。
    public static bool TryParseDataType(string s, out DataType type)
    {
        switch (s.Trim().ToLowerInvariant())
        {
            case "none": type = DataType.None; return true;
            case "byte": type = DataType.Byte; return true;
            case "bool": type = DataType.Bool; return true;
            case "float64" or "double": type = DataType.Double; return true;
            case "float32" or "float": type = DataType.Float; return true;
            case "single": type = DataType.Single; return true;
            case "short": type = DataType.Short; return true;
            case "int16": type = DataType.Int16; return true;
            case "ushort": type = DataType.Ushort; return true;
            case "uint16": type = DataType.UInt16; return true;
            case "int": type = DataType.Int; return true;
            case "int32": type = DataType.Int32; return true;
            case "uint": type = DataType.Uint; return true;
            case "uint32": type = DataType.UInt32; return true;
            case "long": type = DataType.Long; return true;
            case "int64": type = DataType.Int64; return true;
            case "ulong": type = DataType.Ulong; return true;
            case "uint64": type = DataType.UInt64; return true;
            case "datetime": type = DataType.DateTime; return true;
            case "date": type = DataType.Date; return true;
            case "time": type = DataType.Time; return true;
            case "string": type = DataType.String; return true;
            case "char": type = DataType.Char; return true;
            case "bytes" or "bytearray": type = DataType.ByteArray; return true;
            case "boolarray": type = DataType.BoolArray; return true;
            case "doublearray": type = DataType.DoubleArray; return true;
            case "floatarray": type = DataType.FloatArray; return true;
            case "singlearray": type = DataType.SingleArray; return true;
            case "shortarray": type = DataType.ShortArray; return true;
            case "int16array": type = DataType.Int16Array; return true;
            case "ushortarray": type = DataType.UshortArray; return true;
            case "uint16array": type = DataType.UInt16Array; return true;
            case "intarray": type = DataType.IntArray; return true;
            case "int32array": type = DataType.Int32Array; return true;
            case "uintarray": type = DataType.UintArray; return true;
            case "uint32array": type = DataType.UInt32Array; return true;
            case "longarray": type = DataType.LongArray; return true;
            case "int64array": type = DataType.Int64Array; return true;
            case "ulongarray": type = DataType.UlongArray; return true;
            case "uint64array": type = DataType.UInt64Array; return true;
            case "bcd16": type = DataType.UInt16; return true;
            case "bcd32": type = DataType.UInt32; return true;
            default: type = DataType.UInt16; return false;
        }
    }

    /// <summary>读历史/北向输入用：未知名字降级为 uint16（前向兼容），不抛。</summary>
    public static DataType ParseDataType(string s)
        => TryParseDataType(s, out var type) ? type : DataType.UInt16;

    public static string ToWire(QualityType q) => q switch
    {
        QualityType.Normal => "good",
        QualityType.None => "uncertain",
        QualityType.Exception => "bad",
        QualityType.DataTypeError => "address_error",
        QualityType.ParseUnknown => "parse_unknown",
        QualityType.ParseError => "parse_error",
        _ => "bad",
    };

    // 6 态双向映射。未知/历史字符串（旧模型的 stale/timeout/comm_error/not_connected/
    // disabled）一律折到 Exception：9 态收口成 6 态后它们没有独立语义，读历史时按「坏」处理
    // 比拒绝解析更稳（拒绝会让一条旧样本整段查询失败）。
    public static QualityType ParseQuality(string s) => s.Trim().ToLowerInvariant() switch
    {
        "good" => QualityType.Normal,
        "uncertain" => QualityType.None,
        "address_error" => QualityType.DataTypeError,
        "parse_unknown" => QualityType.ParseUnknown,
        "parse_error" => QualityType.ParseError,
        _ => QualityType.Exception,
    };

    public static string ToWire(RuntimeState s) => s.ToString().ToLowerInvariant();

    public static string ToWire(ConfiguredState s) => s.ToString().ToLowerInvariant();

    public static string ToWire(DeadbandMode mode) => mode switch
    {
        DeadbandMode.Percent => "percent",
        DeadbandMode.Rate => "rate",
        _ => "absolute",
    };

    // 与 DataType 一样大小写不敏感：CSV 导入与手写配置都不该被大小写卡住。
    public static DeadbandMode ParseDeadbandMode(string s)
        => TryParseDeadbandMode(s, out var mode) ? mode : DeadbandMode.Absolute;

    /// <summary>严格解析：CSV 导入要靠返回值拒绝拼错的模式，而不是静默退回绝对值。</summary>
    public static bool TryParseDeadbandMode(string s, out DeadbandMode mode)
    {
        switch (s.Trim().ToLowerInvariant())
        {
            case "":
            case "absolute":
                mode = DeadbandMode.Absolute;
                return true;
            case "percent":
                mode = DeadbandMode.Percent;
                return true;
            case "rate":
                mode = DeadbandMode.Rate;
                return true;
            default:
                mode = DeadbandMode.Absolute;
                return false;
        }
    }
}
