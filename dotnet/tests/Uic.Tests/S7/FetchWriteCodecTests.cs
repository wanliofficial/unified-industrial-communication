using Uic.Codec.S7;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// Fetch/Write 报文级验收：帧字节按官方文档逐字段手算，解析再按同一份字节验证。
///
/// 为什么不用「编码一次、解码一次、两边相等」的自洽断言：那只能证明实现前后一致，
/// 证明不了它和真 PLC 说同一种语言。这里的每一串 hex 都是对着
/// NCM S7 手册 C79000-G8976-C129-06 Appendix C p.212–214 写出来的
/// （头长度、ORG field、空字段长度、DB 的字/字节双语义），
/// 编码器少一个字节或长度单位写错（字 vs 字节）都会立刻失败。
/// </summary>
internal static class FetchWriteCodecTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("fetchwrite/fetch_db_frame", FetchDbFrame));
        tests.Add(new TestCase("fetchwrite/fetch_m_frame", FetchMFrame));
        tests.Add(new TestCase("fetchwrite/fetch_i_frame", FetchIFrame));
        tests.Add(new TestCase("fetchwrite/fetch_q_frame", FetchQFrame));
        tests.Add(new TestCase("fetchwrite/write_db_frame", WriteDbFrame));
        tests.Add(new TestCase("fetchwrite/write_m_frame", WriteMFrame));
        tests.Add(new TestCase("fetchwrite/fetch_response_decodes_data", FetchResponseDecodesData));
        tests.Add(new TestCase("fetchwrite/write_ack_has_no_data", WriteAckHasNoData));
        tests.Add(new TestCase("fetchwrite/response_free_bytes_are_ignored", ResponseFreeBytesIgnored));
        tests.Add(new TestCase("fetchwrite/error_response_has_no_data", ErrorResponseHasNoData));
        tests.Add(new TestCase("fetchwrite/error_codes_describe", ErrorCodesDescribe));
        tests.Add(new TestCase("fetchwrite/db_offset_is_bytes_not_words", DbOffsetIsBytesNotWords));
        tests.Add(new TestCase("fetchwrite/db_length_is_words", DbLengthIsWords));
        tests.Add(new TestCase("fetchwrite/address_parses_areas", AddressParsesAreas));
        tests.Add(new TestCase("fetchwrite/address_rejects_timers_and_counters", AddressRejectsTimersAndCounters));
        tests.Add(new TestCase("fetchwrite/address_rejects_db0", AddressRejectsDb0));
        tests.Add(new TestCase("fetchwrite/address_rejects_bit_above_7", AddressRejectsBitAbove7));
        tests.Add(new TestCase("fetchwrite/address_rejects_unknown_area", AddressRejectsUnknownArea));
        tests.Add(new TestCase("fetchwrite/fetch_with_data_is_rejected", FetchWithDataIsRejected));
        tests.Add(new TestCase("fetchwrite/response_rejects_wrong_op_code", ResponseRejectsWrongOpCode));
        tests.Add(new TestCase("fetchwrite/response_rejects_short_data", ResponseRejectsShortData));
        tests.Add(new TestCase("fetchwrite/response_rejects_bad_system_id", ResponseRejectsBadSystemId));
        tests.Add(new TestCase("fetchwrite/expected_data_bytes_follows_area", ExpectedDataBytesFollowsArea));
    }

    // ── 黄金帧：请求 ────────────────────────────────────────────────────

    private static Task FetchDbFrame(TestContext t)
    {
        // DB1，字节偏移 0，读 4 字节 = 2 字。
        // 53 35 | 10 | 01 | 03 | 05(FETCH) | 03 | 08 | 01(DB) | 01(DB1) | 0000(DW0) | 0002(2 字) | FF | 02
        var address = FetchWriteAddress.Parse("DB1:0");
        var frame = FetchWriteFrame.BuildRequest(
            FetchWriteConstants.OpFetch, address, address.EncodeLength(4));

        t.Equal("5335100103050308010100000002FF02", Hex(frame), "FETCH DB1:0 4 bytes");
        t.Equal(16, frame.Length, "a FETCH request is exactly the 16-byte header");

        return Task.CompletedTask;
    }

    private static Task FetchMFrame(TestContext t)
    {
        // M:100，读 4 字节。M 是字节区：长度字段就是 4，不是 2。
        var address = FetchWriteAddress.Parse("M:100");
        var frame = FetchWriteFrame.BuildRequest(
            FetchWriteConstants.OpFetch, address, address.EncodeLength(4));

        t.Equal("5335100103050308020000640004FF02", Hex(frame), "FETCH M:100 4 bytes");

        return Task.CompletedTask;
    }

    private static Task FetchIFrame(TestContext t)
    {
        // I:0，读 1 字节。奇数字节在 M/I/Q 合法。
        var address = FetchWriteAddress.Parse("I:0");
        var frame = FetchWriteFrame.BuildRequest(
            FetchWriteConstants.OpFetch, address, address.EncodeLength(1));

        t.Equal("5335100103050308030000000001FF02", Hex(frame), "FETCH I:0 1 byte");

        return Task.CompletedTask;
    }

    private static Task FetchQFrame(TestContext t)
    {
        var address = FetchWriteAddress.Parse("Q:0");
        var frame = FetchWriteFrame.BuildRequest(
            FetchWriteConstants.OpFetch, address, address.EncodeLength(1));

        t.Equal("5335100103050308040000000001FF02", Hex(frame), "FETCH Q:0 1 byte");

        return Task.CompletedTask;
    }

    private static Task WriteDbFrame(TestContext t)
    {
        // DB2，字节偏移 200，写 2 字节 = 1 字，数据 AB CD。
        // 200 是偶数、2 字节是偶数，合法。
        // 线上起始地址是 **DW 字号** 100 = 0x0064，不是字节 200 = 0x00C8。
        var address = FetchWriteAddress.Parse("DB2:200");
        var data = new byte[] { 0xAB, 0xCD };
        var frame = FetchWriteFrame.BuildRequest(
            FetchWriteConstants.OpWrite, address, address.EncodeLength(data.Length), data);

        t.Equal("5335100103030308010200640001FF02ABCD", Hex(frame), "WRITE DB2:200 1 word");
        t.Equal(18, frame.Length, "a WRITE request is the header plus the data");

        return Task.CompletedTask;
    }

    private static Task WriteMFrame(TestContext t)
    {
        // M:100，写 2 字节。M 是字节区：长度字段 2。
        var address = FetchWriteAddress.Parse("M:100");
        var data = new byte[] { 0x03, 0xE8 };
        var frame = FetchWriteFrame.BuildRequest(
            FetchWriteConstants.OpWrite, address, address.EncodeLength(data.Length), data);

        t.Equal("5335100103030308020000640002FF0203E8", Hex(frame), "WRITE M:100 2 bytes");

        return Task.CompletedTask;
    }

    // ── 黄金帧：应答 ────────────────────────────────────────────────────

    private static Task FetchResponseDecodesData(TestContext t)
    {
        // 53 35 | 10 | 01 | 03 | 06(FETCH ack) | 0F | 03 | 00(err) | FF | 07 | 0000000000 | DEADBEEF
        var frame = Convert.FromHexString("5335100103060F0300FF070000000000DEADBEEF");
        var response = FetchWriteFrame.ParseResponse(frame, FetchWriteConstants.OpFetchAck, 4);

        t.Ok(response.Ok, "error code 0 means success");
        t.Equal("DEADBEEF", Hex(response.Data), "data starts at offset 16");

        return Task.CompletedTask;
    }

    private static Task WriteAckHasNoData(TestContext t)
    {
        var frame = Convert.FromHexString("5335100103040F0300FF070000000000");
        var response = FetchWriteFrame.ParseResponse(frame, FetchWriteConstants.OpWriteAck, 0);

        t.Ok(response.Ok, "write ack is a success");
        t.Equal(0, response.Data.Length, "a write ack carries no data");

        return Task.CompletedTask;
    }

    private static Task ResponseFreeBytesIgnored(TestContext t)
    {
        // 偏移 11–15 官方原文是 "free"。某些固件会填非零值，校验它们会误判成坏帧。
        var frame = Convert.FromHexString("5335100103060F0300FF07AABBCCDDEE1234");
        var response = FetchWriteFrame.ParseResponse(frame, FetchWriteConstants.OpFetchAck, 2);

        t.Ok(response.Ok, "free bytes must not affect parsing");
        t.Equal("1234", Hex(response.Data), "data still starts at offset 16");

        return Task.CompletedTask;
    }

    private static Task ErrorResponseHasNoData(TestContext t)
    {
        // 官方：数据段只在 Error no. = 0 时存在。出错帧仍是 16 字节。
        var frame = Convert.FromHexString("5335100103060F0302FF070000000000");
        var response = FetchWriteFrame.ParseResponse(frame, FetchWriteConstants.OpFetchAck, 4);

        t.Equal((byte)2, response.ErrorCode, "error code is read from offset 8");
        t.Ok(!response.Ok, "error code 2 is not success");
        t.Equal(0, response.Data.Length, "an error response carries no data even if the request asked for some");

        return Task.CompletedTask;
    }

    private static Task ErrorCodesDescribe(TestContext t)
    {
        t.Equal("ok", FetchWriteConstants.DescribeError(0), "0 is ok");
        t.Contains(FetchWriteConstants.DescribeError(2), "does not exist", "2 is a missing block");
        t.Contains(FetchWriteConstants.DescribeError(3), "too small", "3 is a block that is too small");
        t.Contains(FetchWriteConstants.DescribeError(6), "ORG ID", "6 is an invalid ORG ID");
        t.Contains(FetchWriteConstants.DescribeError(0x7F), "0x7f", "unknown codes keep the raw value");

        return Task.CompletedTask;
    }

    // ── 单位语义 ────────────────────────────────────────────────────────

    private static Task DbOffsetIsBytesNotWords(TestContext t)
    {
        // 点表里的 DB 偏移是**字节**偏移（与 s7 驱动一致）。线上字段才是 DW 字号。
        // 若把字节偏移直接写上线，DB20:100 会变成字节 200——本协议最经典的错值坑。
        var address = FetchWriteAddress.Parse("DB20:100");

        t.Equal(100, address.ByteOffset, "the address keeps the byte offset");
        t.Equal(50, address.StartField, "the wire field is the DW number (100 / 2)");

        return Task.CompletedTask;
    }

    private static Task DbLengthIsWords(TestContext t)
    {
        var db = FetchWriteAddress.Parse("DB1:0");
        var m = FetchWriteAddress.Parse("M:0");
        var i = FetchWriteAddress.Parse("I:0");
        var q = FetchWriteAddress.Parse("Q:0");

        t.Equal(2, db.EncodeLength(4), "DB length is in words (4 bytes -> 2)");
        t.Equal(4, m.EncodeLength(4), "M length is in bytes");
        t.Equal(4, i.EncodeLength(4), "I length is in bytes");
        t.Equal(4, q.EncodeLength(4), "Q length is in bytes");

        t.Ok(db.IsWordArea, "DB is a word area");
        t.Ok(!m.IsWordArea && !i.IsWordArea && !q.IsWordArea, "M/I/Q are byte areas");

        return Task.CompletedTask;
    }

    private static Task ExpectedDataBytesFollowsArea(TestContext t)
    {
        var db = FetchWriteAddress.Parse("DB1:0");
        var m = FetchWriteAddress.Parse("M:0");

        t.Equal(4, FetchWriteFrame.ExpectedDataBytes(FetchWriteConstants.OpFetch, db, 2),
            "a DB read of 2 words returns 4 bytes");
        t.Equal(4, FetchWriteFrame.ExpectedDataBytes(FetchWriteConstants.OpFetch, m, 4),
            "an M read of 4 bytes returns 4 bytes");
        t.Equal(0, FetchWriteFrame.ExpectedDataBytes(FetchWriteConstants.OpWrite, db, 2),
            "a write ack returns no data");

        return Task.CompletedTask;
    }

    // ── 地址解析与拒绝 ──────────────────────────────────────────────────

    private static Task AddressParsesAreas(TestContext t)
    {
        var db = FetchWriteAddress.Parse("DB5:12.3");
        t.Equal(FetchWriteConstants.OrgDb, db.Org, "DB maps to ORG 01");
        t.Equal(5, db.Db, "the DB number comes from the area name");
        t.Equal(12, db.ByteOffset, "the offset is a byte offset");
        t.Equal(3, db.Bit, "the bit is kept");
        t.Equal("DB5:12.3", db.Describe(), "Describe round-trips the text");

        // 大小写不敏感：现场既有写 DB1 的，也有写 db1 的。
        t.Equal(FetchWriteConstants.OrgDb, FetchWriteAddress.Parse("db1:0").Org, "lowercase db works");
        t.Equal(FetchWriteConstants.OrgM, FetchWriteAddress.Parse("m:0").Org, "lowercase m works");

        t.Equal(FetchWriteConstants.OrgM, FetchWriteAddress.Parse("M:0").Org, "M maps to ORG 02");
        t.Equal(FetchWriteConstants.OrgI, FetchWriteAddress.Parse("I:1").Org, "I maps to ORG 03");
        t.Equal(FetchWriteConstants.OrgQ, FetchWriteAddress.Parse("Q:0").Org, "Q maps to ORG 04");

        return Task.CompletedTask;
    }

    private static Task AddressRejectsTimersAndCounters(TestContext t)
    {
        // 官方 16 字节头 Parameter Values 表只列 ORG 01–04。T/C 的编码未确认，不猜。
        var timer = t.Throws<DriverException>(() => FetchWriteAddress.Parse("T:0"), "T is rejected");
        t.Contains(timer.Message, "not defined", "the message says the ORG ID is not defined");
        // 必须归到 Address（配置错 → DataTypeError），不能是 Unsupported：
        // 后者按 QualityMap 会变成设备异常参与熔断，把点表问题报成 PLC 问题。
        t.Equal(ErrorKind.Address, timer.Kind, "a rejected area is an address error");

        var counter = t.Throws<DriverException>(() => FetchWriteAddress.Parse("C:0"), "C is rejected");
        t.Contains(counter.Message, "not defined", "the message says the ORG ID is not defined");

        return Task.CompletedTask;
    }

    private static Task AddressRejectsDb0(TestContext t)
    {
        // 官方 p.214：DBNR permitted range 1...255。0 不是数据块。
        var ex = t.Throws<DriverException>(() => FetchWriteAddress.Parse("DB0:0"), "DB0 is rejected");
        t.Contains(ex.Message, "db1..db255", "the message names the legal range");

        t.Throws<DriverException>(() => FetchWriteAddress.Parse("DB256:0"), "DB256 is rejected");

        return Task.CompletedTask;
    }

    private static Task AddressRejectsBitAbove7(TestContext t)
    {
        // AddressText 允许位号到 15（Modbus 的 16 位字），但 S7 的字节只有 8 位。
        var ex = t.Throws<DriverException>(() => FetchWriteAddress.Parse("M:0.8"), "bit 8 is rejected");
        t.Contains(ex.Message, "0..7", "the message names the legal range");

        return Task.CompletedTask;
    }

    private static Task AddressRejectsUnknownArea(TestContext t)
    {
        var ex = t.Throws<DriverException>(() => FetchWriteAddress.Parse("X:0"), "X is rejected");
        t.Contains(ex.Message, "expected db<N>, m, i, q", "the message lists the legal areas");

        return Task.CompletedTask;
    }

    // ── 组帧/收帧的防御 ─────────────────────────────────────────────────

    private static Task FetchWithDataIsRejected(TestContext t)
    {
        var address = FetchWriteAddress.Parse("M:0");
        var ex = t.Throws<DriverException>(
            () => FetchWriteFrame.BuildRequest(
                FetchWriteConstants.OpFetch, address, 1, new byte[] { 0x01 }),
            "a FETCH request must not carry data");

        t.Contains(ex.Message, "no data section", "the message explains why");

        return Task.CompletedTask;
    }

    private static Task ResponseRejectsWrongOpCode(TestContext t)
    {
        // 请求与应答必须严格配对：帧里没有序号，操作码是唯一的配对依据。
        var frame = Convert.FromHexString("5335100103060F0300FF070000000000");
        var ex = t.Throws<DriverException>(
            () => FetchWriteFrame.ParseResponse(frame, FetchWriteConstants.OpWriteAck, 0),
            "a FETCH ack is not a WRITE ack");

        t.Contains(ex.Message, "strictly paired", "the message explains the pairing rule");

        return Task.CompletedTask;
    }

    private static Task ResponseRejectsShortData(TestContext t)
    {
        // 应答数据段长度必须从已发请求推导；短了就是粘帧/截断，不能当成功。
        var frame = Convert.FromHexString("5335100103060F0300FF070000000000DEAD");
        var ex = t.Throws<DriverException>(
            () => FetchWriteFrame.ParseResponse(frame, FetchWriteConstants.OpFetchAck, 4),
            "2 data bytes cannot satisfy a 4-byte request");

        t.Contains(ex.Message, "asked for 4", "the message names the expected length");

        return Task.CompletedTask;
    }

    private static Task ResponseRejectsBadSystemId(TestContext t)
    {
        var frame = Convert.FromHexString("5336100103060F0300FF070000000000");
        var ex = t.Throws<DriverException>(
            () => FetchWriteFrame.ParseResponse(frame, FetchWriteConstants.OpFetchAck, 0),
            "a frame that does not start with S5 is rejected");

        t.Contains(ex.Message, "S5", "the message names the system id");

        return Task.CompletedTask;
    }

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
