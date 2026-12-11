using Uic.Codec.EipCip;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// Wave 1 连接传输黄金帧：ForwardOpen / LargeForwardOpen 的参数块、SendUnitData 的
/// 地址项/数据项/序号、Port Segment 与槽号路由。全部按协议口径手算 hex 后逐字节比对，
/// 不写「编码一次、解码一次、两边相等」的自洽断言。
/// </summary>
internal static class EipConnectionCodecTests
{
    private const uint Session = 0x11223344;
    private const ulong Context = 0x0123456789ABCDEF;

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("eip/forward_open_golden", ForwardOpenGolden));
        tests.Add(new TestCase("eip/large_forward_open_golden", LargeForwardOpenGolden));
        tests.Add(new TestCase("eip/forward_open_parses_response", ForwardOpenParsesResponse));
        tests.Add(new TestCase("eip/forward_open_rejects_oversized_size", ForwardOpenRejectsOversizedSize));
        tests.Add(new TestCase("eip/send_unit_data_golden", SendUnitDataGolden));
        tests.Add(new TestCase("eip/unit_data_sequence_roundtrip", UnitDataSequenceRoundtrip));
        tests.Add(new TestCase("eip/port_segment_golden", PortSegmentGolden));
        tests.Add(new TestCase("eip/slot_port_segment_golden", SlotPortSegmentGolden));
    }

    /// <summary>连接路径：背板 port=1、slot=1，再经 Message Router(Class 2, Instance 1)。</summary>
    private static byte[] ConnectionPath() => CipPath.SlotPortSegment(1, CipPath.Logical(2, 1));

    private static ForwardOpenParams Parameters(uint size, bool large) => new(
        Priority: 0,
        TimeTick: 0,
        OToTConnectionId: 0,
        TToOConnectionId: 0,
        OToTSize: size,
        TToOSize: size,
        TimeoutMultiplier: 5,
        TimeoutExponent: 8,
        VendorIdOrPin: 1,
        ConnectionPath: ConnectionPath());

    // ---- 黄金帧 ----

    private static Task ForwardOpenGolden(TestContext t)
    {
        // 24B 头 + 16B SendRRData 前缀 + CIP：54 | 32B 参数 | 03（路径字数）| 11 01 20 02 24 01。
        // 参数块：00（priority|tick）05（timeout mult）00000000 00000000（CID）
        //         08（timeout exp）00000000（O→T RPI）F401（O→T size=500）
        //         08（timeout exp）00000000（T→O RPI）F401（T→O size）0100（vendor）
        //         0000 0000 0000（product/rev/reserved）。
        var frame = EipEncap.BuildForwardOpen(Session, Context, large: false, Parameters(500, large: false));

        byte[] expected =
        {
            0x6F, 0x00,             // Command = SendRRData (0x006F)
            0x38, 0x00,             // Length  = 16 + 40 = 56
            0x44, 0x33, 0x22, 0x11, // Session Handle = 0x11223344
            0x00, 0x00, 0x00, 0x00, // Status = 0
            0xEF, 0xCD, 0xAB, 0x89, 0x67, 0x45, 0x23, 0x01, // Sender Context
            0x00, 0x00, 0x00, 0x00, // Options = 0
            0x00, 0x00, 0x00, 0x00, // Interface Handle = 0
            0x0A, 0x00,             // Timeout = 10
            0x02, 0x00,             // Item Count = 2
            0x00, 0x00, 0x00, 0x00, // Null Address Item
            0xB2, 0x00, 0x28, 0x00, // Unconnected Data Item, 40 bytes
            0x54,                   // ForwardOpen
            0x00, 0x05,             // Priority/TimeTick, TimeoutMultiplier
            0x00, 0x00, 0x00, 0x00, // O→T Connection ID = 0
            0x00, 0x00, 0x00, 0x00, // T→O Connection ID = 0
            0x08,                   // Timeout Exponent（O→T）
            0x00, 0x00, 0x00, 0x00, // O→T RPI
            0xF4, 0x01,             // O→T Size = 500
            0x08,                   // Timeout Exponent（T→O）
            0x00, 0x00, 0x00, 0x00, // T→O RPI
            0xF4, 0x01,             // T→O Size = 500
            0x01, 0x00,             // Vendor ID = 1
            0x00, 0x00,             // Product Code
            0x00, 0x00,             // Major/Minor Revision
            0x00, 0x00,             // Reserved
            0x03,                   // Connection Path Size = 3 words
            0x11, 0x01,             // Port Segment: port=1, 1-byte link address (slot 1)
            0x20, 0x02, 0x24, 0x01, // Class 2, Instance 1
        };

        t.Equal(80, frame.Length, "ForwardOpen frame is 24+16+40 = 80 bytes");
        t.Equal(Hex(expected), Hex(frame), "ForwardOpen frame matches the hand-computed bytes");

        return Task.CompletedTask;
    }

    private static Task LargeForwardOpenGolden(TestContext t)
    {
        // 服务码 5B；参数块三个尺寸字段变 4B：O→T Size(4000=0x0FA0)、T→O Size、PIN。
        var frame = EipEncap.BuildForwardOpen(Session, Context, large: true, Parameters(4000, large: true));

        byte[] expected =
        {
            0x6F, 0x00,
            0x38, 0x00,             // Length 仍是 56：参数块同为 32B
            0x44, 0x33, 0x22, 0x11,
            0x00, 0x00, 0x00, 0x00,
            0xEF, 0xCD, 0xAB, 0x89, 0x67, 0x45, 0x23, 0x01,
            0x00, 0x00, 0x00, 0x00,
            0x00, 0x00, 0x00, 0x00,
            0x0A, 0x00,
            0x02, 0x00,
            0x00, 0x00, 0x00, 0x00,
            0xB2, 0x00, 0x28, 0x00,
            0x5B,                   // LargeForwardOpen
            0x00, 0x05,
            0x00, 0x00, 0x00, 0x00,
            0x00, 0x00, 0x00, 0x00,
            0x08,                   // Timeout Exponent（O→T）
            0x00, 0x00, 0x00, 0x00, // O→T RPI
            0xA0, 0x0F, 0x00, 0x00, // O→T Size = 4000
            0x08,                   // Timeout Exponent（T→O）
            0x00, 0x00, 0x00, 0x00, // T→O RPI
            0xA0, 0x0F, 0x00, 0x00, // T→O Size = 4000
            0x01, 0x00, 0x00, 0x00, // PIN = 1
            0x03,
            0x11, 0x01,
            0x20, 0x02, 0x24, 0x01,
        };

        t.Equal(80, frame.Length, "LargeForwardOpen keeps the same 32-byte parameter block");
        t.Equal(Hex(expected), Hex(frame), "LargeForwardOpen widens only the three size fields");

        return Task.CompletedTask;
    }

    // ---- 响应解析 ----

    private static Task ForwardOpenParsesResponse(TestContext t)
    {
        // 标准响应：D4 00 00 00 | O→T CID | T→O CID | O→T size | T→O size | 起始序号。
        byte[] cipStandard =
        {
            0xD4, 0x00, 0x00, 0x00,
            0x04, 0x03, 0x02, 0x01, // O→T Connection ID = 0x01020304
            0x08, 0x07, 0x06, 0x05, // T→O Connection ID = 0x05060708
            0xF4, 0x01,             // O→T Size = 500
            0xF5, 0x01,             // T→O Size = 501
            0x34, 0x12,             // Sequence = 0x1234
        };

        var standard = EipEncap.ParseForwardOpenResponse(
            EipEncap.BuildSendRRData(cipStandard, Session, Context));
        t.Equal(0x01020304u, standard.OToTConnectionId, "standard O→T connection id");
        t.Equal(0x05060708u, standard.TToOConnectionId, "standard T→O connection id");
        t.Equal(500u, standard.OToTSize, "standard O→T size");
        t.Equal(501u, standard.TToOSize, "standard T→O size");
        t.Equal((ushort)0x1234, standard.SequenceNumber, "standard starting sequence");

        // 大包响应：DB + 4B 尺寸，共 18 字节数据。
        byte[] cipLarge =
        {
            0xDB, 0x00, 0x00, 0x00,
            0x04, 0x03, 0x02, 0x01,
            0x08, 0x07, 0x06, 0x05,
            0xA0, 0x0F, 0x00, 0x00, // O→T Size = 4000
            0xA1, 0x0F, 0x00, 0x00, // T→O Size = 4001
            0x78, 0x56,             // Sequence = 0x5678
        };

        var large = EipEncap.ParseForwardOpenResponse(
            EipEncap.BuildSendRRData(cipLarge, Session, Context));
        t.Equal(4000u, large.OToTSize, "large O→T size is 4 bytes");
        t.Equal(4001u, large.TToOSize, "large T→O size is 4 bytes");
        t.Equal((ushort)0x5678, large.SequenceNumber, "large starting sequence");

        // 非零 status：统一走 CipStatus 分类，status=1 是 Protocol。
        byte[] cipBad = { 0xD4, 0x00, 0x01, 0x00 };
        var ex = t.Throws<DriverException>(
            () => EipEncap.ParseForwardOpenResponse(EipEncap.BuildSendRRData(cipBad, Session, Context)),
            "forward open failure status is raised");
        t.Equal(ErrorKind.Protocol, ex.Kind, "status 0x01 maps to a protocol error");

        // 服务码既不是 0xD4 也不是 0xDB：不能把任意响应当 ForwardOpen 回包。
        byte[] cipWrongService = { 0xCC, 0x00, 0x00, 0x00 };
        t.Throws<DriverException>(
            () => EipEncap.ParseForwardOpenResponse(
                EipEncap.BuildSendRRData(cipWrongService, Session, Context)),
            "a non-ForwardOpen reply is rejected");

        return Task.CompletedTask;
    }

    private static Task ForwardOpenRejectsOversizedSize(TestContext t)
    {
        // 标准帧的 Size 字段只有 2 字节，>65535 必须当场报地址错而不是静默截断。
        var oversized = Parameters(65536, large: false);
        var ex = t.Throws<DriverException>(
            () => EipEncap.BuildForwardOpen(Session, Context, large: false, oversized),
            "standard ForwardOpen rejects a size above 16 bits");
        t.Equal(ErrorKind.Address, ex.Kind, "oversized standard size is an address error");

        // 大包帧的硬上限是 65535。
        var tooLarge = Parameters(65536, large: true);
        t.Throws<DriverException>(
            () => EipEncap.BuildForwardOpen(Session, Context, large: true, tooLarge),
            "LargeForwardOpen rejects a size above the 65535-byte hard limit");

        return Task.CompletedTask;
    }

    // ---- SendUnitData ----

    private static Task SendUnitDataGolden(TestContext t)
    {
        byte[] cip = { 0x4C, 0x02, 0x20, 0x02 };
        var frame = EipEncap.BuildSendUnitData(Session, Context, 0x01020304u, 0x0007, cip, large: false);

        byte[] expected =
        {
            0x70, 0x00,             // Command = SendUnitData (0x0070)
            0x1A, 0x00,             // Length = 8 + 8 + 4 + 2 + 4 = 26
            0x44, 0x33, 0x22, 0x11,
            0x00, 0x00, 0x00, 0x00,
            0xEF, 0xCD, 0xAB, 0x89, 0x67, 0x45, 0x23, 0x01,
            0x00, 0x00, 0x00, 0x00,
            0x00, 0x00, 0x00, 0x00, // Interface Handle = 0
            0x00, 0x00,             // Timeout = 0（连接传输不协商）
            0x02, 0x00,             // Item Count = 2
            0xA1, 0x00, 0x04, 0x00, // Connected Address Item, 4 bytes
            0x04, 0x03, 0x02, 0x01, // O→T Connection ID = 0x01020304
            0xB1, 0x00, 0x06, 0x00, // Connected Data Item, 2+4 bytes
            0x07, 0x00,             // Sequence = 0x0007
            0x4C, 0x02, 0x20, 0x02, // CIP payload
        };

        t.Equal(50, frame.Length, "SendUnitData frame is 24+26 = 50 bytes");
        t.Equal(Hex(expected), Hex(frame), "SendUnitData frame matches the hand-computed bytes");

        // large 参数只为冻结签名保留：帧格式完全一样。
        var same = EipEncap.BuildSendUnitData(Session, Context, 0x01020304u, 0x0007, cip, large: true);
        t.Equal(Hex(frame), Hex(same), "the large flag does not change a SendUnitData frame");

        return Task.CompletedTask;
    }

    private static Task UnitDataSequenceRoundtrip(TestContext t)
    {
        var frame = EipEncap.BuildSendUnitData(
            Session, Context, 0x0A0B0C0Du, 0xBEEF, new byte[] { 0x4C, 0x02, 0x20, 0x02 });

        t.Ok(EipEncap.TryGetUnitDataSequence(frame, out var sequence), "a SendUnitData frame carries a sequence");
        t.Equal((ushort)0xBEEF, sequence, "sequence is read back little-endian");

        // SendRRData 不是连接帧：序号回读必须返回 false 而不是从任意偏移猜。
        var rr = EipEncap.BuildSendRRData(new byte[] { 0x4C, 0x02 }, Session, Context);
        t.Ok(!EipEncap.TryGetUnitDataSequence(rr, out _), "SendRRData has no unit-data sequence");

        // 数据项长度声明超过实际字节：字段不自洽，返回 false。
        var truncated = frame.AsSpan(0, frame.Length - 2).ToArray();
        t.Ok(!EipEncap.TryGetUnitDataSequence(truncated, out _), "a truncated data item is rejected");

        return Task.CompletedTask;
    }

    // ---- Port Segment ----

    private static Task PortSegmentGolden(TestContext t)
    {
        // 头字节 = (port << 4) | linkAddress 字节数；link address 紧跟在头后。
        byte[] expected = { 0x11, 0x07 };
        var segment = CipPath.PortSegment(1, new byte[] { 0x07 });
        t.Equal(Hex(expected), Hex(segment), "port 1 with a 1-byte link address");
        t.Equal((byte)1, CipPath.WordSize(segment), "two bytes are one word");

        // 扩展端口：port > 0xF 时头部 port 位为 0xF，随后 1 字节扩展端口。
        byte[] expectedExtended = { 0xF1, 0x10, 0x01, 0x00 };
        var extended = CipPath.PortSegment(0x10, new byte[] { 0x01 });
        t.Equal(Hex(expectedExtended), Hex(extended), "extended port keeps the tail word-aligned");

        // 未对齐的路径不能被当成合法 Path Size 发出去。
        var ex = t.Throws<DriverException>(
            () => CipPath.WordSize(new byte[] { 0x11 }),
            "an odd-length path cannot be expressed as a word count");
        t.Equal(ErrorKind.Protocol, ex.Kind, "odd path length is a protocol error");

        return Task.CompletedTask;
    }

    private static Task SlotPortSegmentGolden(TestContext t)
    {
        // 背板路由固定 port=1，link address 就是槽号；后接 Class/Instance 逻辑段。
        byte[] expected =
        {
            0x11, 0x07,             // port=1, 1-byte link address = slot 7
            0x20, 0x02, 0x24, 0x01, // Class 2, Instance 1
        };
        var segment = CipPath.SlotPortSegment(7, CipPath.Logical(2, 1));
        t.Equal(Hex(expected), Hex(segment), "slot routing is port 1 + one-byte slot");

        // slot=0 是本地控制器，也必须真的写出 link address 0x00。
        byte[] expectedLocal = { 0x11, 0x00 };
        t.Equal(Hex(expectedLocal), Hex(CipPath.SlotPortSegment(0)), "slot 0 is an explicit zero link address");

        // 槽号必须能放进 1 字节：256 报地址错，不截断。
        var ex = t.Throws<DriverException>(
            () => CipPath.SlotPortSegment(256),
            "a slot above 255 is rejected");
        t.Equal(ErrorKind.Address, ex.Kind, "out-of-range slot is an address error");

        return Task.CompletedTask;
    }

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
