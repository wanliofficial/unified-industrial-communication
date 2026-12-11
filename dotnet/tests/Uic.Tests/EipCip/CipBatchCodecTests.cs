using Uic.Codec.EipCip;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// Wave 2 批量打包 / 分片 / 位寻址黄金帧：MultipleService(0x0A) 的长度前缀与逐项 status、
/// Fragmented 读写的 offset 口径、ReadModifyWrite(0x4E) 的双掩码、0x55 属性列表、
/// 以及符号路径的 `.` 分段与 `Tag.0` 位段。
/// </summary>
internal static class CipBatchCodecTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("eip/multiple_service_golden", MultipleServiceGolden));
        tests.Add(new TestCase("eip/multiple_service_parses_each_status", MultipleServiceParsesEachStatus));
        tests.Add(new TestCase("eip/multiple_service_rejects_truncated", MultipleServiceRejectsTruncated));
        tests.Add(new TestCase("eip/read_tag_fragmented_golden", ReadTagFragmentedGolden));
        tests.Add(new TestCase("eip/write_tag_fragmented_golden", WriteTagFragmentedGolden));
        tests.Add(new TestCase("eip/masked_write_golden", MaskedWriteGolden));
        tests.Add(new TestCase("eip/get_instance_attribute_list_golden", GetInstanceAttributeListGolden));
        tests.Add(new TestCase("eip/symbolic_bit_segment", SymbolicBitSegment));
        tests.Add(new TestCase("eip/symbolic_mnemonic_bit_stays_symbol", SymbolicMnemonicBitStaysSymbol));
    }

    // ---- MultipleService ----

    private static Task MultipleServiceGolden(TestContext t)
    {
        // 内嵌两条 ReadTag："A"(1 elem) 与 "B"(2 elem)，各自 8 字节。
        // 外层：0A + pathSize(0) + count(2) + [byteCount(2) + 完整内嵌请求] × 2。
        var a = CipMessage.BuildReadTag(Target("A"), 1);
        var b = CipMessage.BuildReadTag(Target("B"), 2);
        var cip = CipMessage.BuildMultipleService(new[] { (ReadOnlyMemory<byte>)a, b });

        byte[] expected =
        {
            0x0A,                   // MultipleService
            0x00,                   // 外层无请求路径
            0x02, 0x00,             // service count = 2
            0x08, 0x00,             // 第 1 项 8 字节
            0x4C, 0x02, 0x91, 0x01, 0x41, 0x00, 0x01, 0x00, // ReadTag "A", 1 elem
            0x08, 0x00,             // 第 2 项 8 字节
            0x4C, 0x02, 0x91, 0x01, 0x42, 0x00, 0x02, 0x00, // ReadTag "B", 2 elem
        };

        t.Equal(24, cip.Length, "two 8-byte embedded reads plus 8 bytes of framing");
        t.Equal(Hex(expected), Hex(cip), "MultipleService packs each embedded request with its byte count");

        var ex = t.Throws<DriverException>(
            () => CipMessage.BuildMultipleService(null!),
            "a null embedded list is rejected");
        t.Equal(ErrorKind.Address, ex.Kind, "null list is an address error");

        return Task.CompletedTask;
    }

    private static Task MultipleServiceParsesEachStatus(TestContext t)
    {
        // 第 1 项失败(0x04, 0 字节)，第 2 项成功(DINT=42, 6 字节)。
        // 首项失败绝不能中断后续解析，否则批量读会丢掉整批好点位。
        byte[] data =
        {
            0x02, 0x00,             // count = 2
            0x04, 0x00,             // item 0 status = path segment error
            0x00, 0x00,             // item 0 byte count = 0
            0x00, 0x00,             // item 1 status = 0
            0x06, 0x00,             // item 1 byte count = 6
            0xC4, 0x00, 0x2A, 0x00, 0x00, 0x00, // DINT 42
        };

        var replies = CipMessage.ParseMultipleServiceReply(data);
        t.Equal(2, replies.Count, "both embedded replies are returned");
        t.Equal((ushort)0x04, replies[0].Status, "first item keeps its own status");
        t.Equal(0, replies[0].Data.Length, "failed item carries no data");
        t.Equal((ushort)0x00, replies[1].Status, "second item is still parsed after a failure");
        t.Equal((ushort)0xC4, BitConverter.ToUInt16(replies[1].Data.Span[0..2]), "second item type code");
        t.Equal(42, BitConverter.ToInt32(replies[1].Data.Span[2..6]), "second item value");

        return Task.CompletedTask;
    }

    private static Task MultipleServiceRejectsTruncated(TestContext t)
    {
        // 声明 count=1、byteCount=8，但数据区一个字节都没有：必须当场拒绝。
        byte[] truncated = { 0x01, 0x00, 0x00, 0x00, 0x08, 0x00 };
        var ex = t.Throws<DriverException>(
            () => CipMessage.ParseMultipleServiceReply(truncated),
            "an embedded reply shorter than its declared byte count is rejected");
        t.Equal(ErrorKind.Protocol, ex.Kind, "truncated batch reply is a protocol error");

        // 连 2 字节 count 都不够。
        t.Throws<DriverException>(
            () => CipMessage.ParseMultipleServiceReply(new byte[] { 0x01 }),
            "a reply shorter than the service count is rejected");

        return Task.CompletedTask;
    }

    // ---- Fragmented ----

    private static Task ReadTagFragmentedGolden(TestContext t)
    {
        // 0x52：service + pathSize + path + byteOffset(UDINT) + elements(UINT)。
        var cip = CipMessage.BuildReadTagFragmented(Target("A"), elements: 250, byteOffset: 500);

        byte[] expected =
        {
            0x52, 0x02,
            0x91, 0x01, 0x41, 0x00,
            0xF4, 0x01, 0x00, 0x00, // byte offset = 500
            0xFA, 0x00,             // elements = 250
        };

        t.Equal(Hex(expected), Hex(cip), "ReadTagFragmented carries byte offset before element count");

        return Task.CompletedTask;
    }

    private static Task WriteTagFragmentedGolden(TestContext t)
    {
        // 0x53：service + pathSize + path + type(UINT) + elements(UINT) + byteOffset(UDINT) + values。
        var values = new byte[]
        {
            0x0A, 0x00, 0x00, 0x00, // 10
            0x0B, 0x00, 0x00, 0x00, // 11
        };
        var cip = CipMessage.BuildWriteTagFragmented(
            Target("A"), DataType.Int, byteOffset: 4, values, elements: 2);

        byte[] expected =
        {
            0x53, 0x02,
            0x91, 0x01, 0x41, 0x00,
            0xC4, 0x00,             // DINT
            0x02, 0x00,             // elements = 2
            0x04, 0x00, 0x00, 0x00, // byte offset = 4
            0x0A, 0x00, 0x00, 0x00,
            0x0B, 0x00, 0x00, 0x00,
        };

        t.Equal(Hex(expected), Hex(cip), "WriteTagFragmented carries type/elements/offset before values");

        return Task.CompletedTask;
    }

    // ---- Masked write ----

    private static Task MaskedWriteGolden(TestContext t)
    {
        // 0x4E：service + pathSize + path + AND mask + OR mask（掩码宽度由类型决定）。
        byte[] andMask = { 0xFE, 0xFF, 0xFF, 0xFF };
        byte[] orMask = { 0x01, 0x00, 0x00, 0x00 };
        var cip = CipMessage.BuildMaskedWrite(Target("A"), DataType.Int, andMask, orMask);

        byte[] expected =
        {
            0x4E, 0x02,
            0x91, 0x01, 0x41, 0x00,
            0xFE, 0xFF, 0xFF, 0xFF, // AND mask（清 bit0）
            0x01, 0x00, 0x00, 0x00, // OR mask（置 bit0）
        };

        t.Equal(Hex(expected), Hex(cip), "MaskedWrite appends the AND mask then the OR mask");

        // 掩码宽度必须等于类型宽度：用 2 字节掩码写 DINT 会写错量级。
        var ex = t.Throws<DriverException>(
            () => CipMessage.BuildMaskedWrite(Target("A"), DataType.Int, new byte[2], new byte[2]),
            "a mask narrower than the target type is rejected");
        t.Equal(ErrorKind.Address, ex.Kind, "mask width mismatch is an address error");

        return Task.CompletedTask;
    }

    // ---- 0x55 ----

    private static Task GetInstanceAttributeListGolden(TestContext t)
    {
        var cip = CipMessage.BuildGetInstanceAttributeList(0x6B, 1, new ushort[] { 1, 2, 10 });

        byte[] expected =
        {
            0x55, 0x02,
            0x20, 0x6B,             // Class 0x6B
            0x24, 0x01,             // Instance 1
            0x03, 0x00,             // attribute count = 3
            0x01, 0x00, 0x02, 0x00, 0x0A, 0x00,
        };

        t.Equal(Hex(expected), Hex(cip), "GetInstanceAttributeList lists attributes as little-endian UINTs");

        return Task.CompletedTask;
    }

    // ---- 符号路径 ----

    private static Task SymbolicBitSegment(TestContext t)
    {
        // "Tag.0" → 数据段 "Tag"（3 字节，补 0 对齐）+ 位段 00 00。
        byte[] expected =
        {
            0x91, 0x03, 0x54, 0x61, 0x67, 0x00, // "Tag"
            0x00, 0x00,                         // BitSegment, bit 0
        };
        t.Equal(Hex(expected), Hex(CipPath.Symbolic("Tag.0")), "a trailing number becomes a bit segment");

        byte[] expected32 =
        {
            0x91, 0x03, 0x54, 0x61, 0x67, 0x00,
            0x00, 0x20, // bit 32
        };
        t.Equal(Hex(expected32), Hex(CipPath.Symbolic("Tag.32")), "bit index is a full byte, not just 0..31");

        // 位号必须放得进 1 字节：256 报 Address，不静默截断成 0。
        var ex = t.Throws<DriverException>(
            () => CipPath.Symbolic("Tag.256"),
            "a bit index above 255 is rejected");
        t.Equal(ErrorKind.Address, ex.Kind, "out-of-range bit index is an address error");

        return Task.CompletedTask;
    }

    private static Task SymbolicMnemonicBitStaysSymbol(TestContext t)
    {
        // "Tag.DN" 是助记位名，不是数字位号：必须走普通 ANSI 数据段。
        byte[] expected =
        {
            0x91, 0x03, 0x54, 0x61, 0x67, 0x00, // "Tag"
            0x91, 0x02, 0x44, 0x4E,             // "DN"
        };
        t.Equal(Hex(expected), Hex(CipPath.Symbolic("Tag.DN")), "a mnemonic suffix is not a bit segment");

        // 多段符号路径每段各自奇数长补零。
        byte[] expectedNested =
        {
            0x91, 0x06, 0x4D, 0x6F, 0x74, 0x6F, 0x72, 0x31, // "Motor1"
            0x91, 0x03, 0x52, 0x75, 0x6E, 0x00,             // "Run"
        };
        t.Equal(Hex(expectedNested), Hex(CipPath.Symbolic("Motor1.Run")), "dot segments are independent data segments");

        return Task.CompletedTask;
    }

    private static EipTarget Target(string tag)
        => EipAddress.TryParse(null, tag, out var target, out var error)
            ? target
            : throw new InvalidOperationException($"{tag}: {error}");

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
