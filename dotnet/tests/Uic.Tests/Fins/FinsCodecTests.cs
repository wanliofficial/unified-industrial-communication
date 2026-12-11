using System.Buffers.Binary;
using Uic.Codec.Fins;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// FINS 0101/0102 的字节口径：10 字节头 + 2 字节命令 + 6 字节参数。
///
/// 每条请求都对着 W342 字段手算，响应 fixture 也逐字节写出（含 ICF 响应位、
/// 对调后的 DA1/SA1、回显 SID 与命令码、MRES/SRES）。不做「编码再解码相等」
/// 的自洽断言——那只证明实现前后一致，证明不了它和 PLC 说同一种语言。
/// </summary>
internal static class FinsCodecTests
{
    private const byte TargetNode = 0x21;
    private const byte SourceNode = 0x0A;
    private const byte Sid = 0x7B;

    private const string ReadWordRequest = "800002002100000A007B0101820064000001";
    private const string ReadBitRequest = "800002002100000A007B0101300064030001";
    private const string WriteWordRequest = "800002002100000A007B01028200640000011234";

    private const string TcpNodeAddressRequest = "46494E530000000C000000000000000000000000";
    private const string TcpNodeAddressResponse = "46494E53000000100000000100000000000000C800000021";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("fins/read_word_request_frame_udp", ReadWordRequestFrame));
        tests.Add(new TestCase("fins/read_bit_request_frame_udp", ReadBitRequestFrame));
        tests.Add(new TestCase("fins/write_word_request_frame_udp", WriteWordRequestFrame));
        tests.Add(new TestCase("fins/response_checks_sid_command_and_length", ResponseChecksSidCommandAndLength));
        tests.Add(new TestCase("fins/request_guards_reject_bad_count_and_data", RequestGuardsRejectBadCountAndData));
        tests.Add(new TestCase("fins/end_codes_map_to_error_kinds", EndCodesMapToErrorKinds));
        tests.Add(new TestCase("fins/tcp_node_address_send_frame", TcpNodeAddressSendFrame));
        tests.Add(new TestCase("fins/tcp_node_address_send_response_allocates_nodes", TcpNodeAddressSendResponseAllocatesNodes));
        tests.Add(new TestCase("fins/tcp_frame_validates_length_and_command", TcpFrameValidatesLengthAndCommand));
    }

    private static Task ReadWordRequestFrame(TestContext t)
    {
        var address = FinsAddress.From(AddressText.Parse("DM:100"));
        var frame = FinsMessage.BuildMemoryAreaRead(Sid, TargetNode, SourceNode, address, count: 1);
        t.Equal(ReadWordRequest, Convert.ToHexString(frame), "DM:100 one-word read frame");
        return Task.CompletedTask;
    }

    private static Task ReadBitRequestFrame(TestContext t)
    {
        var address = FinsAddress.From(AddressText.Parse("CIO:100.3"));
        var frame = FinsMessage.BuildMemoryAreaRead(Sid, TargetNode, SourceNode, address, count: 1);
        t.Equal(ReadBitRequest, Convert.ToHexString(frame), "CIO:100.3 one-bit read frame");
        return Task.CompletedTask;
    }

    private static Task WriteWordRequestFrame(TestContext t)
    {
        var address = FinsAddress.From(AddressText.Parse("DM:100"));
        var frame = FinsMessage.BuildMemoryAreaWrite(
            Sid, TargetNode, SourceNode, address, count: 1, data: new byte[] { 0x12, 0x34 });
        t.Equal(WriteWordRequest, Convert.ToHexString(frame), "DM:100 one-word write frame");
        return Task.CompletedTask;
    }

    private static Task ResponseChecksSidCommandAndLength(TestContext t)
    {
        var response = FinsMessage.ParseResponse(
            Convert.FromHexString("C00002000A000021007B010100001234"),
            expectedSid: Sid, expectedMrc: 0x01, expectedSrc: 0x01, expectedDataLength: 2);

        t.Equal(Sid, response.Sid, "SID is echoed");
        t.Equal((byte)0x01, response.Mrc, "MRC is echoed");
        t.Equal((byte)0x01, response.Src, "SRC is echoed");
        t.Equal((ushort)0, response.EndCode, "normal end code");
        t.Equal("1234", Convert.ToHexString(response.Data), "word data is kept in wire order");

        var bit = FinsMessage.ParseResponse(
            Convert.FromHexString("C00002000A000021007B0101000001"),
            expectedSid: Sid, expectedMrc: 0x01, expectedSrc: 0x01, expectedDataLength: 1);
        t.Equal("01", Convert.ToHexString(bit.Data), "one bit is one byte");

        // 非零结束码必须只带 MRES/SRES，不带数据；驱动据此决定质量映射。
        var error = FinsMessage.ParseResponse(
            Convert.FromHexString("C00002000A000021007B01011101"),
            expectedSid: Sid, expectedMrc: 0x01, expectedSrc: 0x01, expectedDataLength: 0);
        t.Equal((ushort)0x1101, error.EndCode, "MRES/SRES is preserved");
        t.Equal(0, error.Data.Length, "error response has no payload");

        var wrongSid = t.Throws<DriverException>(
            () => FinsMessage.ParseResponse(
                Convert.FromHexString("C00002000A000021007C010100001234"),
                Sid, 0x01, 0x01, 2),
            "a response for another SID must be rejected");
        t.Equal(ErrorKind.Protocol, wrongSid.Kind, "wrong SID is a protocol error");

        var wrongCommand = t.Throws<DriverException>(
            () => FinsMessage.ParseResponse(
                Convert.FromHexString("C00002000A000021007B010200001234"),
                Sid, 0x01, 0x01, 2),
            "a response for another command must be rejected");
        t.Equal(ErrorKind.Protocol, wrongCommand.Kind, "wrong command is a protocol error");

        var shortData = t.Throws<DriverException>(
            () => FinsMessage.ParseResponse(
                Convert.FromHexString("C00002000A000021007B0101000034"),
                Sid, 0x01, 0x01, 2),
            "short data must be rejected");
        t.Equal(ErrorKind.Protocol, shortData.Kind, "short data is a protocol error");

        var dataOnError = t.Throws<DriverException>(
            () => FinsMessage.ParseResponse(
                Convert.FromHexString("C00002000A000021007B0101110112"),
                Sid, 0x01, 0x01, 0),
            "an error response with payload must be rejected");
        t.Equal(ErrorKind.Protocol, dataOnError.Kind, "error payload is a protocol error");

        var commandIcf = t.Throws<DriverException>(
            () => FinsMessage.ParseResponse(
                Convert.FromHexString("800002002100000A007B010100001234"),
                Sid, 0x01, 0x01, 2),
            "a command frame is not a response");
        t.Equal(ErrorKind.Protocol, commandIcf.Kind, "command ICF is a protocol error");

        return Task.CompletedTask;
    }

    private static Task RequestGuardsRejectBadCountAndData(TestContext t)
    {
        var dm = FinsAddress.From(AddressText.Parse("DM:100"));
        var cioBit = FinsAddress.From(AddressText.Parse("CIO:100.3"));

        foreach (var count in new ushort[] { 0 })
        {
            var ex = t.Throws<DriverException>(
                () => FinsMessage.BuildMemoryAreaRead(Sid, TargetNode, SourceNode, dm, count),
                "zero count must be rejected");
            t.Equal(ErrorKind.Address, ex.Kind, "zero count is an address error");
        }

        var wrongWidth = t.Throws<DriverException>(
            () => FinsMessage.BuildMemoryAreaWrite(
                Sid, TargetNode, SourceNode, dm, count: 2, data: new byte[] { 0x12, 0x34 }),
            "word write data must be exactly two bytes per item");
        t.Equal(ErrorKind.Address, wrongWidth.Kind, "short write payload is an address error");

        var badBitValue = t.Throws<DriverException>(
            () => FinsMessage.BuildMemoryAreaWrite(
                Sid, TargetNode, SourceNode, cioBit, count: 1, data: new byte[] { 0x02 }),
            "bit write values are 00/01 only");
        t.Equal(ErrorKind.Address, badBitValue.Kind, "bad bit value is an address error");

        var overflow = t.Throws<DriverException>(
            () => FinsMessage.BuildMemoryAreaRead(
                Sid, TargetNode, SourceNode,
                FinsAddress.From(AddressText.Parse("DM:65535")), count: 2),
            "a window may not cross the 16-bit address limit");
        t.Equal(ErrorKind.Address, overflow.Kind, "range overflow is an address error");

        var badNode = t.Throws<DriverException>(
            () => FinsMessage.BuildMemoryAreaRead(Sid, 0, SourceNode, dm, 1),
            "node 0 is not a routable FINS node on the wire");
        t.Equal(ErrorKind.Address, badNode.Kind, "node 0 is an address error");

        return Task.CompletedTask;
    }

    private static Task EndCodesMapToErrorKinds(TestContext t)
    {
        t.Equal(ErrorKind.Address, FinsEndCode.Classify(0x1101), "invalid area code");
        t.Equal(ErrorKind.Address, FinsEndCode.Classify(0x1102), "wrong access size");
        t.Equal(ErrorKind.Address, FinsEndCode.Classify(0x1103), "inaccessible first address");
        t.Equal(ErrorKind.Address, FinsEndCode.Classify(0x1104), "range exceeds the area");
        t.Equal(ErrorKind.Permission, FinsEndCode.Classify(0x2002), "protected data");
        t.Equal(ErrorKind.Protocol, FinsEndCode.Classify(0x0401), "undefined command");

        t.Contains(FinsEndCode.Describe(0x1101), "area", "0x1101 names the area code");
        t.Contains(FinsEndCode.Describe(0x2002), "protect", "0x2002 names protection");
        t.Contains(FinsEndCode.Describe(0x0401), "0x0401", "unknown codes keep the raw value");

        return Task.CompletedTask;
    }

    private static Task TcpNodeAddressSendFrame(TestContext t)
    {
        var auto = FinsTcpFrame.BuildNodeAddressSend(clientNode: 0);
        t.Equal(TcpNodeAddressRequest, Convert.ToHexString(auto), "auto-assigned node request");
        t.Equal(20, auto.Length, "node request frame length");

        // 固定节点时 payload 里的 4 字节大端值随之改变，length 字段不变。
        var fixedNode = FinsTcpFrame.BuildNodeAddressSend(0x0A);
        t.Equal("46494E530000000C00000000000000000000000A", Convert.ToHexString(fixedNode),
            "fixed node request");

        var envelope = FinsTcpFrame.Build(
            FinsTcpFrame.CommandFrameSend, 0, new byte[] { 0x01, 0x02, 0x03 });
        t.Equal("46494E530000000B0000000200000000010203", Convert.ToHexString(envelope),
            "length counts everything after the magic/length prefix");

        var tooBig = t.Throws<DriverException>(
            () => FinsTcpFrame.BuildNodeAddressSend(255), "node above 254");
        t.Equal(ErrorKind.Address, tooBig.Kind, "invalid node is an address error");

        return Task.CompletedTask;
    }

    private static Task TcpNodeAddressSendResponseAllocatesNodes(TestContext t)
    {
        var response = FinsTcpFrame.BuildNodeAddressResponse(clientNode: 0xC8, serverNode: 0x21);
        t.Equal(TcpNodeAddressResponse, Convert.ToHexString(response), "allocated node response");
        t.Equal(24, response.Length, "node response frame length");

        var (client, server) = FinsTcpFrame.ParseNodeAddressResponse(response);
        t.Equal(0xC8u, client, "allocated client node");
        t.Equal(0x21u, server, "server node");

        var packet = FinsTcpFrame.Parse(response);
        t.Equal(FinsTcpFrame.CommandNodeAddressSendServer, packet.Command, "node response command");
        t.Equal(0u, packet.ErrorCode, "node response has no error");
        t.Equal(8, packet.Payload.Length, "node response payload is two node addresses");

        // 节点响应必须是 command 1：普通 frame send 即使带 8 字节载荷也不能当节点响应。
        var wrongCommand = FinsTcpFrame.Build(FinsTcpFrame.CommandFrameSend, 0, new byte[8]);
        var wrongCommandEx = t.Throws<DriverException>(
            () => FinsTcpFrame.ParseNodeAddressResponse(wrongCommand),
            "frame send is not a node response");
        t.Equal(ErrorKind.Protocol, wrongCommandEx.Kind, "wrong node-response command is a protocol error");

        var failed = FinsTcpFrame.Build(
            FinsTcpFrame.CommandNodeAddressSendServer, 0x00000001, new byte[8]);
        var failedEx = t.Throws<DriverException>(
            () => FinsTcpFrame.ParseNodeAddressResponse(failed), "a node error response is rejected");
        t.Equal(ErrorKind.Protocol, failedEx.Kind, "node error is a protocol error");

        var shortPayload = FinsTcpFrame.Build(
            FinsTcpFrame.CommandNodeAddressSendServer, 0, new byte[4]);
        var shortEx = t.Throws<DriverException>(
            () => FinsTcpFrame.ParseNodeAddressResponse(shortPayload),
            "a 4-byte node response cannot carry both nodes");
        t.Equal(ErrorKind.Protocol, shortEx.Kind, "short node payload is a protocol error");

        return Task.CompletedTask;
    }

    private static Task TcpFrameValidatesLengthAndCommand(TestContext t)
    {
        var fins = FinsMessage.BuildMemoryAreaRead(
            Sid, TargetNode, SourceNode, FinsAddress.From(AddressText.Parse("DM:100")), count: 1);
        var frame = FinsTcpFrame.Build(FinsTcpFrame.CommandFrameSend, 0, fins);

        var packet = FinsTcpFrame.Parse(frame);
        t.Equal(FinsTcpFrame.CommandFrameSend, packet.Command, "frame send command");
        t.Equal(0u, packet.ErrorCode, "normal frame has no error");
        t.Equal(ReadWordRequest, Convert.ToHexString(packet.Payload), "payload is the verbatim FINS frame");

        // Frame Send Error Notification：command 3、非 0 error、没有 FINS payload。
        var notification = FinsTcpFrame.Build(
            FinsTcpFrame.CommandFrameSendError, 0x00000001, ReadOnlySpan<byte>.Empty);
        var notified = FinsTcpFrame.Parse(notification);
        t.Equal(FinsTcpFrame.CommandFrameSendError, notified.Command, "error notification command");
        t.Equal(1u, notified.ErrorCode, "error notification keeps the error code");
        t.Equal(0, notified.Payload.Length, "error notification carries no FINS payload");

        var tooShort = frame[..15].ToArray();
        var shortEx = t.Throws<DriverException>(
            () => FinsTcpFrame.Parse(tooShort), "15 bytes is below the 16-byte header");
        t.Equal(ErrorKind.Protocol, shortEx.Kind, "short frame is a protocol error");

        var badMagic = (byte[])frame.Clone();
        badMagic[0] = (byte)'X';
        var magicEx = t.Throws<DriverException>(
            () => FinsTcpFrame.Parse(badMagic), "magic must be FINS");
        t.Equal(ErrorKind.Protocol, magicEx.Kind, "bad magic is a protocol error");

        // length 字段必须等于 magic+length 之后实际字节数（含 command/error）。
        var small = (byte[])frame.Clone();
        BinaryPrimitives.WriteUInt32BigEndian(small.AsSpan(4), (uint)(small.Length - 16));
        var smallEx = t.Throws<DriverException>(
            () => FinsTcpFrame.Parse(small), "payload-only length is wrong");
        t.Equal(ErrorKind.Protocol, smallEx.Kind, "undersized length is a protocol error");

        var large = (byte[])frame.Clone();
        BinaryPrimitives.WriteUInt32BigEndian(large.AsSpan(4), (uint)(large.Length - 7));
        var largeEx = t.Throws<DriverException>(
            () => FinsTcpFrame.Parse(large), "declared length above the frame is wrong");
        t.Equal(ErrorKind.Protocol, largeEx.Kind, "oversized length is a protocol error");

        return Task.CompletedTask;
    }
}
