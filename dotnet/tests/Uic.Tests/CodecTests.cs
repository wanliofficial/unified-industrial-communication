using System.Text;
using Uic.Codec.Modbus;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// 编解码器与分帧的单元断言。金报文覆盖「正常路径的字节」，
/// 这里覆盖「坏帧、越界、异常码」——那些不会出现在正常抓包里的路径。
/// </summary>
internal static class CodecTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("codec/crc16_known_vectors", Crc16));
        tests.Add(new TestCase("codec/lrc_known_vectors", Lrc));
        tests.Add(new TestCase("codec/byte_order_encodes_as_expected", ByteOrderEncodesAsExpected));
        tests.Add(new TestCase("codec/byte_order_roundtrip", ByteOrderRoundtrip));
        tests.Add(new TestCase("codec/byte_order_does_not_scramble_text", ByteOrderDoesNotScrambleText));
        tests.Add(new TestCase("codec/encode_rejects_out_of_range", EncodeRejectsOutOfRange));
        tests.Add(new TestCase("codec/alias_types_share_bytes_and_keep_identity", AliasTypesShareBytes));
        tests.Add(new TestCase("codec/encode_rejects_overlong_text", EncodeRejectsOverlongText));
        tests.Add(new TestCase("codec/datetime_is_unix_milliseconds", DateTimeIsUnixMilliseconds));
        tests.Add(new TestCase("codec/window_rejects_invalid_spans", WindowRejectsInvalidSpans));
        tests.Add(new TestCase("codec/window_merges_and_measures", WindowMergesAndMeasures));
        tests.Add(new TestCase("codec/write_rejects_readonly_and_bit_mismatch", WriteRejectsReadOnlyAndBitMismatch));
        tests.Add(new TestCase("codec/write_echo_must_match_request", WriteEchoMustMatchRequest));
        tests.Add(new TestCase("codec/exception_codes_map_to_kinds", ExceptionCodesMapToKinds));
        tests.Add(new TestCase("codec/decode_rejects_inconsistent_frames", DecodeRejectsInconsistentFrames));
        tests.Add(new TestCase("codec/framing_rejects_corruption", FramingRejectsCorruption));
        tests.Add(new TestCase("codec/read_limits", ReadLimits));
        tests.Add(new TestCase("codec/array_roundtrip_per_element_byte_order", ArrayRoundtripPerElementByteOrder));
        tests.Add(new TestCase("codec/array_encode_rejects_wrong_element_count", ArrayEncodeRejectsWrongElementCount));
        tests.Add(new TestCase("codec/array_decode_requires_enough_bytes", ArrayDecodeRequiresEnoughBytes));
        tests.Add(new TestCase("codec/array_rejects_non_numeric_element_types", ArrayRejectsNonNumericTypes));
        tests.Add(new TestCase("codec/file_record_read_frame_shape", FileRecordReadFrameShape));
        tests.Add(new TestCase("codec/file_record_write_frame_shape", FileRecordWriteFrameShape));
        tests.Add(new TestCase("codec/file_record_decode_rejects_bad_frames", FileRecordDecodeRejectsBadFrames));
    }

    private static Task Crc16(TestContext t)
    {
        // 业界通用的校验向量：ASCII "123456789" 的 Modbus CRC16 = 0x4B37。
        t.Equal((ushort)0x4B37, ModbusConstants.Crc16(Encoding.ASCII.GetBytes("123456789")), "CRC of 123456789");
        t.Equal((ushort)0xFFFF, ModbusConstants.Crc16(ReadOnlySpan<byte>.Empty), "CRC of empty input");

        // 与金报文同源：01 03 0064 0002 → 线上 85 D4（小端）。
        var request = Convert.FromHexString("010300640002");
        t.Equal((ushort)0xD485, ModbusConstants.Crc16(request), "CRC of the golden read request");

        return Task.CompletedTask;
    }

    private static Task Lrc(TestContext t)
    {
        t.Equal((byte)0x96, ModbusConstants.Lrc(Convert.FromHexString("010300640002")), "LRC of the golden read request");
        t.Equal((byte)0xE3, ModbusConstants.Lrc(Convert.FromHexString("010304000A000B")), "LRC of the golden read response");

        // LRC 是补码：任意帧「内容 + LRC」逐字节求和必须为 0。
        var body = Convert.FromHexString("010304000A000B");
        t.Equal(0, (body.Sum(b => b) + ModbusConstants.Lrc(body)) & 0xFF, "body + LRC sums to zero");

        return Task.CompletedTask;
    }

    private static Task ByteOrderEncodesAsExpected(TestContext t)
    {
        var value = DataValue.Number(DataType.Float, 1.5);

        t.Equal("3FC00000", Hex(ValueCodec.Encode(value, DataType.Float, DataFormat.ABCD, 2)), "ABCD");
        t.Equal("00003FC0", Hex(ValueCodec.Encode(value, DataType.Float, DataFormat.CDAB, 2)), "CDAB");
        t.Equal("C03F0000", Hex(ValueCodec.Encode(value, DataType.Float, DataFormat.BADC, 2)), "BADC");
        t.Equal("0000C03F", Hex(ValueCodec.Encode(value, DataType.Float, DataFormat.DCBA, 2)), "DCBA");

        return Task.CompletedTask;
    }

    private static Task ByteOrderRoundtrip(TestContext t)
    {
        foreach (var order in Enum.GetValues<DataFormat>())
        {
            foreach (var (type, value) in new (DataType, DataValue)[]
                     {
                         (DataType.Int16, DataValue.Number(DataType.Int16, -1234)),
                         (DataType.UInt16, DataValue.Number(DataType.UInt16, 65000)),
                         (DataType.Int32, DataValue.Number(DataType.Int32, -2_000_000)),
                         (DataType.UInt32, DataValue.Number(DataType.UInt32, 4_000_000_000d)),
                         (DataType.Float, DataValue.Number(DataType.Float, 3.25)),
                         (DataType.Double, DataValue.Number(DataType.Double, -0.125)),
                     })
            {
                var raw = ValueCodec.Encode(value, type, order, type.Registers());
                var decoded = ValueCodec.Decode(raw, type, order);

                t.Equal(type, decoded.Type, $"{order}/{type}: type");
                t.Close(value.AsNumber(), decoded.AsNumber(), 1e-6, $"{order}/{type}: value");
            }
        }

        return Task.CompletedTask;
    }

    /// <summary>
    /// 字节序只对「寄存器里拼出来的 32/64 位数值」有意义。字符串与字节序列是原样字节流，
    /// 套用字序会把相邻字符互换：设备级 byteOrder 常为 float32 设成 cdab，一设上去
    /// 整台设备的字符串点位就全变成乱码，而且读回来「像是有值」，比报错更难发现。
    /// 写方向更危险——错位的字节会真的发给设备。
    /// </summary>
    private static Task ByteOrderDoesNotScrambleText(TestContext t)
    {
        // "ABCD" 在寄存器里就是 4 个字节的字节流，任何字序下都必须原样读回。
        var raw = Encoding.ASCII.GetBytes("ABCD");

        foreach (var order in Enum.GetValues<DataFormat>())
        {
            t.Equal("ABCD", ValueCodec.Decode(raw, DataType.String, order).Text,
                $"{order}: a string is a raw byte sequence, not a word-ordered number");

            t.Equal("41424344", Hex(ValueCodec.Encode(DataValue.String("ABCD"), DataType.String, order, 2)),
                $"{order}: writing a string must not reorder its bytes");
        }

        // bytes 类型同理：它是二进制载荷，重排会把它变成另一个值。
        var blob = Convert.FromHexString("0102030405060708");
        foreach (var order in Enum.GetValues<DataFormat>())
        {
            var decoded = ValueCodec.Decode(blob, DataType.ByteArray, order);
            t.Equal(Hex(blob), Hex(Convert.FromBase64String(decoded.Text!)),
                $"{order}: a byte blob keeps its byte order");
        }

        return Task.CompletedTask;
    }

    /// <summary>
    /// 40 值里的六组别名（Single/Float、Short/Int16、Ushort/UInt16、Int/Int32、
    /// Uint/UInt32、Long/Int64、Ulong/UInt64）在 Snet 里是**不同的枚举值**，但读写行为相同。
    ///
    /// 两条都要钉住，且方向相反：
    /// - 只认 canonical 会让声明了别名的点位在编解码处直接 NotSupportedException（现场可配、跑不起来）；
    /// - 把别名归一成 canonical 则往返「通过」但类型字段被改写，写回设备的声明与点表不一致，
    ///   按 Single 解析的消费方对不上——所以断言解码结果的 <c>Type</c> 仍是声明的那一边。
    /// </summary>
    private static Task AliasTypesShareBytes(TestContext t)
    {
        (DataType Alias, DataType Canonical, double Value)[] pairs =
        {
            (DataType.Single, DataType.Float, 3.5),
            (DataType.Short, DataType.Int16, -1234),
            (DataType.Ushort, DataType.UInt16, 65_000),
            (DataType.Int, DataType.Int32, -70_000),
            (DataType.Uint, DataType.UInt32, 4_000_000_000),
            (DataType.Long, DataType.Int64, -9_000_000_000),
            (DataType.Ulong, DataType.UInt64, 18_000_000_000),
        };

        foreach (var (alias, canonical, value) in pairs)
        {
            var aliasBytes = ValueCodec.Encode(DataValue.Number(alias, value), alias, DataFormat.ABCD, 0);
            var canonicalBytes = ValueCodec.Encode(
                DataValue.Number(canonical, value), canonical, DataFormat.ABCD, 0);

            t.Equal(Hex(canonicalBytes), Hex(aliasBytes),
                $"{alias} and {canonical} put the same {value} on the wire");
            t.Equal(canonical.Registers(), alias.Registers(),
                $"{alias} occupies the same register window as {canonical}");

            var decoded = ValueCodec.Decode(aliasBytes, alias, DataFormat.ABCD, 1);
            t.Equal(value, decoded.AsNumber(), $"{alias} decodes back to {value}");
            t.Equal(alias, decoded.Type, $"{alias} keeps its own type instead of {canonical}");
        }

        return Task.CompletedTask;
    }

    /// <summary>
    /// 写入值超出类型范围必须报错，不能静默取模。70000 写进 uint16 会变成 4464，
    /// 设备收到的是用户从未输入过的值，API 却报 ok——现场只会表现为「设备不听话」。
    /// 小数截断是允许的：点位 scale 换算后本来就常带小数。
    /// </summary>
    private static Task EncodeRejectsOutOfRange(TestContext t)
    {
        static byte[] Encode(DataType type, double value, int registers)
            => ValueCodec.Encode(DataValue.Number(type, value), type, DataFormat.ABCD, registers);

        t.Throws<FormatException>(() => Encode(DataType.UInt16, 70_000, 1), "uint16 overflow must not wrap");
        t.Throws<FormatException>(() => Encode(DataType.Int16, -40_000, 1), "int16 underflow must not wrap");
        t.Throws<FormatException>(() => Encode(DataType.UInt32, -1, 2), "negative into uint32");
        t.Throws<FormatException>(() => Encode(DataType.UInt64, 1.9e19, 4), "uint64 overflow");
        t.Throws<FormatException>(() => Encode(DataType.Int64, 9.3e18, 4), "int64 overflow");
        t.Throws<FormatException>(() => Encode(DataType.Float, 1e300, 2), "double too large for float32");
        t.Throws<FormatException>(() => Encode(DataType.Double, double.NaN, 4), "nan is not a writable value");
        t.Throws<FormatException>(() => Encode(DataType.Float, double.PositiveInfinity, 2), "infinity is not writable");
        // 边界值本身要能写：范围检查不能把合法的最大值一起挡掉。
        t.Equal("FFFF", Hex(Encode(DataType.UInt16, 65_535, 1)), "uint16 max");
        t.Equal("7FFF", Hex(Encode(DataType.Int16, 32_767, 1)), "int16 max");
        t.Equal("FFFFFFFF", Hex(Encode(DataType.UInt32, 4_294_967_295d, 2)), "uint32 max");
        t.Equal("000A", Hex(Encode(DataType.UInt16, 10.9, 1)), "fraction truncates");

        return Task.CompletedTask;
    }

    /// <summary>
    /// 文本/字节串比点位长时必须报错。截断会安静地写半截，回读看起来仍然「有值」；
    /// 现场的后果是配方名、序列号被悄悄改短，直到对账才发现。
    /// </summary>
    private static Task EncodeRejectsOverlongText(TestContext t)
    {
        t.Throws<FormatException>(
            () => ValueCodec.Encode(DataValue.String("ABCDE"), DataType.String, DataFormat.ABCD, 2),
            "5 chars into 2 registers");
        t.Throws<FormatException>(
            () => ValueCodec.Encode(DataValue.Bytes(new byte[5]), DataType.ByteArray, DataFormat.ABCD, 2),
            "5 bytes into 2 registers");

        // 恰好装满与不足（补 0）都仍然合法。
        t.Equal("41424344",
            Hex(ValueCodec.Encode(DataValue.String("ABCD"), DataType.String, DataFormat.ABCD, 2)),
            "exact fit");
        t.Equal("41420000",
            Hex(ValueCodec.Encode(DataValue.String("AB"), DataType.String, DataFormat.ABCD, 2)),
            "short text is padded");

        return Task.CompletedTask;
    }

    /// <summary>
    /// 时间型点位按现场最常见的约定编解码：4 个寄存器里的 int64 Unix 毫秒（UTC）。
    /// 用 Montgomery 之外的固定时刻断言字节，确保「大端 + 毫秒」不会被悄悄改成秒或本地时间。
    /// </summary>
    private static Task DateTimeIsUnixMilliseconds(TestContext t)
    {
        var local = new DateTimeOffset(2026, 11, 5, 20, 47, 46, 123, TimeSpan.FromHours(8));
        var value = DataValue.DateTime(local);

        t.Equal(DataType.DateTime, value.Type, "datetime factory sets the type");
        t.Equal("2026-11-05T12:47:46.123Z", value.Text, "the value is normalized to ISO-8601 UTC");
        t.Equal(4, DataType.DateTime.Registers(), "datetime occupies four registers");
        t.Ok(!DataType.DateTime.IsNumeric(), "datetime is not a numeric type, so scaling does not apply");

        var raw = ValueCodec.Encode(value, DataType.DateTime, DataFormat.ABCD, 4);
        t.Equal("000001A1ABC041CB", Hex(raw), "int64 unix milliseconds, big-endian");

        var decoded = ValueCodec.Decode(raw, DataType.DateTime, DataFormat.ABCD);
        t.Equal("2026-11-05T12:47:46.123Z", decoded.Text, "decode returns the same instant");
        t.Ok(decoded.Matches(value), "encoder and decoder agree");

        // 四态字节序同样适用于 64 位时间值；只验证往返，具体排列与 Int64 一致。
        foreach (var order in Enum.GetValues<DataFormat>())
        {
            var round = ValueCodec.Decode(
                ValueCodec.Encode(value, DataType.DateTime, order, 4), DataType.DateTime, order);
            t.Ok(round.Matches(value), $"{order}: datetime round-trips");
        }

        // 文本坏了必须报错：写成 0 会变成 1970-01-01，在趋势图上看起来像合法读数。
        t.Throws<FormatException>(
            () => ValueCodec.Encode(
                new DataValue { Type = DataType.DateTime, Text = "not-a-timestamp" },
                DataType.DateTime, DataFormat.ABCD, 4),
            "an invalid datetime is rejected instead of encoded as the epoch");

        return Task.CompletedTask;
    }

    private static Task WindowRejectsInvalidSpans(TestContext t)
    {
        PointRef Point(string id, string area, int offset, DataType type = DataType.UInt16, int length = 1)
            => new(id, AddressText.Format(PointAddress.Register(area, offset)), type, DataFormat.ABCD, length);

        t.Throws<DriverException>(() => ModbusCodec.Window(Array.Empty<PointRef>()), "empty span");

        // 混合区不能合并：同一帧里既有线圈又有保持寄存器，从站会按第一个功能码整帧拒绝。
        t.Throws<DriverException>(
            () => ModbusCodec.Window(new[] { Point("a", "holding", 0), Point("b", "coil", 0) }),
            "mixed areas");

        t.Throws<DriverException>(
            () => ModbusCodec.Window(new[] { Point("a", "holding", -1) }),
            "negative offset");

        // 126 个寄存器超过协议上限 125。
        t.Throws<DriverException>(
            () => ModbusCodec.Window(new[]
            {
                Point("a", "holding", 0, DataType.UInt16, 1),
                Point("b", "holding", 125, DataType.UInt16, 1),
            }),
            "window larger than 125 registers");

        // 结构化地址收口后，缺少区域的名字在驱动访问 Address 时被拒（PointRef 惰性解析：
        // addressName 是协议私有的，构造点位视图时不能假定它一定是 area:offset 形态）。
        // 窗口规划一读 Address 就抛，故坏地址仍进不到发帧阶段。
        t.Throws<DriverException>(
            () => ModbusCodec.Window(new[] { new PointRef("a", ":", DataType.UInt16, DataFormat.ABCD, 1) }),
            "missing area");

        return Task.CompletedTask;
    }

    private static Task WindowMergesAndMeasures(TestContext t)
    {
        PointRef Point(string id, string area, int offset, int length = 1)
            => new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.UInt16, DataFormat.ABCD, length);

        var merged = ModbusCodec.Window(new[] { Point("a", "holding", 10), Point("b", "holding", 12) });
        t.Equal(10, merged.Start, "start");
        t.Equal(3, merged.Quantity, "quantity covers the gap");
        t.Equal(6, merged.ByteCount, "byte count");

        var bits = ModbusCodec.Window(new[]
        {
            new PointRef("a", AddressText.Format(PointAddress.Register("coil", 0)), DataType.Bool, DataFormat.ABCD, 1),
            new PointRef("b", AddressText.Format(PointAddress.Register("coil", 9)), DataType.Bool, DataFormat.ABCD, 1),
        });
        t.Equal(10, bits.Quantity, "bit quantity");
        t.Equal(2, bits.ByteCount, "two bytes for ten bits");

        return Task.CompletedTask;
    }

    private static Task WriteRejectsReadOnlyAndBitMismatch(TestContext t)
    {
        var codec = new ModbusCodec("t");

        var inputPoint = new PointRef("p", AddressText.Format(PointAddress.Register("input", 0)), DataType.UInt16, DataFormat.ABCD, 1);
        t.Throws<DriverException>(
            () => codec.EncodeWrite(new WriteCommand(inputPoint, DataValue.Number(DataType.UInt16, 1))),
            "write to input registers");

        var holdingBool = new PointRef("p", AddressText.Format(PointAddress.Register("holding", 0)), DataType.Bool, DataFormat.ABCD, 1);
        t.Throws<DriverException>(
            () => codec.EncodeWrite(new WriteCommand(holdingBool, DataValue.Boolean(true))),
            "bool write outside coil area");

        // 32 位写必须走 FC16，且寄存器数不能超限。
        var wide = new PointRef("p", AddressText.Format(PointAddress.Register("holding", 4)), DataType.UInt64, DataFormat.ABCD, 4);
        t.Equal("1000040004", Hex(codec.EncodeWrite(new WriteCommand(wide, DataValue.Number(DataType.UInt64, 1)))[..5]),
            "64-bit write uses FC16");

        return Task.CompletedTask;
    }

    /// <summary>
    /// 写响应必须逐字节回显请求：FC05 回显地址与线圈值，FC06 回显地址与寄存器值，
    /// FC16 回显地址与数量。只比地址的话，「写 1 却回显 0」会被当成写入成功——
    /// CRC 只能挡住线路噪声，挡不住从站回错值或单元号配错。
    /// </summary>
    private static Task WriteEchoMustMatchRequest(TestContext t)
    {
        var codec = new ModbusCodec("t");

        var register = new PointRef("p", AddressText.Format(PointAddress.Register("holding", 100)), DataType.UInt16, DataFormat.ABCD, 1);
        var single = new WriteCommand(register, DataValue.Number(DataType.UInt16, 1234));

        // 正确的回显要通过，别把正常响应一起挡掉。
        t.Equal("p", codec.DecodeWrite(single, Convert.FromHexString("06006404D2")).PointId, "FC06 echo matches");

        var valueMismatch = t.Throws<DriverException>(
            () => codec.DecodeWrite(single, Convert.FromHexString("06006404D3")), "FC06 value echo differs");
        t.Equal(ErrorKind.Protocol, valueMismatch.Kind, "a wrong value echo is a protocol error, not an address error");

        // 只让地址对不上、值完全一致：驱动必须靠地址字节发现，而不是只看值。
        // 回显比较是一段共享的「重新编码请求再逐字节比对」，FC05/06/16 都走这一条；
        // 这里钉住其中的地址分量，否则「写 100 却回显 101 的值」会被当成写成功。
        t.Throws<DriverException>(
            () => codec.DecodeWrite(single, Convert.FromHexString("06006504D2")), "FC06 address echo differs");

        var coil = new PointRef("p", AddressText.Format(PointAddress.Register("coil", 3)), DataType.Bool, DataFormat.ABCD, 1);
        codec.DecodeWrite(new WriteCommand(coil, DataValue.Boolean(true)), Convert.FromHexString("050003FF00"));
        t.Throws<DriverException>(
            () => codec.DecodeWrite(new WriteCommand(coil, DataValue.Boolean(true)),
                Convert.FromHexString("0500030000")), "FC05 coil echo says off");

        var wide = new PointRef("p", AddressText.Format(PointAddress.Register("holding", 4)), DataType.Float, DataFormat.ABCD, 2);
        var multi = new WriteCommand(wide, DataValue.Number(DataType.Float, 1.5));
        t.Equal("p", codec.DecodeWrite(multi, Convert.FromHexString("1000040002")).PointId, "FC16 echo matches");
        t.Throws<DriverException>(
            () => codec.DecodeWrite(multi, Convert.FromHexString("1000040003")), "FC16 quantity echo differs");

        return Task.CompletedTask;
    }

    private static Task ExceptionCodesMapToKinds(TestContext t)
    {
        var codec = new ModbusCodec("t");
        var points = new[]
        {
            new PointRef("p", AddressText.Format(PointAddress.Register("holding", 0)), DataType.UInt16, DataFormat.ABCD, 1),
        };

        var expected = new (byte Code, ErrorKind Kind)[]
        {
            (0x01, ErrorKind.Unsupported),
            (0x02, ErrorKind.Address),
            (0x03, ErrorKind.Protocol),
            (0x04, ErrorKind.Connection),
            (0x05, ErrorKind.Connection),
            (0x06, ErrorKind.Connection),
            (0x08, ErrorKind.Connection),
            (0x0A, ErrorKind.Address),
            (0x0B, ErrorKind.Timeout),
        };

        foreach (var (code, kind) in expected)
        {
            var response = new byte[] { 0x83, code };

            try
            {
                codec.DecodeRead(points, response);
                t.Fail($"exception 0x{code:x2} should throw");
            }
            catch (DriverException ex)
            {
                t.Equal(kind, ex.Kind, $"exception 0x{code:x2}: kind");
            }
        }

        return Task.CompletedTask;
    }

    private static Task DecodeRejectsInconsistentFrames(TestContext t)
    {
        var codec = new ModbusCodec("t");
        var points = new[]
        {
            new PointRef("a", AddressText.Format(PointAddress.Register("holding", 0)), DataType.UInt16, DataFormat.ABCD, 1),
            new PointRef("b", AddressText.Format(PointAddress.Register("holding", 1)), DataType.UInt16, DataFormat.ABCD, 1),
        };

        // 字节数比窗口少：帧边界错了，不能「按需截取」。
        t.Throws<DriverException>(
            () => codec.DecodeRead(points, Convert.FromHexString("03020001")),
            "byte count smaller than window");

        // 功能码回显不对：说明响应串了事务。
        t.Throws<DriverException>(
            () => codec.DecodeRead(points, Convert.FromHexString("040400010002")),
            "function echo mismatch");

        // 有效载荷被截断。
        t.Throws<DriverException>(
            () => codec.DecodeRead(points, Convert.FromHexString("03040001")),
            "truncated payload");

        // 写响应回显的地址不一致。
        var point = new PointRef("a", AddressText.Format(PointAddress.Register("holding", 5)), DataType.UInt16, DataFormat.ABCD, 1);
        var command = new WriteCommand(point, DataValue.Number(DataType.UInt16, 7));
        t.Throws<DriverException>(
            () => codec.DecodeWrite(command, Convert.FromHexString("0600060007")),
            "write address echo mismatch");

        return Task.CompletedTask;
    }

    private static Task FramingRejectsCorruption(TestContext t)
    {
        t.Throws<DriverException>(
            () => ModbusTcpFrame.Parse(Convert.FromHexString("00010000000601")),
            "short TCP frame");

        t.Throws<DriverException>(
            () => ModbusTcpFrame.Parse(Convert.FromHexString("000100010006010300640002")),
            "non-zero protocol id");

        t.Throws<DriverException>(
            () => ModbusTcpFrame.Parse(Convert.FromHexString("000100000001010300640002")),
            "MBAP length below the minimum");

        // CRC 故意改一位。
        t.Throws<DriverException>(
            () => ModbusRtuFrame.Parse(Convert.FromHexString("010304000A000B9BF7")),
            "RTU CRC mismatch");

        t.Throws<DriverException>(
            () => ModbusAsciiFrame.Parse(":010304000A000BE4\r\n"),
            "ASCII LRC mismatch");

        t.Throws<DriverException>(
            () => ModbusAsciiFrame.Parse("010304000A000BE3"),
            "ASCII frame without guard characters");

        return Task.CompletedTask;
    }

    private static Task ReadLimits(TestContext t)
    {
        var codec = new ModbusCodec("t");

        // 单次读 125 个寄存器是上限，再多必须由规划层切开。
        var atLimit = new[]
        {
            new PointRef("a", AddressText.Format(PointAddress.Register("holding", 0)), DataType.UInt16, DataFormat.ABCD, 1),
            new PointRef("b", AddressText.Format(PointAddress.Register("holding", 124)), DataType.UInt16, DataFormat.ABCD, 1),
        };

        var pdu = codec.EncodeRead(atLimit);
        t.Equal("030000007D", Hex(pdu), "125-register read request");

        var bits = new[]
        {
            new PointRef("a", AddressText.Format(PointAddress.Register("coil", 0)), DataType.Bool, DataFormat.ABCD, 1),
            new PointRef("b", AddressText.Format(PointAddress.Register("coil", 1999)), DataType.Bool, DataFormat.ABCD, 1),
        };

        t.Equal("01000007D0", Hex(codec.EncodeRead(bits)), "2000-bit read request");

        return Task.CompletedTask;
    }

    /// <summary>
    /// 数组编解码：每个元素单独套一次字节序变换。
    ///
    /// 这条用例的重点不是「能往返」，而是「元素边界不能被字节序搅乱」：
    /// 如果实现把整段字节整体反转（DCBA 的朴素做法），两个 float 会互相交换高低字，
    /// 解出来的值仍然「像正常读数」，比直接报错更难发现。
    /// </summary>
    private static Task ArrayRoundtripPerElementByteOrder(TestContext t)
    {
        var values = new[] { 1.5, -2.25, 0.125 };

        foreach (var order in Enum.GetValues<DataFormat>())
        {
            var value = DataValue.Numbers(DataType.Float, values);
            var raw = ValueCodec.Encode(value, DataType.Float, order, 2 * values.Length);
            var decoded = ValueCodec.Decode(raw, DataType.Float, order, values.Length);

            t.Ok(decoded.IsArray, $"{order}: decoded value is an array");
            t.Equal(values.Length, decoded.Count, $"{order}: element count");

            for (var i = 0; i < values.Length; i++)
            {
                t.Close(values[i], decoded.NumberAt(i), 1e-6, $"{order}: element {i}");
            }
        }

        // ABCD 的线上字节必须是逐元素的大端拼接，与手工计算一致。
        t.Equal("3FC00000C01000003E000000", Hex(ValueCodec.Encode(
            DataValue.Numbers(DataType.Float, values), DataType.Float, DataFormat.ABCD, 6)),
            "ABCD array bytes");

        // CDAB 只交换每个元素内部的两个字，元素顺序不变。
        t.Equal("00003FC00000C01000003E00", Hex(ValueCodec.Encode(
            DataValue.Numbers(DataType.Float, values), DataType.Float, DataFormat.CDAB, 6)),
            "CDAB array bytes are swapped per element");

        // uint16 数组占 3 个寄存器，读窗口按元素个数算。
        var words = DataValue.Numbers(DataType.UInt16, new double[] { 10, 11, 12 });
        t.Equal("000A000B000C", Hex(ValueCodec.Encode(words, DataType.UInt16, DataFormat.ABCD, 3)),
            "uint16 array bytes");

        return Task.CompletedTask;
    }

    private static Task ArrayEncodeRejectsWrongElementCount(TestContext t)
    {
        // 少一个元素就是少写一个寄存器：静默补齐会写成「3 个值 + 1 个 0」，
        // 回读时才发现，现场很难判断是写入错了还是设备截断了。
        t.Throws<FormatException>(
            () => ValueCodec.Encode(
                DataValue.Numbers(DataType.UInt16, new double[] { 1, 2 }),
                DataType.UInt16, DataFormat.ABCD, registers: 3),
            "element count does not match the declared registers");

        return Task.CompletedTask;
    }

    private static Task ArrayDecodeRequiresEnoughBytes(TestContext t)
    {
        t.Throws<FormatException>(
            () => ValueCodec.Decode(Convert.FromHexString("000A000B"), DataType.UInt16, DataFormat.ABCD, 3),
            "truncated array payload");

        return Task.CompletedTask;
    }

    private static Task ArrayRejectsNonNumericTypes(TestContext t)
    {
        // bool 按位寻址、string/bytes 靠显式长度、datetime 的线上值不是数字：
        // 它们都没有「定宽元素」这个概念，不允许当数组。
        foreach (var type in new[]
                 {
                     DataType.Bool, DataType.String, DataType.ByteArray, DataType.DateTime,
                 })
        {
            t.Ok(!type.SupportsArray(), $"{type} is not an array element type");

            t.Throws<NotSupportedException>(
                () => ValueCodec.Decode(new byte[16], type, DataFormat.ABCD, 2),
                $"{type}: array decode is rejected");
        }

        foreach (var type in new[]
                 {
                     DataType.Int16, DataType.UInt16, DataType.Int32, DataType.UInt32,
                     DataType.Int64, DataType.UInt64, DataType.Float, DataType.Double,
                 })
        {
            t.Ok(type.SupportsArray(), $"{type} supports arrays");
        }

        return Task.CompletedTask;
    }

    /// <summary>
    /// FC20 请求帧：功能码 0x14 + 字节数 + [参考类型 06 + 文件号 + 记录号 + 记录长度]。
    /// 记录长度是**寄存器**数（这里 2），不是字节数——写反了从站会按「4 个寄存器」回数据。
    /// </summary>
    private static Task FileRecordReadFrameShape(TestContext t)
    {
        var codec = new ModbusCodec("t");
        var point = new PointRef("r0", AddressText.Format(PointAddress.File(1, 0)), DataType.UInt16, DataFormat.ABCD, Length: 2, Count: 2);

        var pdu = codec.EncodeRead(new[] { point });

        // 14 | 07 | 06 | 0001 | 0000 | 0002
        t.Equal("140706000100000002", Hex(pdu), "FC20 request frame");

        return Task.CompletedTask;
    }

    /// <summary>
    /// FC21 请求帧：功能码 0x15 + 字节数 + [参考类型 + 文件号 + 记录号 + 记录长度 + 数据]。
    /// 字节数字段 = 7 字节子请求头 + 数据字节数；记录长度字段是寄存器数。
    /// </summary>
    private static Task FileRecordWriteFrameShape(TestContext t)
    {
        var codec = new ModbusCodec("t");
        var point = new PointRef("r0", AddressText.Format(PointAddress.File(2, 3)), DataType.UInt16, DataFormat.ABCD, Length: 2, Count: 2);

        var cmd = new WriteCommand(point, DataValue.Numbers(DataType.UInt16, new double[] { 0x1122, 0x3344 }));
        var pdu = codec.EncodeWrite(cmd);

        // 15 | 0B | 06 | 0002 | 0003 | 0002 | 1122 | 3344
        t.Equal("150B0600020003000211223344", Hex(pdu), "FC21 request frame");

        return Task.CompletedTask;
    }

    /// <summary>
    /// FC20 响应解析要拒绝几种「看起来能解」的坏帧：
    /// 参考类型不符、数据量与请求寄存器数不符、总字节数与帧长不符。
    /// 少给一截却「补 0 读出来」是最难查的一种——值像正常读数，位置已经错了。
    /// </summary>
    private static Task FileRecordDecodeRejectsBadFrames(TestContext t)
    {
        var codec = new ModbusCodec("t");
        var point = new PointRef("r0", AddressText.Format(PointAddress.File(1, 0)), DataType.UInt16, DataFormat.ABCD, Length: 2, Count: 2);

        // 正常帧：14 | 06 | 06 | 04 | 0007 0008
        var good = Convert.FromHexString("1406060400070008");
        var samples = codec.DecodeRead(new[] { point }, good);
        t.Equal(QualityType.Normal, samples[0].Quality, "a well-formed FC20 response decodes");
        t.Equal(7d, samples[0].Value!.NumberAt(0), "first register");
        t.Equal(8d, samples[0].Value!.NumberAt(1), "second register");

        // 参考类型不是 06。
        t.Throws<DriverException>(
            () => codec.DecodeRead(new[] { point }, Convert.FromHexString("1406070400070008")),
            "wrong reference type");

        // 数据量 2 字节（1 个寄存器），但请求的是 2 个寄存器。
        t.Throws<DriverException>(
            () => codec.DecodeRead(new[] { point }, Convert.FromHexString("140406020007")),
            "data length does not cover the requested registers");

        // 总字节数声称 6，实际只给了 4。
        t.Throws<DriverException>(
            () => codec.DecodeRead(new[] { point }, Convert.FromHexString("14060604")),
            "truncated FC20 frame");

        return Task.CompletedTask;
    }

    private static string Hex(byte[] bytes) => Convert.ToHexString(bytes);
}
