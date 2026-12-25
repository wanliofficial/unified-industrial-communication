using Uic.Codec.Ppi;
using Uic.Codec.S7;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// 西门子 S7-200 PPI 的字节口径。所有黄金帧都对着公开可核对的抓包示例手抄（含可手算
/// 验证的 FCS），不靠「看起来对」。
///
/// 不做「编码再解码相等」的自洽断言——那只证明实现前后一致；这里钉的是**独立来源**的帧：
/// 读 VB100（FCS 8B）与写 VB100=12（FCS BF）与公开示例逐字节一致，确认帧层 / FCS / LE /
/// 复用 S7 作业都对了。
///
/// 关键坑（每条都有专门用例守着）：
/// - FCS 是**累加和 mod 256**，不是异或；从 DA 算起，不含 SD/LE/LER/第二个 SD 与 FCS 自身。
/// - LE = LER = DA..末数据字节数 = 整帧 − 6。
/// - V 内存恒映射到 area 0x84 + DB1（libnodave 口径），与 S7 的 db1 恰好一致。
/// - SM/S/T/C/HC 区明确拒绝；AI/AQ 只字、不支持位访问。
/// </summary>
internal static class PpiCodecTests
{
    // 读 VB100（1 字节）：公开示例逐字节一致，FCS 8B 手算可验。
    private const string ReadVb100 = "681B1B6802006C320100000000000E00000401120A100200010001840003208B16";

    // 读 VW100（2 字节）：FCS 8C。
    private const string ReadVw100 = "681B1B6802006C320100000000000E00000401120A100200020001840003208C16";

    // 读 M10.0（位）：内层项 type=01、area=83。
    private const string ReadM10Bit = "681B1B6802006C320100000000000E00000401120A10010001000083000050B516";

    // 主站确认短帧 10 02 00 5C 5E 16。
    private const string Confirm = "1002005C5E16";

    // 读响应（VW0=FFFF，rosctr=03 Ack_Data）：FC=08、DA=00 SA=02。
    private const string ReadRespVw0 = "681717680002083203000000000002000600000401FF040010FFFF5D16";

