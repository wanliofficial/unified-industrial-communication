using System.Buffers.Binary;
using Uic.Codec.Ads;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// ADS/AMS 的字节口径：6 字节 AMS/TCP 之外的 32 字节 AMS 头 + NetId + 命令体。
///
/// 每条请求都对着 Beckhoff InfoSys 字段手算黄金帧（多字节小端），响应 fixture 也逐字节
/// 写出。不做「编码再解码相等」的自洽断言——那只证明实现前后一致，证明不了它和 TwinCAT
/// 说同一种语言。
/// </summary>
internal static class AdsCodecTests
{
    private static readonly byte[] TargetNetId = { 172, 16, 17, 10, 1, 1 };
    private static readonly byte[] SourceNetId = { 172, 16, 17, 10, 2, 2 };

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("ads/netid_roundtrip", NetIdRoundtrip));
        tests.Add(new TestCase("ads/netid_rejects_bad_octets", NetIdRejectsBadOctets));
        tests.Add(new TestCase("ads/ams_header_golden", AmsHeaderGolden));
        tests.Add(new TestCase("ads/ams_header_parse_sets_response_bit", AmsHeaderParseSetsResponseBit));
        tests.Add(new TestCase("ads/ams_header_parse_fields", AmsHeaderParseFields));
        tests.Add(new TestCase("ads/ams_header_rejects_short", AmsHeaderRejectsShort));
    }

    private static Task NetIdRoundtrip(TestContext t)
    {
        var bytes = AdsNetId.ToBytes("172.16.17.10.1.1");
        t.Ok(bytes.AsSpan().SequenceEqual(new byte[] { 172, 16, 17, 10, 1, 1 }), "netid octets");
        t.Equal("172.16.17.10.1.1", AdsNetId.ToString(bytes), "netid roundtrip");
        return Task.CompletedTask;
    }

    private static Task NetIdRejectsBadOctets(TestContext t)
    {
        t.Throws<DriverException>(() => AdsNetId.ToBytes("172.16.17.10.1.256"), "octet > 255 rejected");
        t.Throws<DriverException>(() => AdsNetId.ToBytes("172.16.17.10.1"), "wrong octet count rejected");
        return Task.CompletedTask;
    }

    private static Task AmsHeaderGolden(TestContext t)
    {
        // Read 请求，invokeId=7，data=AA BB。手算 34 字节黄金帧。
        var data = new byte[] { 0xAA, 0xBB };
        var frame = AdsAmsHeader.BuildRequest(
            TargetNetId, targetPort: 851, SourceNetId, sourcePort: 65534,
            AdsConstants.CmdRead, invokeId: 7, data);

        t.Equal(AdsConstants.AmsHeaderLength + 2, frame.Length, "header 32 + data 2");
        t.Equal((byte)172, frame[0], "target netid b0");
        t.Equal((byte)1, frame[5], "target netid b5");
        // TargetPort=851=0x0353 小端 → 53 03
        t.Equal((byte)0x53, frame[6], "target port lo");
        t.Equal((byte)0x03, frame[7], "target port hi");
        // SourcePort=65534=0xFFFE 小端 → FE FF
        t.Equal((byte)0xFE, frame[14], "source port lo");
        t.Equal((byte)0xFF, frame[15], "source port hi");
        // CommandId=0x0002 小端 → 02 00（头偏移 16）
        t.Equal(0x02, frame[16], "cmd lo");
        t.Equal(0x00, frame[17], "cmd hi");
        // StateFlags=0x0004 请求（头偏移 18）
        t.Equal(0x04, frame[18], "stateflags request lo");
        t.Equal(0x00, frame[19], "stateflags request hi");
        // DataLength=2 小端（头偏移 20）
        t.Equal(0x02, frame[20], "datalen lo");
        t.Equal(0x00, frame[21], "datalen hi");
        // ErrorCode=0（头偏移 24）
        t.Equal(0x00, frame[24], "errorcode lo");
        // InvokeId=7 小端（头偏移 28）
        t.Equal(0x07, frame[28], "invoke lo");
        t.Equal(0x00, frame[29], "invoke hi");
        // 数据紧跟头后
        t.Equal(0xAA, frame[32], "data b0");
        t.Equal(0xBB, frame[33], "data b1");
        return Task.CompletedTask;
    }

    private static Task AmsHeaderParseSetsResponseBit(TestContext t)
    {
        // 构造一条响应头：StateFlags=0x0005
        var resp = AdsAmsHeader.BuildRequest(
            TargetNetId, 851, SourceNetId, 65534,
            AdsConstants.CmdRead, invokeId: 9);
        // 改成响应位
        BinaryPrimitives.WriteUInt16LittleEndian(resp.AsSpan(18, 2), AdsConstants.StateFlagsResponse);
        var parsed = AdsAmsHeader.Parse(resp);
        t.Ok(parsed.IsResponse, "response bit set");
        t.Equal((ushort)9, parsed.InvokeId, "invoke parsed");
        return Task.CompletedTask;
    }

    private static Task AmsHeaderParseFields(TestContext t)
    {
        var frame = AdsAmsHeader.BuildRequest(
            TargetNetId, 851, SourceNetId, 65534,
            AdsConstants.CmdReadWrite, invokeId: 12345);
        var parsed = AdsAmsHeader.Parse(frame);
        t.Equal((ushort)851, parsed.TargetPort, "target port");
        t.Equal((ushort)65534, parsed.SourcePort, "source port");
        t.Equal((ushort)AdsConstants.CmdReadWrite, parsed.CommandId, "command id");
        t.Equal((ushort)AdsConstants.StateFlagsRequest, parsed.StateFlags, "stateflags request");
        t.Ok(!parsed.IsResponse, "request has no response bit");
        t.Ok(parsed.TargetNetId.AsSpan().SequenceEqual(TargetNetId), "target netid");
        t.Ok(parsed.SourceNetId.AsSpan().SequenceEqual(SourceNetId), "source netid");
        return Task.CompletedTask;
    }

    private static Task AmsHeaderRejectsShort(TestContext t)
    {
        t.Throws<DriverException>(() => AdsAmsHeader.Parse(new byte[10]), "short frame rejected");
        return Task.CompletedTask;
    }
}
