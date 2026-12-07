using System.Text.Json;
using System.Text.Json.Nodes;
using Uic.Config;
using Uic.Domain;

namespace Uic.Tests;

/// <summary>
/// 线上序列化契约。这是网关与 UI、SCADA、脚本之间唯一的握手点，
/// 一旦悄悄漂移，两侧都「自测通过」却互相读不懂。
///
/// 重点断言三处：时长写法、枚举小写、时间统一 UTC 且带 Z。
/// </summary>
internal static class JsonTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("json/duration_roundtrip", DurationRoundtrip));
        tests.Add(new TestCase("json/duration_accepts_common_spellings", DurationAcceptsCommonSpellings));
        tests.Add(new TestCase("json/duration_rejects_nonsense", DurationRejectsNonsense));
        tests.Add(new TestCase("json/enums_are_lowercase_wire_names", EnumsAreLowercaseWireNames));
        tests.Add(new TestCase("json/datavalue_roundtrip", DataValueRoundtrip));
        tests.Add(new TestCase("json/datavalue_wire_shape_is_stable", DataValueWireShape));
        tests.Add(new TestCase("json/datavalue_array_shape", DataValueArrayShape));
        tests.Add(new TestCase("json/config_point_count_roundtrip", ConfigPointCountRoundtrip));
        tests.Add(new TestCase("json/timestamps_are_utc_with_z", TimestampsAreUtcWithZ));
        tests.Add(new TestCase("json/config_roundtrip_is_lossless", ConfigRoundtripIsLossless));
        tests.Add(new TestCase("json/unknown_fields_are_tolerated", UnknownFieldsAreTolerated));
    }

    private static Task DurationRoundtrip(TestContext t)
    {
        foreach (var (text, expected) in new (string, TimeSpan)[]
                 {
                     ("500ms", TimeSpan.FromMilliseconds(500)),
                     ("1s", TimeSpan.FromSeconds(1)),
                     ("2m", TimeSpan.FromMinutes(2)),
                     ("1.5s", TimeSpan.FromMilliseconds(1500)),
                 })
        {
            t.Equal(expected, DurationConverter.Parse(text), $"parse '{text}'");
        }

        // 序列化回线上写法，再读回来必须完全一致。
        var json = JsonSerializer.Serialize(TimeSpan.FromMinutes(2), JsonDefaults.Options);
        t.Equal("\"2m\"", json, "duration is written in the compact form");

        var back = JsonSerializer.Deserialize<TimeSpan>(json, JsonDefaults.Options);
        t.Equal(TimeSpan.FromMinutes(2), back, "duration round-trips");

        // 没有整单位可用时（90 分钟）退化为秒：绝不输出 TimeSpan 的 "01:30:00"，
        // 那种写法与本转换器的语法不一致，写出去就读不回来。
        t.Equal("\"5400s\"", JsonSerializer.Serialize(TimeSpan.FromMinutes(90), JsonDefaults.Options),
            "non-integral durations fall back to seconds");

        return Task.CompletedTask;
    }

    private static Task DurationAcceptsCommonSpellings(TestContext t)
    {
        // 纯数字按毫秒：旧版本配置与手写脚本都这么写。
        var fromNumber = JsonSerializer.Deserialize<TimeSpan>("250", JsonDefaults.Options);
        t.Equal(TimeSpan.FromMilliseconds(250), fromNumber, "a bare number means milliseconds");

        // TimeSpan 的标准写法必须仍能读：配置文件可能由人从别处拷来。
        t.Equal(TimeSpan.FromHours(1), DurationConverter.Parse("01:00:00"), "hh:mm:ss");
        // 空字符串按 0 处理（字段缺省），但不能把一个写错的单位当成 0。
        t.Equal(TimeSpan.Zero,
            JsonSerializer.Deserialize<TimeSpan>("\"   \"", JsonDefaults.Options), "blank means zero");

        return Task.CompletedTask;
    }

    private static Task DurationRejectsNonsense(TestContext t)
    {
        // 写错的单位不能被悄悄当成毫秒——静默兜底会让「3 秒」采集变成 3 毫秒。
        t.Throws<FormatException>(() => DurationConverter.Parse("5 fortnights"), "unknown unit");
        t.Throws<FormatException>(() => DurationConverter.Parse("abc"), "not a duration");

        return Task.CompletedTask;
    }

    private static Task EnumsAreLowercaseWireNames(TestContext t)
    {
        foreach (var type in Enum.GetValues<DataType>())
        {
            var wire = JsonEnum.ToWire(type);
            t.Equal(wire.ToLowerInvariant(), wire, $"{type}: wire name is lowercase");
            t.Equal(type, JsonEnum.ParseDataType(wire), $"{type}: wire name round-trips");

            var json = JsonSerializer.Serialize(type, JsonDefaults.Options);
            t.Equal($"\"{wire}\"", json, $"{type}: serialized as a wire name, not a number");
        }

        // 旧线名必须原样可读：历史 Parquet 与旧配置写的就是这些名字，1c 不做数据迁移。
        // bcd16/bcd32 已退出（Snet 无 BCD），历史样本按已解码的整数还原成 uint16/uint32。
        t.Equal(DataType.Float, JsonEnum.ParseDataType("float32"), "legacy float32 keeps its meaning");
        t.Equal(DataType.Double, JsonEnum.ParseDataType("float64"), "legacy float64 keeps its meaning");
        t.Equal(DataType.ByteArray, JsonEnum.ParseDataType("bytes"), "legacy bytes maps to ByteArray");
        t.Equal(DataType.UInt16, JsonEnum.ParseDataType("bcd16"), "legacy bcd16 reads back as uint16");
        t.Equal(DataType.UInt32, JsonEnum.ParseDataType("bcd32"), "legacy bcd32 reads back as uint32");

        // 写出去的名字也必须是这三个字面量，而不是「随便什么能自己读回来的名字」：
        // 历史 Parquet 的 type 列、导出的配置、现场脚本里写死的就是 float32/float64/bytes。
        // 若把它改成 double/bytearray，网关自己仍然自洽（往返通过），存量消费方却读不懂。
        // 同理，别名在 Snet 里是不同枚举值，线名不能合并（Float 与 Single 各有一个）。
        t.Equal("float32", JsonEnum.ToWire(DataType.Float), "Float still writes as float32");
        t.Equal("float64", JsonEnum.ToWire(DataType.Double), "Double still writes as float64");
        t.Equal("bytes", JsonEnum.ToWire(DataType.ByteArray), "ByteArray still writes as bytes");
        t.Equal("single", JsonEnum.ToWire(DataType.Single), "the Single alias keeps its own wire name");
        t.Equal("uint16", JsonEnum.ToWire(DataType.UInt16), "unaligned integer names stay lowercase");
        t.Equal(DataType.Single, JsonEnum.ParseDataType("single"), "Single is not folded into Float");

        t.Ok(!JsonEnum.TryParseDataType("no-such-type", out _), "unknown wire names are a parse failure");
        t.Ok(JsonEnum.TryParseDataType("UInt16", out var u16) && u16 == DataType.UInt16,
            "parsing is case-insensitive");

        foreach (var quality in Enum.GetValues<QualityType>())
        {
            var wire = JsonEnum.ToWire(quality);
            t.Equal(quality, JsonEnum.ParseQuality(wire), $"{quality}: wire name round-trips");
        }

        // 数值枚举会诱使消费方写死序号；契约里明确禁止。
        t.Throws<JsonException>(
            () => JsonSerializer.Deserialize<QualityType>("1", JsonDefaults.Options),
            "integer enum values are rejected");

        return Task.CompletedTask;
    }

    private static Task DataValueRoundtrip(TestContext t)
    {
        foreach (var value in new[]
                 {
                     DataValue.Number(DataType.UInt16, 42),
                     DataValue.Number(DataType.Double, -0.125),
                     DataValue.Boolean(true),
                     DataValue.String("运行"),
                     DataValue.DateTime(new DateTimeOffset(2026, 11, 5, 12, 47, 46, 123, TimeSpan.Zero)),
                 })
        {
            var json = JsonSerializer.Serialize(value, JsonDefaults.Options);
            var back = JsonSerializer.Deserialize<DataValue>(json, JsonDefaults.Options);

            t.Ok(back is not null, $"deserialize {json}");
            t.Equal(value.Type, back!.Type, $"{json}: type");
            t.Equal(value.Num, back.Num, $"{json}: num");
            t.Equal(value.Bool, back.Bool, $"{json}: bool");
            t.Equal(value.Text, back.Text, $"{json}: text");
        }

        // 未知数值类型名降级为 uint16 而不是抛错：旧网关发来的新类型不该炸掉 UI。
        var lenient = JsonSerializer.Deserialize<DataValue>("{\"type\":\"quantum\",\"num\":1}", JsonDefaults.Options);
        t.Equal(DataType.UInt16, lenient!.Type, "unknown type falls back to uint16");

        return Task.CompletedTask;
    }

    private static Task DataValueWireShape(TestContext t)
    {
        t.Equal("{\"type\":\"uint16\",\"num\":42}",
            JsonSerializer.Serialize(DataValue.Number(DataType.UInt16, 42), JsonDefaults.Options),
            "numeric shape");

        t.Equal("{\"type\":\"bool\",\"bool\":true}",
            JsonSerializer.Serialize(DataValue.Boolean(true), JsonDefaults.Options),
            "boolean shape");

        // 默认编码器会把非 ASCII 转义。线上契约允许这样（JSON 语义等价），
        // 但编辑器里要能直接读，所以 UI 侧改用 UnsafeRelaxedJsonEscaping。
        t.Equal("{\"type\":\"string\",\"text\":\"\\u8FD0\\u884C\"}",
            JsonSerializer.Serialize(DataValue.String("运行"), JsonDefaults.Options),
            "text is JSON-escaped by default");

        // 未使用的字段不写空值：消费方用「字段存在性」判断类型是常见做法。
        t.Ok(!JsonSerializer.Serialize(DataValue.Boolean(false), JsonDefaults.Options).Contains("num"),
            "no stray num field");

        // 时间值走 text 字段，且固定为 UTC + Z：消费方不必猜时区。
        t.Equal("{\"type\":\"datetime\",\"text\":\"2026-11-05T12:47:46.123Z\"}",
            JsonSerializer.Serialize(
                DataValue.DateTime(new DateTimeOffset(2026, 11, 5, 20, 47, 46, 123, TimeSpan.FromHours(8))),
                JsonDefaults.Options),
            "datetime shape");

        return Task.CompletedTask;
    }

    private static Task TimestampsAreUtcWithZ(TestContext t)
    {
        var local = new DateTimeOffset(2026, 11, 5, 20, 47, 46, 123, TimeSpan.FromHours(8));
        var json = JsonSerializer.Serialize(local, JsonDefaults.Options);

        // 契约只允许一种写法：UTC + 毫秒 + Z。混着 +08:00 迟早被脚本按字面量解析错。
        t.Equal("\"2026-11-05T12:47:46.123Z\"", json, "timestamps are normalized to UTC and end with Z");

        var back = JsonSerializer.Deserialize<DateTimeOffset>(json, JsonDefaults.Options);
        t.Equal(local.UtcDateTime, back.UtcDateTime, "the instant is preserved");

        return Task.CompletedTask;
    }

    /// <summary>
    /// 数组值的线上形态：<c>{"type":"float32","array":[...]}</c>。
    ///
    /// 元素类型仍是 <c>type</c>，元素个数由数组长度表达——不为浮点数组新造
    /// <c>float32array</c> 这类类型名，消费方就不必维护「类型名 × 维度」的组合表。
    /// 同时必须只有一个值字段：<c>num</c> 与 <c>array</c> 并存会让消费方
    /// 必须自行决定「以谁为准」，两侧实现一旦不同就会出现静默错值。
    /// </summary>
    private static Task DataValueArrayShape(TestContext t)
    {
        var value = DataValue.Numbers(DataType.Float, new double[] { 1.5, -2.25 });

        var json = JsonSerializer.Serialize(value, JsonDefaults.Options);
        t.Equal("{\"type\":\"float32\",\"array\":[1.5,-2.25]}", json, "array shape");

        var back = JsonSerializer.Deserialize<DataValue>(json, JsonDefaults.Options)!;
        t.Equal(DataType.Float, back.Type, "type is the element type");
        t.Ok(back.IsArray, "the value round-trips as an array");
        t.Equal(2, back.Count, "element count");
        t.Close(1.5, back.NumberAt(0), 1e-9, "first element");
        t.Close(-2.25, back.NumberAt(1), 1e-9, "second element");

        // 标量的线上形态完全不变：旧消费者不需要任何改动。
        t.Equal("{\"type\":\"float32\",\"num\":1.5}",
            JsonSerializer.Serialize(DataValue.Number(DataType.Float, 1.5), JsonDefaults.Options),
            "scalars keep their original shape");

        // 数组里混进 null / 字符串说明生产方有 bug，宁可整体不解析也不要少一个元素：
        // 元素个数是数组语义的一部分，悄悄丢一个只会让后面的元素错位。
        t.Throws<JsonException>(
            () => JsonSerializer.Deserialize<DataValue>(
                "{\"type\":\"float32\",\"array\":[1.5,null]}", JsonDefaults.Options),
            "non-numeric array element is rejected");

        // 数组值参与写后回读比较：元素个数不同直接不等。
        var shorter = DataValue.Numbers(DataType.Float, new double[] { 1.5 });
        t.Ok(value.Matches(value), "identical arrays match");
        t.Ok(!value.Matches(shorter), "different element counts do not match");

        return Task.CompletedTask;
    }

    /// <summary>
    /// <c>count</c> 是点位配置里的字段：0/1 表示标量，&gt;1 表示定宽数组。
    /// 它必须能无损往返，并且推导出的寄存器窗口要按元素个数放大。
    /// </summary>
    private static Task ConfigPointCountRoundtrip(TestContext t)
    {
        var node = JsonNode.Parse(JsonDefaults.ToJson(DemoConfig.Build()))!.AsObject();
        var point = node["devices"]![0]!["points"]![0]!.AsObject();
        point["dataType"] = "float32";
        point["count"] = 4;
        // 地址窗口必须同时放大：校验会拒绝「count 说 8 个寄存器、地址只给 2 个」的配置。
        point["address"]!["length"] = 8;

        var parsed = ConfigStore.Parse(node.ToJsonString(), "count.json");
        var round = parsed.Devices[0].Points[0];

        t.Equal(4, round.Count, "count round-trips");
        t.Ok(round.IsArray, "count > 1 marks the point as an array");
        // float32 × 4 = 8 个寄存器：规划层按这个窗口一次读回整段数组。
        t.Equal(8, round.RegisterCount(), "the register window scales with the element count");

        // 只有定宽数值类型能成数组：string 的长度靠 length 声明，datetime 的线上值不是数字。
        var bad = JsonNode.Parse(JsonDefaults.ToJson(DemoConfig.Build()))!.AsObject();
        var badPoint = bad["devices"]![0]!["points"]![0]!.AsObject();
        badPoint["dataType"] = "string";
        badPoint["length"] = 8;
        badPoint["count"] = 4;

        try
        {
            ConfigStore.Parse(bad.ToJsonString(), "count-bad.json");
            t.Fail("a string array should be rejected");
        }
        catch (ConfigException ex)
        {
            t.Contains(string.Join("; ", ex.Problems), "count", "the problem names the count field");
        }

        return Task.CompletedTask;
    }

    private static Task ConfigRoundtripIsLossless(TestContext t)
    {
        var original = DemoConfig.Build(enableLocalModbus: true);
        var json = JsonDefaults.ToJson(original, indented: true);

        t.Contains(json, "\"interval\": \"1s\"", "durations use the compact form");

        var back = ConfigStore.Parse(json, "roundtrip.json");

        // 解析后再序列化必须字节一致：否则每次启动都会「产生一个新版本」。
        t.Equal(json, JsonDefaults.ToJson(back, indented: true), "round-trip is stable");
        t.Equal(original.Devices.Count, back.Devices.Count, "device count");
        t.Equal(original.Devices[0].Points.Count, back.Devices[0].Points.Count, "point count");
        t.Equal(original.Channels[1].Timeout, back.Channels[1].Timeout, "channel timeout");
        t.Equal(original.Devices[1].Interval, back.Devices[1].Interval, "device interval");

        return Task.CompletedTask;
    }

    private static Task UnknownFieldsAreTolerated(TestContext t)
    {
        // 前向兼容：新版本加的字段，旧版本的网关不该因为读不懂就拒绝启动。
        var json = JsonDefaults.ToJson(DemoConfig.Build());
        var node = JsonNode.Parse(json)!.AsObject();
        node["futureKnob"] = 42;

        var parsed = ConfigStore.Parse(node.ToJsonString(), "forward.json");
        t.Equal("demo-site", parsed.Site, "unknown top-level field is ignored");

        return Task.CompletedTask;
    }
}