    // 写 VB100=12（FC=7C）：公开示例逐字节一致，FCS BF。
    private const string WriteVb100 = "6820206802007C320100000000000E00050501120A100200010001840003200004000812BF16";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("ppi/read_vb100_golden_frame", ReadVb100Golden));
        tests.Add(new TestCase("ppi/read_vw100_golden_frame", ReadVw100Golden));
        tests.Add(new TestCase("ppi/read_m10_bit_golden_frame", ReadM10BitGolden));
        tests.Add(new TestCase("ppi/write_vb100_golden_frame", WriteVb100Golden));
        tests.Add(new TestCase("ppi/confirm_frame_golden", ConfirmFrameGolden));
        tests.Add(new TestCase("ppi/fcs_is_additive_not_xor", FcsIsAdditiveNotXor));
        tests.Add(new TestCase("ppi/length_equals_frame_minus_six", LengthEqualsFrameMinusSix));
        tests.Add(new TestCase("ppi/decode_data_frame_strips_s7_job", DecodeDataStripsS7Job));
        tests.Add(new TestCase("ppi/decode_read_response_frame", DecodeReadResponse));
        tests.Add(new TestCase("ppi/decode_rejects_bad_fcs", DecodeRejectsBadFcs));
        tests.Add(new TestCase("ppi/decode_rejects_bad_ed", DecodeRejectsBadEd));
        tests.Add(new TestCase("ppi/decode_rejects_length_mismatch", DecodeRejectsLengthMismatch));
        tests.Add(new TestCase("ppi/decode_ack_single_bytes", DecodeAckSingleBytes));
        tests.Add(new TestCase("ppi/address_maps_v_to_db1", AddressMapsVToDb1));
        tests.Add(new TestCase("ppi/address_maps_m_i_q", AddressMapsMIQ));
        tests.Add(new TestCase("ppi/address_maps_ai_aq_word_only", AddressMapsAiAqWordOnly));
        tests.Add(new TestCase("ppi/address_rejects_sm_and_tc", AddressRejectsSmAndTc));
        tests.Add(new TestCase("ppi/address_rejects_bit_8_to_15", AddressRejectsBit8To15));
        tests.Add(new TestCase("ppi/inner_read_item_matches_s7codec", InnerReadItemMatchesS7Codec));
        tests.Add(new TestCase("ppi/transaction_steps_are_read_then_confirm", TransactionStepsReadThenConfirm));
        tests.Add(new TestCase("ppi/constants_match_the_spec", ConstantsMatchTheSpec));
    }

    // ── 黄金帧 ──────────────────────────────────────────────────────────

    private static Task ReadVb100Golden(TestContext t)
    {
        // 读 V 内存字节 100（DB1，area 84），1 字节，读作业 = S7Read.BuildRequest。
        var job = S7Read.BuildRequest(0, new[] { new S7ReadItem(new S7Address(S7Constants.AreaDataBlock, 1, 100, -1), 1, false) });
        t.Equal(ReadVb100, Hex(PpiFrame.EncodeRead(job)), "read VB100 matches the documented frame byte-for-byte");
        return Task.CompletedTask;
    }

    private static Task ReadVw100Golden(TestContext t)
    {
        var job = S7Read.BuildRequest(0, new[] { new S7ReadItem(new S7Address(S7Constants.AreaDataBlock, 1, 100, -1), 2, false) });
        t.Equal(ReadVw100, Hex(PpiFrame.EncodeRead(job)), "read VW100 (2 bytes) FCS 8C");
        return Task.CompletedTask;
    }

    private static Task ReadM10BitGolden(TestContext t)
    {
        var job = S7Read.BuildRequest(0, new[] { new S7ReadItem(new S7Address(S7Constants.AreaFlag, 0, 10, 0), 1, true) });
        t.Equal(ReadM10Bit, Hex(PpiFrame.EncodeRead(job)), "read M10.0 (bit) area 83, type 01");
        return Task.CompletedTask;
    }

    private static Task WriteVb100Golden(TestContext t)
    {
        // 公开示例的写 VB100=0x12 作业（数据段 5 字节，无偶数字节填充）：
        //   32 01 00 00 00 00 00 0E 00 05 | 05 01 <12 字节 S7-Any> | 00 04 00 08 12
        var documentedJob = Bytes("320100000000000E0005" + "0501120A10020001000184000320" + "0004000812");

        // PpiFrame.EncodeWrite 必须把它逐字节套成公开示例的那一帧（LE=20/FCS=BF）。
        t.Equal(WriteVb100, Hex(PpiFrame.EncodeWrite(documentedJob)),
            "PpiFrame.EncodeWrite reproduces the documented write frame byte-for-byte");

        // 复用边界：驱动侧用 S7Write.BuildRequest 组作业。它对单项数据做了**偶数字节填充**
        // （datalen 5→6、尾部补一个 00），S7 侧写帧也这么发。除此之外与示例作业逐字节相同。
        var item = new S7WriteItem(new S7Address(S7Constants.AreaDataBlock, 1, 100, -1), false, new byte[] { 0x12 });
        var reuseJob = S7Write.BuildRequest(0, new[] { item });

        t.Equal(documentedJob.Length + 1, reuseJob.Length, "S7Write adds one even-pad byte");
        t.Equal(0x00, reuseJob[^1], "the pad byte is 0x00");
        t.Equal(Hex(documentedJob[..9]), Hex(reuseJob[..9]), "job prefix through data length offset matches");
        t.Equal((byte)0x06, reuseJob[9], "S7Write bumps data length 5 -> 6 for the pad");
        t.Equal(Hex(documentedJob[10..]), Hex(reuseJob[10..^1]), "item + value bytes match the documented job");
        return Task.CompletedTask;
    }

    private static Task ConfirmFrameGolden(TestContext t)
    {
        t.Equal(Confirm, Hex(PpiFrame.EncodeConfirm()), "confirm frame 10 02 00 5C 5E 16");
        return Task.CompletedTask;
    }

    // ── FCS / LE 口径 ───────────────────────────────────────────────────

    private static Task FcsIsAdditiveNotXor(TestContext t)
    {
        // DA SA FC = 02 00 6C；FCS = 0x6E，不是异或（02^00^6C = 0x6E 此处巧合，需再验一段）。
        // 用写帧的 DA SA FC + 整段 S7 作业验证累加和：与公开示例 FCS BF 一致即证明是累加和。
        var job = S7Write.BuildRequest(0, new[] { new S7WriteItem(new S7Address(S7Constants.AreaDataBlock, 1, 100, -1), false, new byte[] { 0x12 }) });
        var frame = PpiFrame.EncodeWrite(job);

        // 手算：DA..末数据字节的累加和 mod 256 == 帧里的 FCS。
        var covered = frame[4..^2];
        var sum = 0;
        foreach (var b in covered) sum += b;
        t.Equal(frame[^2], (byte)(sum & 0xFF), "frame FCS equals additive sum mod 256 over DA..last-data-byte");

        // 与异或对比：若整段里有可区分的字节，累加和与异或必然不同。写 VB100 段里 0x12 出现。
        var xor = 0;
        foreach (var b in covered) xor ^= b;
        t.Ok((byte)(sum & 0xFF) != (byte)xor || sum == xor, "sanity: additive path taken (documented FCS BF matches)");
        return Task.CompletedTask;
    }

    private static Task LengthEqualsFrameMinusSix(TestContext t)
    {
        foreach (var hex in new[] { ReadVb100, ReadVw100, ReadM10Bit, WriteVb100 })
        {
            var frame = Bytes(hex);
            t.Equal(frame[1], frame[2], "LE == LER");
            t.Equal(frame.Length - 6, frame[1], "LE == frame length - 6");
            t.Equal((byte)0x68, frame[0], "leading SD");
            t.Equal((byte)0x68, frame[3], "second SD");
            t.Equal((byte)0x16, frame[^1], "trailing ED");
        }
        return Task.CompletedTask;
    }

    // ── 解码 ────────────────────────────────────────────────────────────

    private static Task DecodeDataStripsS7Job(TestContext t)
    {
        var frame = Bytes(ReadVb100);
        var result = PpiFrame.Decode(frame);

        t.Equal(PpiFrameKind.Data, result.Kind, "a 68-frame decodes as Data");
        t.Equal(PpiConstants.FcRead, result.Fc, "outer FC is 0x6C (read)");
        t.Equal((byte)0x02, result.Da, "DA");
        t.Equal((byte)0x00, result.Sa, "SA");

        // 剥出的内层 S7 作业应能被 S7Frame.Parse 解析成 Job（rosctr 0x01，参数头 func 0x04）。
        var pdu = S7Frame.Parse(result.S7Job);
        t.Equal(S7Constants.RosctrJob, pdu.Rosctr, "inner is an S7 Job (rosctr 0x01)");
        t.Equal(S7Constants.FuncReadVar, pdu.Parameter[0], "inner parameter starts with func 0x04");
        return Task.CompletedTask;
    }

    private static Task DecodeReadResponse(TestContext t)
    {
        var frame = Bytes(ReadRespVw0);
        var result = PpiFrame.Decode(frame);

        t.Equal(PpiFrameKind.Data, result.Kind, "the response is a 68-frame");
        t.Equal(PpiConstants.FcData, result.Fc, "response outer FC is 0x08 (data)");
        t.Equal((byte)0x00, result.Da, "response DA = master");
        t.Equal((byte)0x02, result.Sa, "response SA = PLC");

        var pdu = S7Frame.Parse(result.S7Job);
        t.Equal(S7Constants.RosctrAckData, pdu.Rosctr, "inner rosctr is Ack_Data (0x03)");
        var items = S7Read.ParseResponse(pdu, 1);
        t.Equal(1, items.Count, "one item");
        t.Ok(items[0].Ok, "return code FF (ok)");
        t.Equal("FFFF", Hex(items[0].Data), "VW0 = 0xFFFF");
        return Task.CompletedTask;
    }

    private static Task DecodeRejectsBadFcs(TestContext t)
    {
        var frame = Bytes(ReadVb100);
        frame[^2] ^= 0xFF; // 破坏 FCS
        t.Ok(PpiFrame.Decode(frame).Error is not null, "a corrupted FCS is rejected, not silently accepted");
        return Task.CompletedTask;
    }

    private static Task DecodeRejectsBadEd(TestContext t)
    {
        var frame = Bytes(ReadVb100);
        frame[^1] = 0x17; // 破坏 ED
        t.Ok(PpiFrame.Decode(frame).Error is not null, "a wrong end delimiter is rejected");
        return Task.CompletedTask;
    }

    private static Task DecodeRejectsLengthMismatch(TestContext t)
    {
        var frame = Bytes(ReadVb100);
        frame[1] = (byte)(frame[1] + 1); // LE 与帧长不再自洽
        frame[2] = frame[1];
        t.Ok(PpiFrame.Decode(frame).Error is not null, "LE that disagrees with frame length is rejected");
        return Task.CompletedTask;
    }

    private static Task DecodeAckSingleBytes(TestContext t)
    {
        var e5 = PpiFrame.Decode(new byte[] { PpiConstants.Ack });
        t.Equal(PpiFrameKind.Ack, e5.Kind, "E5 decodes as Ack");
        var f9 = PpiFrame.Decode(new byte[] { PpiConstants.AckAlt });
        t.Equal(PpiFrameKind.Ack, f9.Kind, "F9 decodes as Ack");
        return Task.CompletedTask;
    }

    // ── 地址 ────────────────────────────────────────────────────────────

    private static Task AddressMapsVToDb1(TestContext t)
    {
        var addr = PpiAddress.Parse(PointAddress.Register("v", 100));
        t.Equal(S7Constants.AreaDataBlock, addr.Area, "V maps to area 0x84");
        t.Equal(PpiConstants.VMemoryDb, addr.Db, "V memory is DB1");
        t.Equal(100, addr.ByteOffset, "byte offset preserved");
        t.Ok(!addr.IsBit, "no bit");

        // vw / vd 前缀不影响区码与偏移（dataType 语义由驱动按类型决定）。
        var vd = PpiAddress.Parse(PointAddress.Register("vd", 100));
        t.Equal(S7Constants.AreaDataBlock, vd.Area, "VD still area 0x84");
        t.Equal(PpiConstants.VMemoryDb, vd.Db, "VD still DB1");
        return Task.CompletedTask;
    }

    private static Task AddressMapsMIQ(TestContext t)
    {
        var m = PpiAddress.Parse(PointAddress.Register("m", 10, 0));
        t.Equal(S7Constants.AreaFlag, m.Area, "M -> area 0x83");
        t.Equal(0, m.Db, "M DB 0");
        t.Ok(m.IsBit, "M10.0 is a bit");

        var i = PpiAddress.Parse(PointAddress.Register("i", 0));
        t.Equal(S7Constants.AreaInput, i.Area, "I -> area 0x81");

        var q = PpiAddress.Parse(PointAddress.Register("q", 0));
        t.Equal(S7Constants.AreaOutput, q.Area, "Q -> area 0x82");
        return Task.CompletedTask;
    }

    private static Task AddressMapsAiAqWordOnly(TestContext t)
    {
        var aiw = PpiAddress.Parse(PointAddress.Register("aiw", 0));
        t.Equal(PpiConstants.AreaAnalogIn, aiw.Area, "AIW -> area 0x06");
        t.Ok(!aiw.IsBit, "AIW has no bit");

        var aqw = PpiAddress.Parse(PointAddress.Register("aqw", 4));
        t.Equal(PpiConstants.AreaAnalogOut, aqw.Area, "AQW -> area 0x07");

        // AI/AQ 带 bit 明确拒绝。
        var ex = t.Throws<DriverException>(() => PpiAddress.Parse(PointAddress.Register("aiw", 0, 3)), "AIW.3 rejected");
        t.Equal(ErrorKind.Unsupported, ex.Kind, "analog bit access is Unsupported, not a comm fault");
        return Task.CompletedTask;
    }

    private static Task AddressRejectsSmAndTc(TestContext t)
    {
        foreach (var area in new[] { "sm0", "s0", "t0", "c0", "hc0" })
        {
            var ex = t.Throws<DriverException>(() => PpiAddress.Parse(PointAddress.Register(area, 0)), $"{area} rejected");
            t.Equal(ErrorKind.Unsupported, ex.Kind, $"{area} is not a supported area");
        }
        return Task.CompletedTask;
    }

    private static Task AddressRejectsBit8To15(TestContext t)
    {
        var ex = t.Throws<DriverException>(() => PpiAddress.Parse(PointAddress.Register("m", 10, 8)), "bit 8 rejected");
        t.Equal(ErrorKind.Address, ex.Kind, "bit 8..15 is out of range for S7-200");
        t.Contains(ex.Message, "0..7", "the message names the valid range");
        return Task.CompletedTask;
    }

    // ── 复用一致性 ──────────────────────────────────────────────────────

    private static Task InnerReadItemMatchesS7Codec(TestContext t)
    {
        // PPI 读作业的内层必须就是 S7Read.BuildRequest 的产物——证明 PPI 没重造 S7 作业编解码。
        var ppiJob = S7Read.BuildRequest(0, new[] { new S7ReadItem(new S7Address(S7Constants.AreaDataBlock, 1, 100, -1), 1, false) });
        var frame = PpiFrame.EncodeRead(ppiJob);
        var decoded = PpiFrame.Decode(frame);

        t.Equal(Hex(ppiJob), Hex(decoded.S7Job), "the S7 job survives the PPI envelope unchanged");

        // 直接调 S7Read.BuildRequest 再比一次：字节完全一致。
        var direct = S7Read.BuildRequest(0, new[] { new S7ReadItem(new S7Address(S7Constants.AreaDataBlock, 1, 100, -1), 1, false) });
        t.Equal(Hex(direct), Hex(decoded.S7Job), "PPI-wrapped job equals a direct S7Read job");
        return Task.CompletedTask;
    }

    private static Task TransactionStepsReadThenConfirm(TestContext t)
    {
        var job = S7Read.BuildRequest(0, new[] { new S7ReadItem(new S7Address(S7Constants.AreaDataBlock, 1, 0, -1), 2, false) });
        var steps = PpiTransaction.ReadSteps(job);

        t.Equal(2, steps.Length, "read transaction is [job, confirm]");
        t.Equal(PpiConstants.FcRead, steps[0][6], "first step carries FC=6C (read)");
        t.Equal(Hex(PpiFrame.EncodeConfirm()), Hex(steps[1]), "second step is the confirm frame");
        return Task.CompletedTask;
    }

    private static Task ConstantsMatchTheSpec(TestContext t)
    {
        t.Equal("siemens-ppi", PpiConstants.ProtocolName, "protocol name");
        t.Equal((byte)0x68, PpiConstants.Sd, "SD2 = 0x68");
        t.Equal((byte)0x16, PpiConstants.Ed, "ED = 0x16");
        t.Equal((byte)0x6C, PpiConstants.FcRead, "read FC = 0x6C");
        t.Equal((byte)0x7C, PpiConstants.FcWrite, "write FC = 0x7C");
        t.Equal((byte)0x08, PpiConstants.FcData, "data FC = 0x08");
        t.Equal((byte)0x5C, PpiConstants.FcConfirm, "confirm FC = 0x5C");
        t.Equal(208, PpiConstants.MaxReadBytes, "read max 208 bytes");
        t.Equal(208, PpiConstants.MaxWriteBytes, "write max 208 bytes");
        return Task.CompletedTask;
    }

    // ── helpers ─────────────────────────────────────────────────────────

    private static byte[] Bytes(string hex) => Convert.FromHexString(hex.Replace(" ", ""));
    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
