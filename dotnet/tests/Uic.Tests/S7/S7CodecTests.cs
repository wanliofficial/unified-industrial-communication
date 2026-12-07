using Uic.Codec.S7;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// S7 报文级验收：帧字节按抓包格式手算，解析再按同一份字节验证。
///
/// 为什么不用「编码一次、解码一次、两边相等」的自洽断言：那只能证明实现前后一致，
/// 证明不了它和真 PLC 说同一种语言。这里的每一串 hex 都是对着协议格式逐字段写出来的
/// （TPKT 长度、COTP 参数、S7 头里 param/data 的长度、S7-Any 的位偏移），
/// 编码器少一个字节或长度单位写错（位 vs 字节）都会立刻失败。
/// </summary>
internal static class S7CodecTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("s7/tpkt_wraps_and_unwraps", TpktRoundTrip));
        tests.Add(new TestCase("s7/connect_request_frame", ConnectRequestFrame));
        tests.Add(new TestCase("s7/connect_request_encodes_rack_and_slot", ConnectRackSlot));
        tests.Add(new TestCase("s7/setup_request_frame", SetupRequestFrame));
        tests.Add(new TestCase("s7/setup_response_takes_plc_pdu", SetupResponseTakesPlcValue));
        tests.Add(new TestCase("s7/read_request_frame", ReadRequestFrame));
        tests.Add(new TestCase("s7/read_response_decodes_values", ReadResponseDecodesValues));
        tests.Add(new TestCase("s7/read_response_length_is_in_bits", ReadResponseLengthIsInBits));
        tests.Add(new TestCase("s7/read_response_error_code_keeps_other_items", ReadResponseErrorKeepsOthers));
        tests.Add(new TestCase("s7/return_code_maps_to_quality", ReturnCodeMapsToQuality));
        tests.Add(new TestCase("s7/write_request_frame", WriteRequestFrame));
        tests.Add(new TestCase("s7/write_response_returns_codes", WriteResponseReturnsCodes));
        tests.Add(new TestCase("s7/bit_frames", BitFrames));
        tests.Add(new TestCase("s7/address_parses_areas", AddressParsesAreas));
        tests.Add(new TestCase("s7/address_rejects_bad_input", AddressRejectsBadInput));
        tests.Add(new TestCase("s7/tpkt_rejects_bad_version", TpktRejectsBadVersion));
        tests.Add(new TestCase("s7/cotp_rejects_fragmented_pdu", CotpRejectsFragmentedPdu));
        tests.Add(new TestCase("s7/item_count_fits_in_one_byte", ItemCountFitsInOneByte));
    }

    private static Task TpktRoundTrip(TestContext t)
    {
        var payload = Convert.FromHexString("11E00000000100");
        var frame = Tpkt.Build(payload);

        t.Equal("0300000B11E00000000100", Hex(frame), "TPKT header is 4 bytes and counts itself");
        t.Equal(Hex(payload), Hex(Tpkt.Payload(frame)), "payload is returned unchanged");
        t.Equal(11, Tpkt.TotalLength(frame), "total length comes from the header");

        return Task.CompletedTask;
    }

    private static Task ConnectRequestFrame(TestContext t)
    {
        // 手算：TPKT(03 00 00 16) + COTP CR(11 E0) + dst 0000 + src 0001 + class 00
        //      + C0 01 0A（TPDU 1024）+ C1 02 0100（本端 TSAP）
        //      + C2 02 0101（对端 TSAP = 机架 0 / 槽位 1）。
        var frame = Cotp.BuildConnectRequest(rack: 0, slot: 1);

        t.Equal(
            "0300001611E00000000100C0010AC1020100C2020101",
            Hex(frame),
            "connect request exactly matches the wire format");

        // 确认方向也要能解析：回一个同样的参数字段，PDU 尺寸应读成 1024。
        var confirm = Convert.FromHexString("03000016" + "11D00001000000C0010AC1020100C2020101");
        t.Equal(1024, Cotp.NegotiatedTpduSize(Tpkt.Payload(confirm)), "TPDU size comes from the C0 parameter");

        return Task.CompletedTask;
    }

    private static Task ConnectRackSlot(TestContext t)
    {
        // 目的 TSAP 第二字节 = rack << 5 | slot。S7-300 常见 0/2，S7-1200/1500 是 0/1。
        var r0s1 = Cotp.BuildConnectRequest(0, 1);
        var r0s2 = Cotp.BuildConnectRequest(0, 2);
        var r1s3 = Cotp.BuildConnectRequest(1, 3);

        t.Equal(0x0101, LastTsap(r0s1), "rack 0 slot 1");
        t.Equal(0x0102, LastTsap(r0s2), "rack 0 slot 2");
        t.Equal(0x0123, LastTsap(r1s3), "rack 1 slot 3");

        return Task.CompletedTask;
    }

    private static Task SetupRequestFrame(TestContext t)
    {
        // S7 Job 头 10 字节 + 参数 8 字节：
        // 32 01 | 0000 | 0001 | 0008 | 0000 | F0 00 0001 0001 01E0
        t.Equal(
            "32010000000100080000F0000001000101E0",
            Hex(S7Setup.BuildRequest(0x0001, 480)),
            "setup communication job");

        return Task.CompletedTask;
    }

    private static Task SetupResponseTakesPlcValue(TestContext t)
    {
        // PLC 只给 240：驱动必须按 240 组帧，而不是按自己请求的 960。
        var response = S7Frame.Parse(Convert.FromHexString(
            "320300000001000800000000" + "F00000010001" + "00F0"));

        t.Equal(240, S7Setup.ParseResponse(response), "the PLC's answer wins over the requested value");

        return Task.CompletedTask;
    }

    private static Task ReadRequestFrame(TestContext t)
    {
        // 读 DB1.DBB0 起 2 字节。请求项 12 字节：
        // 12（变量规范）0A（长度）10（S7-Any）02（BYTE）0002（2 个）0001（DB1）84（DB 区）000000（位偏移 0）
        var item = new S7ReadItem(new S7Address(S7Constants.AreaDataBlock, 1, 0, -1), 2, false);

        t.Equal(
            "320100000002000E0000" + "0401120A10020002000184000000",
            Hex(S7Read.BuildRequest(0x0002, new[] { item })),
            "read var job for DB1.DBB0, 2 bytes");

        return Task.CompletedTask;
    }

    private static Task ReadResponseDecodesValues(TestContext t)
    {
        // 32 03 | 0000 | 0002 | 000E（参数 14）| 0006（数据 6）| 0000（无错误）
        // 参数：04 01；数据项：FF（成功）04（BYTE）0010（16 位 = 2 字节）1234
        var pdu = S7Frame.Parse(Convert.FromHexString(
            "3203000000020002000600 00".Replace(" ", "") + "0401" + "FF0400101234"));

        var items = S7Read.ParseResponse(pdu, 1);
        t.Equal(1, items.Count, "one item back");
        t.Ok(items[0].Ok, "return code is 0xFF");
        t.Equal("1234", Hex(items[0].Data), "two data bytes");

        var value = ValueCodec.Decode(items[0].Data, DataType.UInt16, DataFormat.ABCD, 1);
        t.Equal(4660d, value.AsNumber(), "uint16 is big-endian on the wire");

        return Task.CompletedTask;
    }

    private static Task ReadResponseLengthIsInBits(TestContext t)
    {
        // 传输尺寸 0x04 / 0x03 / 0x05 / 0x06 / 0x07 的长度字段都是**位**，只有 0x09 是字节。
        // 把 32 位当 32 字节读，会吃进后面所有的项，而且看起来只是「值不对」。
        var pdu = S7Frame.Parse(Convert.FromHexString(
            "320300000003000200080000" + "0401" +
            "FF04002012345678"));

        var items = S7Read.ParseResponse(pdu, 1);
        t.Equal("12345678", Hex(items[0].Data), "32 bits means 4 bytes, not 32");

        // 同一条规则必须覆盖 0x05/0x06/0x07：PLC 按变量的原生类型回传输尺寸时，
        // 只有 0x04 走对、其余三种按字节解释，会把 4 字节的 REAL 当成 32 字节。
        var integer = S7Frame.Parse(Convert.FromHexString(
            "3203000000030002000600 00".Replace(" ", "") + "0401" + "FF0500101234"));
        t.Equal("1234", Hex(S7Read.ParseResponse(integer, 1)[0].Data), "0x05 INTEGER is also in bits");

        var dint = S7Frame.Parse(Convert.FromHexString(
            "3203000000030002000600 00".Replace(" ", "") + "0401" + "FF0600101234"));
        t.Equal("1234", Hex(S7Read.ParseResponse(dint, 1)[0].Data), "0x06 DINTEGER is also in bits");

        var real = S7Frame.Parse(Convert.FromHexString(
            "3203000000030002000800 00".Replace(" ", "") + "0401" + "FF07002012345678"));
        t.Equal("12345678", Hex(S7Read.ParseResponse(real, 1)[0].Data), "0x07 REAL is also in bits");

        // 0x09 OCTET STRING 是唯一按**字节**计数的传输尺寸。
        var octets = S7Frame.Parse(Convert.FromHexString(
            "3203000000030002000800 00".Replace(" ", "") + "0401" + "FF09000412345678"));
        t.Equal("12345678", Hex(S7Read.ParseResponse(octets, 1)[0].Data), "0x09 counts bytes");

        return Task.CompletedTask;
    }

    private static Task ReadResponseErrorKeepsOthers(TestContext t)
    {
        // 两项：第一项地址越界（05），第二项正常。一项失败不能让整包失败——
        // 上层按点位逐个标质量，一次越界不该把同窗的好点一起判死。
        var pdu = S7Frame.Parse(Convert.FromHexString(
            "3203000000050002000A0000" + "0402" +
            "05000000" +
            "FF040010002A"));

        var items = S7Read.ParseResponse(pdu, 2);
        t.Ok(!items[0].Ok, "first item failed");
        t.Equal(S7Constants.ReturnAddressOutOfRange, items[0].ReturnCode, "return code 0x05 is preserved");
        t.Equal(QualityType.DataTypeError, S7Write.QualityFor(items[0].ReturnCode), "0x05 maps to address_error");
        t.Ok(items[1].Ok, "second item still decoded");
        t.Equal("002A", Hex(items[1].Data), "second item's 2 bytes");

        return Task.CompletedTask;
    }

    /// <summary>
    /// S7 返回码 → 质量码的四条映射，逐条钉住。
    ///
    /// 为什么单列一条、且不并进 read_response_error_code_keeps_other_items：那条用例只证明
    /// 「一项失败不拖死整包」，顺带断言了 0x05→address_error。但返回码到质量码的映射是一个
    /// 四处分支的 switch（protocol-status.md §2.3「返回码」行写得很清楚：0x05/0x0A→address_error、
    /// 0x03→disabled、其余→bad），这三处分野是上层「要不要熔断」的依据：address_error 是点表写错
    /// （不熔断），disabled 是 CPU 保护，bad 才是链路故障。把它们塌成一条，等于删掉两处分支也没人红。
    /// 这里直接调 QualityFor 逐码断言，比走帧解析更贴 switch 本身。
    /// </summary>
    private static Task ReturnCodeMapsToQuality(TestContext t)
    {
        t.Equal(QualityType.Normal, S7Write.QualityFor(S7Constants.ReturnOk),
            "0xFF success is good");

        t.Equal(QualityType.DataTypeError, S7Write.QualityFor(S7Constants.ReturnAddressOutOfRange),
            "0x05 address out of range is address_error (a point-table mistake, not a comm fault)");
        t.Equal(QualityType.DataTypeError, S7Write.QualityFor(S7Constants.ReturnObjectNotExist),
            "0x0A object does not exist is address_error, not a generic bad");

        t.Equal(QualityType.Exception, S7Write.QualityFor(S7Constants.ReturnNotAllowed),
            "0x03 accessing the object is not allowed (CPU protection) is disabled");

        // 兜底：任何没单独列出的返回码都落成 bad（链路/设备级故障，参与熔断判断）。
        // 0x01 是 S7 里一个真实存在的错误码（硬件错误），它不该被误判成 address_error 或 disabled。
        t.Equal(QualityType.Exception, S7Write.QualityFor(0x01),
            "an unlisted return code falls back to bad (a comm/device-level fault)");

        return Task.CompletedTask;
    }

    private static Task WriteRequestFrame(TestContext t)
    {
        // 写 DB1.DBB0 = 12 34。数据项：00（保留返回码）04（BYTE）0010（16 位）1234
        var item = new S7WriteItem(
            new S7Address(S7Constants.AreaDataBlock, 1, 0, -1), false, new byte[] { 0x12, 0x34 });

        t.Equal(
            "320100000003000E0006" + "0501120A10020002000184000000" + "000400101234",
            Hex(S7Write.BuildRequest(0x0003, new[] { item })),
            "write var job for DB1.DBB0, 2 bytes");

        return Task.CompletedTask;
    }

    private static Task WriteResponseReturnsCodes(TestContext t)
    {
        // 参数 05 01，数据只有每项一个字节的返回码。
        var pdu = S7Frame.Parse(Convert.FromHexString("3203000000030002000100000501FF"));

        var codes = S7Write.ParseResponse(pdu, 1);
        t.Equal(1, codes.Count, "one return code");
        t.Equal(S7Constants.ReturnOk, codes[0], "write succeeded");
        return Task.CompletedTask;
    }

    private static Task BitFrames(TestContext t)
    {
        // 读 DB1.DBX0.3：请求项传输尺寸 01（BIT）、个数 1、位偏移 3。
        var item = new S7ReadItem(new S7Address(S7Constants.AreaDataBlock, 1, 0, 3), 1, true);

        t.Equal(
            "320100000004000E0000" + "0401120A10010001000184000003",
            Hex(S7Read.BuildRequest(0x0004, new[] { item })),
            "bit read request uses transport size BIT and a bit offset");

        // 响应：传输尺寸 03（BIT）、长度 0001（1 位）、数据 01，末尾补齐到偶数。
        var pdu = S7Frame.Parse(Convert.FromHexString(
            "3203000000040002000600 00".Replace(" ", "") + "0401" + "FF0300010100"));

        var bits = S7Read.ParseResponse(pdu, 1);
        t.Equal("01", Hex(bits[0].Data), "one bit is one data byte");

        return Task.CompletedTask;
    }

    private static Task AddressParsesAreas(TestContext t)
    {
        static S7Address Parse(string area, int offset = 0, int bit = -1) =>
            S7Address.Parse(PointAddress.Register(area, offset, bit));

        t.Equal(new S7Address(S7Constants.AreaDataBlock, 12, 8, -1), Parse("db12", 8), "db12");
        t.Equal(new S7Address(S7Constants.AreaDataBlock, 1, 0, -1), Parse("DB", 0), "bare db defaults to db1");
        t.Equal(S7Constants.AreaInput, Parse("i").Area, "i");
        t.Equal(S7Constants.AreaInput, Parse("E").Area, "E is the German input alias");
        t.Equal(S7Constants.AreaOutput, Parse("qb").Area, "qb");
        t.Equal(S7Constants.AreaFlag, Parse("merker").Area, "merker");
        t.Equal(S7Constants.AreaLocal, Parse("l").Area, "l");
        t.Equal(S7Constants.AreaPeripheral, Parse("pe").Area, "pe");
        t.Equal(S7Constants.AreaCounter, Parse("c").Area, "c");
        t.Equal(S7Constants.AreaTimer, Parse("t").Area, "t");

        t.Equal("DB12.DBX8.3", Parse("db12", 8, 3).Describe(), "bit addresses are described the way STEP 7 shows them");
        t.Equal("MB4", Parse("m", 4).Describe(), "byte addresses too");

        // 边界本身必须合法：2 097 151 字节 + 第 7 位正好是 0xFFFFFF。
        t.Equal(0xFFFFFF, Parse("db1", 2_097_151, 7).BitOffset, "the last addressable byte still fits the field");

        return Task.CompletedTask;
    }

    private static Task AddressRejectsBadInput(TestContext t)
    {
        var unknown = t.Throws<DriverException>(
            () => S7Address.Parse(PointAddress.Register("xyz", 0)), "unknown area");
        t.Equal(ErrorKind.Unsupported, unknown.Kind, "unknown area is a configuration error, not a comm error");

        var badDb = t.Throws<DriverException>(
            () => S7Address.Parse(PointAddress.Register("dbx1", 0)), "malformed db number");
        t.Equal(ErrorKind.Address, badDb.Kind, "db<non-number> is an address error");

        var negative = t.Throws<DriverException>(
            () => S7Address.Parse(PointAddress.Register("db1", -1)), "negative offset");
        t.Equal(ErrorKind.Address, negative.Kind, "negative offset is an address error");

        var bit = t.Throws<DriverException>(
            () => S7Address.Parse(PointAddress.Register("db1", 0, 8)), "bit 8");
        t.Equal(ErrorKind.Address, bit.Kind, "S7 only has bits 0..7");
        t.Contains(bit.Message, "0..7", "the message names the valid range");

        var symbol = t.Throws<DriverException>(
            () => S7Address.Parse(PointAddress.Symbol("Motor.Speed")), "symbol addressing");
        t.Equal(ErrorKind.Unsupported, symbol.Kind, "symbol addressing is explicitly unsupported, not silently wrong");

        // 线上地址字段是 3 字节的位偏移，最大 0xFFFFFF 位 = 2 097 151 字节。
        // 超过后写帧时的 (byte) 截断会把地址绕回到另一处，点位质量仍然是 good，
        // 读到的却是另一个变量的值——比直接报错难发现得多。
        var tooFar = t.Throws<DriverException>(
            () => S7Address.Parse(PointAddress.Register("db1", 2_097_152)), "offset beyond the wire field");
        t.Equal(ErrorKind.Address, tooFar.Kind, "an offset outside the address field is an address error");
        t.Contains(tooFar.Message, "2097151", "the message names the largest byte offset");

        return Task.CompletedTask;
    }

    private static Task TpktRejectsBadVersion(TestContext t)
    {
        var bad = t.Throws<DriverException>(
            () => Tpkt.TotalLength(Convert.FromHexString("02000010")), "version 2");
        t.Equal(ErrorKind.Protocol, bad.Kind, "a non-TPKT stream is a protocol error");

        var shortFrame = t.Throws<DriverException>(
            () => Tpkt.Payload(Convert.FromHexString("030000200102")), "truncated frame");
        t.Equal(ErrorKind.Protocol, shortFrame.Kind, "a truncated frame is not 'read more'");

        return Task.CompletedTask;
    }

    private static Task CotpRejectsFragmentedPdu(TestContext t)
    {
        // EOT 位为 0 表示 PLC 把 PDU 分了片。本实现不做重组，
        // 必须明确报 unsupported——当成完整 PDU 解会把半截数据当读数。
        var ex = t.Throws<DriverException>(
            () => Cotp.ExpectData(Convert.FromHexString("02F0003201")).ToArray(), "no EOT bit");
        t.Equal(ErrorKind.Unsupported, ex.Kind, "fragmentation is an explicit unsupported case");

        // 断开请求（0x80）要报成连接失败，而不是协议错：现场原因通常是 rack/slot 或 PUT/GET 没开。
        var refused = t.Throws<DriverException>(
            () => Cotp.ExpectConnectConfirm(Convert.FromHexString("06800000000000")), "disconnect");
        t.Equal(ErrorKind.Connection, refused.Kind, "a refused COTP connection is a connection error");

        return Task.CompletedTask;
    }

    /// <summary>
    /// 请求里的项数是一个字节。255 项要能编出来，256 项必须**当场失败**。
    ///
    /// 静默截断的后果比报错难查得多：256 项写成 0，PLC 一项都不读，
    /// 但整帧仍然是合法请求，返回码看着正常；257 项写成 1，PLC 只读第一项，
    /// 其余项拿到的是错位的数据。两种都表现为「部分点位读不到值/值不对」，
    /// 而帧本身没有任何报错迹象。
    /// </summary>
    private static Task ItemCountFitsInOneByte(TestContext t)
    {
        var address = S7Address.Parse(PointAddress.Register("db1", 0));

        static S7ReadItem ReadItem(S7Address address) => new(address, ByteCount: 2, IsBit: false);

        var max = Enumerable.Range(0, S7Read.MaxItemsPerRequest)
            .Select(_ => ReadItem(address)).ToArray();

        var frame = S7Read.BuildRequest(0x1234, max);
        var pdu = S7Frame.Parse(frame);

        t.Equal(S7Read.MaxItemsPerRequest, pdu.Parameter[1],
            "255 items still fit the 1-byte count field");
        t.Equal(2 + S7Read.MaxItemsPerRequest * 12, pdu.Parameter.Length,
            "the parameter block holds one 12-byte item spec per item");

        var tooManyRead = t.Throws<DriverException>(
            () => S7Read.BuildRequest(0x1234, Enumerable.Range(0, S7Read.MaxItemsPerRequest + 1)
                .Select(_ => ReadItem(address)).ToArray()),
            "256 read items");

        t.Equal(ErrorKind.Protocol, tooManyRead.Kind, "an unencodable item count is a protocol error");
        t.Contains(tooManyRead.Message, "255", "the message names the wire limit");

        var writeItem = new S7WriteItem(address, IsBit: false, Data: new byte[] { 0, 1 });
        var writes = Enumerable.Range(0, S7Read.MaxItemsPerRequest)
            .Select(_ => writeItem).ToArray();

        var writeFrame = S7Write.BuildRequest(0x1234, writes);
        t.Equal(S7Read.MaxItemsPerRequest, S7Frame.Parse(writeFrame).Parameter[1],
            "255 write items still fit the 1-byte count field");

        var tooManyWrites = t.Throws<DriverException>(
            () => S7Write.BuildRequest(0x1234, Enumerable.Range(0, S7Read.MaxItemsPerRequest + 1)
                .Select(_ => writeItem).ToArray()),
            "256 write items");

        t.Equal(ErrorKind.Protocol, tooManyWrites.Kind,
            "the write path shares the same 1-byte limit");

        return Task.CompletedTask;
    }

    // ------------------------------------------------------------------

    private static ushort LastTsap(byte[] frame) =>
        System.Buffers.Binary.BinaryPrimitives.ReadUInt16BigEndian(frame.AsSpan(frame.Length - 2, 2));

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
