using System.Globalization;
using System.Text.Json;
using Snet.Model.@enum;

namespace Snet.Core.handler;

/// <summary>
/// 字符串 ↔ 强类型转换。
///
/// 为什么未支持类型要抛 InvalidCastException 而不是返回 null：
/// 上游拿 null 会把「配置了不支持的类型」误判成「这个点没数据」，
/// 从而静默产出坏点。抛错让问题在解析阶段就暴露。
/// </summary>
public static class ByteConverter
{
    private static readonly CultureInfo Inv = CultureInfo.InvariantCulture;

    /// <summary>把字符串按目标 DataType 解析为强类型值。数组类型按 JSON 反序列化。</summary>
    public static object? ConvertString(string? value, DataType type)
    {
        if (value is null) return null;
        var s = value.Trim();

        switch (type)
        {
            case DataType.Byte: return byte.Parse(s, Inv);
            case DataType.Bool: return ParseBool(s);
            case DataType.Double: return double.Parse(s, Inv);
            case DataType.Float:
            case DataType.Single: return float.Parse(s, Inv);
            case DataType.Short:
            case DataType.Int16: return short.Parse(s, Inv);
            case DataType.Ushort:
            case DataType.UInt16: return ushort.Parse(s, Inv);
            case DataType.Int:
            case DataType.Int32: return int.Parse(s, Inv);
            case DataType.Uint:
            case DataType.UInt32: return uint.Parse(s, Inv);
            case DataType.Long:
            case DataType.Int64: return long.Parse(s, Inv);
            case DataType.Ulong:
            case DataType.UInt64: return ulong.Parse(s, Inv);
            case DataType.String: return value;
            case DataType.Char: return s.Length == 0 ? '\0' : s[0];
            case DataType.DateTime: return DateTime.Parse(s, Inv);
            case DataType.Date: return DateTime.Parse(s, Inv).Date;
            case DataType.Time: return DateTime.Parse(s, Inv).TimeOfDay;

            case DataType.ByteArray: return ByteArrayFromJson(s);
            case DataType.BoolArray: return FromJson<bool>(s);
            case DataType.DoubleArray: return FromJson<double>(s);
            case DataType.FloatArray:
            case DataType.SingleArray: return FromJson<float>(s);
            case DataType.ShortArray:
            case DataType.Int16Array: return FromJson<short>(s);
            case DataType.UshortArray:
            case DataType.UInt16Array: return FromJson<ushort>(s);
            case DataType.IntArray:
            case DataType.Int32Array: return FromJson<int>(s);
            case DataType.UintArray:
            case DataType.UInt32Array: return FromJson<uint>(s);
            case DataType.LongArray:
            case DataType.Int64Array: return FromJson<long>(s);
            case DataType.UlongArray:
            case DataType.UInt64Array: return FromJson<ulong>(s);

            default:
                throw new InvalidCastException($"不支持的数据类型: {type}");
        }
    }

    /// <summary>把强类型值按目标 DataType 转回字符串。类型不符时抛 InvalidCastException。</summary>
    public static string ConvertBack(object? value, DataType type)
    {
        if (value is null) return string.Empty;

        switch (type)
        {
            case DataType.Byte: return Convert.ToByte(value, Inv).ToString(Inv);
            case DataType.Bool: return Convert.ToBoolean(value, Inv) ? "true" : "false";
            case DataType.Double: return Convert.ToDouble(value, Inv).ToString(Inv);
            case DataType.Float:
            case DataType.Single: return Convert.ToSingle(value, Inv).ToString(Inv);
            case DataType.Short:
            case DataType.Int16: return Convert.ToInt16(value, Inv).ToString(Inv);
            case DataType.Ushort:
            case DataType.UInt16: return Convert.ToUInt16(value, Inv).ToString(Inv);
            case DataType.Int:
            case DataType.Int32: return Convert.ToInt32(value, Inv).ToString(Inv);
            case DataType.Uint:
            case DataType.UInt32: return Convert.ToUInt32(value, Inv).ToString(Inv);
            case DataType.Long:
            case DataType.Int64: return Convert.ToInt64(value, Inv).ToString(Inv);
            case DataType.Ulong:
            case DataType.UInt64: return Convert.ToUInt64(value, Inv).ToString(Inv);
            case DataType.String: return value as string ?? throw new InvalidCastException($"期望 string，实际 {value.GetType()}");
            case DataType.Char: return Convert.ToChar(value, Inv).ToString();
            case DataType.DateTime: return Convert.ToDateTime(value, Inv).ToString("o", Inv);
            case DataType.Date: return Convert.ToDateTime(value, Inv).ToString("yyyy-MM-dd", Inv);
            case DataType.Time: return Convert.ToDateTime(value, Inv).ToString("HH:mm:ss", Inv);
            case DataType.ByteArray: return JsonSerializer.Serialize((byte[])value);
            case DataType.BoolArray: return JsonSerializer.Serialize((bool[])value);
            case DataType.DoubleArray: return JsonSerializer.Serialize((double[])value);
            case DataType.FloatArray:
            case DataType.SingleArray: return JsonSerializer.Serialize((float[])value);
            case DataType.ShortArray:
            case DataType.Int16Array: return JsonSerializer.Serialize((short[])value);
            case DataType.UshortArray:
            case DataType.UInt16Array: return JsonSerializer.Serialize((ushort[])value);
            case DataType.IntArray:
            case DataType.Int32Array: return JsonSerializer.Serialize((int[])value);
            case DataType.UintArray:
            case DataType.UInt32Array: return JsonSerializer.Serialize((uint[])value);
            case DataType.LongArray:
            case DataType.Int64Array: return JsonSerializer.Serialize((long[])value);
            case DataType.UlongArray:
            case DataType.UInt64Array: return JsonSerializer.Serialize((ulong[])value);
            default:
                throw new InvalidCastException($"不支持的数据类型: {type}");
        }
    }

    private static T[] FromJson<T>(string json) => JsonSerializer.Deserialize<T[]>(json) ?? Array.Empty<T>();

    /// <summary>
    /// ByteArray 特殊处理：System.Text.Json 默认把 byte[] 当 base64 字符串，
    /// 数字数组会解析失败。这里数组走 int[] 再压成 byte[]，字符串则按 base64 解。
    /// </summary>
    private static byte[] ByteArrayFromJson(string json)
    {
        if (json.StartsWith('['))
            return JsonSerializer.Deserialize<int[]>(json)!.Select(v => (byte)v).ToArray();
        return JsonSerializer.Deserialize<byte[]>(json) ?? Array.Empty<byte>();
    }

    private static bool ParseBool(string s) => s switch
    {
        "1" or "true" or "True" or "TRUE" => true,
        "0" or "false" or "False" or "FALSE" => false,
        _ => bool.Parse(s),
    };
}