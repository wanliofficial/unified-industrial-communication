using Uic.Codec.EipCip;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// CIP 报文级验收：路径段、类型码、读写报文、status 分类、响应拆解。
///
/// 每个 hex 都对着 CIP 口径手算（路径段 0x20/0x24/0x30 逻辑段、0x91+长度+ASCII 数据段且奇数补 0、
/// Path Size 以 16 位字计、ReadTag 末尾 UINT 元素数、WriteTag 类型码 2B + 元素数 + 值、
/// 响应 service|0x80 + 保留 + status + 附加尺寸 + 类型码 + 值），照 pycomm3 参考实现钉死，
/// 任何一处写错都会立刻失配。
/// </summary>
internal static class CipMessageTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("eip/read_tag_golden", ReadTagGolden));
        tests.Add(new TestCase("eip/write_tag_golden", WriteTagGolden));
        tests.Add(new TestCase("eip/get_attributes_golden", GetAttributesGolden));
        tests.Add(new TestCase("eip/ucmm_read_golden", UcmmReadGolden));
        tests.Add(new TestCase("eip/type_marker_maps", TypeMarkerMaps));
        tests.Add(new TestCase("eip/sint_is_rejected", SIntRejected));
        tests.Add(new TestCase("eip/status_maps_to_quality", StatusMaps));
        tests.Add(new TestCase("eip/read_response_parses_scalar_and_array", ReadResponseParses));
    }

    // 符号 "Motor1.Run" 的两段数据段：
    //   "Motor1"(6) → 91 06 4D 6F 74 6F 72 31
    //   "Run"(3,奇数补0)→ 91 03 52 75 6E 00
    //   合计 14 字节 → Path Size = 7
    private static readonly byte[] ReadMotor1RunCip =
    {
        0x4C, 0x07,
        0x91, 0x06, 0x4D, 0x6F, 0x74, 0x6F, 0x72, 0x31,
        0x91, 0x03, 0x52, 0x75, 0x6E, 0x00,
        0x01, 0x00, // elements = 1
    };

    private static Task ReadTagGolden(TestContext t)
    {
        var target = Target("Motor1.Run");
        var cip = CipMessage.BuildReadTag(target, 1);
        t.Equal(Hex(ReadMotor1RunCip), Hex(cip), "ReadTag CIP payload (Motor1.Run, 1 elem)");

        // 再验证 SendRRData 封装：24B 头 + 16B 前缀 + CIP。
        var frame = EipEncap.BuildSendRRData(cip, sessionHandle: 0, senderContext: 0);

        byte[] header =
        {
            0x6F, 0x00,       // Command = SendRRData (0x006F)
            0x22, 0x00,       // Length = 34 (16 prefix + 18 CIP)
            0x00, 0x00, 0x00, 0x00, // handle
            0x00, 0x00, 0x00, 0x00, // status
            0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // context
            0x00, 0x00, 0x00, 0x00, // options
        };
        byte[] prefix =
        {
            0x00, 0x00, 0x00, 0x00, // interface handle
            0x0A, 0x00,             // timeout 10
            0x02, 0x00,             // item count 2
            0x00, 0x00, 0x00, 0x00, // null address item (type 0, len 0)
            0xB2, 0x00,             // unconnected data item type 0x00B2
            0x12, 0x00,             // data item length = 18
        };
        var expected = Combine(header, prefix, ReadMotor1RunCip);
        t.Equal(58, frame.Length, "SendRRData ReadTag frame is 24+34=58 bytes");
        t.Equal(Hex(expected), Hex(frame), "full SendRRData ReadTag frame");

        return Task.CompletedTask;
    }

    private static Task WriteTagGolden(TestContext t)
    {
        // WriteTag "Speed" REAL = 55.5f（0x425E0000，小端 00 00 5E 42）。
        // "Speed"(5,奇数补0) → 91 05 53 70 65 65 64 00，共 8 字节 → Path Size = 4。
        var target = Target("Speed");
        var value = BitConverter.GetBytes(55.5f);
        var cip = CipMessage.BuildWriteTag(target, DataType.Float, value, 1);

        byte[] expected =
        {
            0x4D, 0x04,
            0x91, 0x05, 0x53, 0x70, 0x65, 0x65, 0x64, 0x00,
            0xCA, 0x00, // type code REAL = 0x00CA
            0x01, 0x00, // elements = 1
            0x00, 0x00, 0x5E, 0x42, // 55.5f little-endian
        };
        t.Equal(Hex(expected), Hex(cip), "WriteTag CIP payload (Speed REAL 55.5)");

        return Task.CompletedTask;
    }

    private static Task GetAttributesGolden(TestContext t)
    {
        // Identity GetAttributesAll：class 1 / instance 1 → 逻辑段 20 01 24 01（4B → Path Size 2）
        var cip = CipMessage.BuildGetAttributesAll(1, 1);
        byte[] expected = { 0x01, 0x02, 0x20, 0x01, 0x24, 0x01 };
        t.Equal(Hex(expected), Hex(cip), "GetAttributesAll(Identity) CIP payload");

        return Task.CompletedTask;
    }

    private static Task UcmmReadGolden(TestContext t)
    {
        // UCMM：无 24B 封装头，裸 CIP。ReadTag "Speed" 1 元素：
        // "Speed"(5,补0) → 91 05 53 70 65 65 64 00（8B → Path Size 4）。
        var cip = CipMessage.BuildReadTag(Target("Speed"), 1);
        byte[] expected =
        {
            0x4C, 0x04,
            0x91, 0x05, 0x53, 0x70, 0x65, 0x65, 0x64, 0x00,
            0x01, 0x00,
        };
        t.Equal(Hex(expected), Hex(cip), "UCMM bare ReadTag CIP payload");

        return Task.CompletedTask;
    }

    private static Task TypeMarkerMaps(TestContext t)
    {
        // 枚举 → 码 → 枚举 往返；码值对照 CIP Vol1。
        (DataType type, ushort code)[] table =
        {
            (DataType.Bool, 0xC1), (DataType.Byte, 0xC6),
            (DataType.Short, 0xC3), (DataType.Ushort, 0xC7),
            (DataType.Int, 0xC4), (DataType.Uint, 0xC8),
            (DataType.Long, 0xC5), (DataType.Ulong, 0xC9),
            (DataType.Float, 0xCA), (DataType.Double, 0xCB),
            (DataType.String, 0xD0),
        };
        foreach (var (type, code) in table)
        {
            t.Equal(code, CipTypes.CodeFor(type), $"{type} → CIP code 0x{code:X2}");
            t.Equal(type, CipTypes.DataTypeFor(code), $"CIP code 0x{code:X2} → {type}");
        }

        // 别名与数组元素也归一到同一码
        t.Equal((ushort)0xCA, CipTypes.CodeFor(DataType.Single), "Single maps like Float");
        t.Equal((ushort)0xC4, CipTypes.CodeFor(DataType.IntArray), "IntArray element maps to DINT");

        return Task.CompletedTask;
    }

    private static Task SIntRejected(TestContext t)
    {
        // SINT (0xC2) 无对应标量 → 读取类型码时报 Address，消息点名 SINT。
        var ex = t.Throws<DriverException>(
            () => CipTypes.DataTypeFor(0xC2), "SINT has no matching scalar");
        t.Equal(ErrorKind.Address, ex.Kind, "SINT mapping is an address error");
        t.Contains(ex.Message, "SINT", "the message names SINT");

        return Task.CompletedTask;
    }

    private static Task StatusMaps(TestContext t)
    {
        (ushort status, ErrorKind kind, bool ok)[] table =
        {
            (0x00, ErrorKind.Protocol, true),
            (0x01, ErrorKind.Protocol, false),
            (0x02, ErrorKind.Protocol, false),
            (0x03, ErrorKind.Address, false),
            (0x04, ErrorKind.Address, false),
            (0x05, ErrorKind.Address, false),
            (0x06, ErrorKind.Protocol, false),
            (0x07, ErrorKind.Protocol, false),
            (0x08, ErrorKind.Unsupported, false),
            (0x09, ErrorKind.Address, false),
            (0x0A, ErrorKind.Address, false),
            (0x0C, ErrorKind.Protocol, false),
            (0x1F, ErrorKind.Unsupported, false),
            (0xFE, ErrorKind.Protocol, false), // 未知非零 → Protocol
        };
        foreach (var (status, kind, ok) in table)
        {
            var r = CipStatus.Classify(status);
            t.Equal(ok, r.Ok, $"status 0x{status:X2} ok flag");
            t.Equal(kind, r.Kind, $"status 0x{status:X2} error kind");
            t.Contains(r.Description, $"0x{status:X2}", $"status 0x{status:X2} message carries raw hex");
        }

        // 0x02 归 Temporary（temporary=true）
        t.Ok(CipStatus.Classify(0x02).Temporary, "0x02 (resource) is temporary");

        return Task.CompletedTask;
    }

    private static Task ReadResponseParses(TestContext t)
    {
        // 标量：DINT=42 → CC 00 00 00 C4 00 2A 00 00 00
        byte[] scalarReply =
        {
            0xCC, 0x00, // service 0x4C|0x80, reserved
            0x00, 0x00, // status 0, addl status words 0
            0xC4, 0x00, // type code DINT
            0x2A, 0x00, 0x00, 0x00,
        };
        var reply = CipMessage.ParseReply(scalarReply);
        t.Ok(reply.IsOk, "scalar reply status ok");
        var (typeCode, valueBytes) = CipMessage.SplitReadData(reply.Data);
        t.Equal((ushort)0xC4, typeCode, "scalar type code DINT");
        t.Equal(42, BitConverter.ToInt32(valueBytes.Span[..4]), "scalar DINT value = 42");

        // 数组：3 个 INT (0xC3)，1 2 3
        byte[] arrayReply =
        {
            0xCC, 0x00,
            0x00, 0x00,
            0xC3, 0x00,
            0x01, 0x00, 0x02, 0x00, 0x03, 0x00,
        };
        var arr = CipMessage.ParseReply(arrayReply);
        var (atCode, aBytes) = CipMessage.SplitReadData(arr.Data);
        t.Equal((ushort)0xC3, atCode, "array type code INT");
        t.Equal(6, aBytes.Length, "array carries 3×2 bytes");
        t.Equal(1, BitConverter.ToInt16(aBytes.Span[0..2]), "array[0]=1");
        t.Equal(3, BitConverter.ToInt16(aBytes.Span[4..6]), "array[2]=3");

        // 非零 status 走分类
        byte[] errReply = { 0xCC, 0x00, 0x05, 0x00 };
        var err = CipMessage.ParseReply(errReply);
        t.Ok(!err.IsOk, "error reply is not ok");
        t.Equal(ErrorKind.Address, CipStatus.Classify(err.Status).Kind, "status 0x05 → Address");

        return Task.CompletedTask;
    }

    private static EipTarget Target(string tag)
        => EipAddress.TryParse(null, tag, out var target, out var error)
            ? target
            : throw new InvalidOperationException($"{tag}: {error}");

    private static byte[] Combine(params byte[][] parts)
    {
        var len = parts.Sum(p => p.Length);
        var buf = new byte[len];
        var o = 0;
        foreach (var p in parts) { p.CopyTo(buf, o); o += p.Length; }
        return buf;
    }

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}