using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using Uic.Codec.Fins;
using Uic.Driver;
using Uic.Sim.Fins;

namespace Uic.Tests;

/// <summary>
/// FINS 从站内存模型与 0101/0102 纯函数 handler。
///
/// 这里不经过套接字：请求用 <see cref="FinsMessage"/> 组帧，响应再按同一份 W342
/// 口径解析，任何字节序或位寻址错误都会直接落到断言上。word 与 bit 访问必须
/// 落到同一块存储——否则「先写位、再读字」会得到两个互不相干的值，回环测试
/// 就失去意义。
/// </summary>
internal static class FinsSlaveTests
{
    private const byte Sid = 0x7B;
    private const byte TargetNode = 0x21;
    private const byte SourceNode = 0x0A;

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("fins/slave_round_trips_word_read_write", RoundTripsWordReadWrite));
        tests.Add(new TestCase("fins/slave_round_trips_bit_read_write", RoundTripsBitReadWrite));
        tests.Add(new TestCase("fins/slave_maps_end_codes", MapsEndCodes));
        tests.Add(new TestCase("fins/slave_udp_serves_one_datagram", UdpServesOneDatagram));
        tests.Add(new TestCase("fins/slave_tcp_allocates_node_and_serves_frames", TcpAllocatesNodeAndServesFrames));
        tests.Add(new TestCase("fins/slave_tcp_handles_partial_reads", TcpHandlesPartialReads));
    }

    private static Task RoundTripsWordReadWrite(TestContext t)
    {
        var model = new FinsSlaveModel();
        var dm100 = FinsAddress.From(PointAddress.Register("DM", 100));
        var dm101 = FinsAddress.From(PointAddress.Register("DM", 101));
        model.SeedWord(dm100, 0x1234);

        var read = FinsMessage.BuildMemoryAreaRead(Sid, TargetNode, SourceNode, dm100, 1);
        var parsed = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, read), Sid, 0x01, 0x01, expectedDataLength: 2);
        t.Equal((ushort)0, parsed.EndCode, "normal completion");
        t.Equal("1234", Convert.ToHexString(parsed.Data), "the modeled DM word is returned (high byte first)");
        t.Equal(1, model.RequestCount, "one request served");

        var write = FinsMessage.BuildMemoryAreaWrite(
            Sid, TargetNode, SourceNode, dm100, count: 2,
            data: new byte[] { 0xAB, 0xCD, 0x01, 0x02 });
        var writeReply = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, write), Sid, 0x01, 0x02, expectedDataLength: 0);
        t.Equal((ushort)0, writeReply.EndCode, "write completes normally");
        t.Equal((ushort)0xABCD, model.WordAt(dm100), "first written word");
        t.Equal((ushort)0x0102, model.WordAt(dm101), "second written word");
        t.Equal(2, model.RequestCount, "write counted");

        var readBack = FinsMessage.BuildMemoryAreaRead(Sid, TargetNode, SourceNode, dm100, 2);
        var back = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, readBack), Sid, 0x01, 0x01, expectedDataLength: 4);
        t.Equal("ABCD0102", Convert.ToHexString(back.Data), "a two-word window is returned in order");

        return Task.CompletedTask;
    }

    private static Task RoundTripsBitReadWrite(TestContext t)
    {
        var model = new FinsSlaveModel();
        var cio100Bit3 = FinsAddress.From(PointAddress.Register("CIO", 100, bit: 3));
        var cio100Bit4 = FinsAddress.From(PointAddress.Register("CIO", 100, bit: 4));
        var cio100Bit15 = FinsAddress.From(PointAddress.Register("CIO", 100, bit: 15));
        var cio101Bit0 = FinsAddress.From(PointAddress.Register("CIO", 101, bit: 0));

        model.SeedBit(cio100Bit3, true);
        model.SeedBit(cio100Bit4, false);

        var readOne = FinsMessage.BuildMemoryAreaRead(Sid, TargetNode, SourceNode, cio100Bit3, 1);
        var one = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, readOne), Sid, 0x01, 0x01, expectedDataLength: 1);
        t.Equal("01", Convert.ToHexString(one.Data), "an ON bit is one byte 0x01");

        var readTwo = FinsMessage.BuildMemoryAreaRead(Sid, TargetNode, SourceNode, cio100Bit3, 2);
        var two = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, readTwo), Sid, 0x01, 0x01, expectedDataLength: 2);
        t.Equal("0100", Convert.ToHexString(two.Data), "each bit occupies one byte");

        // 位窗口可以跨字：bit 15 of word 100 之后紧跟 bit 0 of word 101。
        model.SeedBit(cio100Bit15, true);
        model.SeedBit(cio101Bit0, true);
        var crossWord = FinsMessage.BuildMemoryAreaRead(Sid, TargetNode, SourceNode, cio100Bit15, 2);
        var cross = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, crossWord), Sid, 0x01, 0x01, expectedDataLength: 2);
        t.Equal("0101", Convert.ToHexString(cross.Data), "bit window crosses word boundaries");

        var wr10Bit0 = FinsAddress.From(PointAddress.Register("WR", 10, bit: 0));
        var write = FinsMessage.BuildMemoryAreaWrite(
            Sid, TargetNode, SourceNode, wr10Bit0, count: 3, data: new byte[] { 0x01, 0x00, 0x01 });
        var writeReply = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, write), Sid, 0x01, 0x02, expectedDataLength: 0);
        t.Equal((ushort)0, writeReply.EndCode, "bit write completes normally");
        t.Ok(model.BitAt(wr10Bit0), "bit 0 is ON");
        t.Ok(!model.BitAt(FinsAddress.From(PointAddress.Register("WR", 10, bit: 1))), "bit 1 is OFF");
        t.Ok(model.BitAt(FinsAddress.From(PointAddress.Register("WR", 10, bit: 2))), "bit 2 is ON");

        // 位写必须落在同一块 word 存储上。
        t.Equal((ushort)0b101, model.WordAt(FinsAddress.From(PointAddress.Register("WR", 10))),
            "bit writes share the containing word");

        return Task.CompletedTask;
    }

    private static Task MapsEndCodes(TestContext t)
    {
        var model = new FinsSlaveModel();
        var dm100 = FinsAddress.From(PointAddress.Register("DM", 100));
        var validRead = FinsMessage.BuildMemoryAreaRead(Sid, TargetNode, SourceNode, dm100, 1);

        var unknownArea = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, Patched(validRead, 12, 0x77)), Sid, 0x01, 0x01, 0);
        t.Equal((ushort)0x1101, unknownArea.EndCode, "unknown area code");
        t.Equal(ErrorKind.Address, FinsEndCode.Classify(unknownArea.EndCode), "unknown area maps to Address");

        var zeroCount = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, Patched(validRead, 16, 0x00, 0x00)), Sid, 0x01, 0x01, 0);
        t.Equal((ushort)0x1003, zeroCount.EndCode, "zero item count");

        // 位地址落在 15 之外：FINS 的 bit 字段只有 4 位。
        var badBitFrame = Patched(validRead, 12, 0x30);
        badBitFrame = Patched(badBitFrame, 15, 16);
        var badBit = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, badBitFrame), Sid, 0x01, 0x01, 0);
        t.Equal((ushort)0x1102, badBit.EndCode, "bit above 15 is an access-size error");

        var unsupported = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, Patched(validRead, 10, (byte)0x02)), Sid, 0x02, 0x01, 0);
        t.Equal((ushort)0x0401, unsupported.EndCode, "unsupported MRC");

        var forced = new FinsSlaveModel { ForcedEndCode = 0x2002 };
        var forcedReply = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(forced, validRead), Sid, 0x01, 0x01, 0);
        t.Equal((ushort)0x2002, forcedReply.EndCode, "forced end code is returned verbatim");
        t.Equal(ErrorKind.Permission, FinsEndCode.Classify(forcedReply.EndCode), "0x2002 maps to Permission");

        var overrideSid = new FinsSlaveModel { ReplySidOverride = 0x55 };
        var overridden = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(overrideSid, validRead), 0x55, 0x01, 0x01, 2);
        t.Equal((byte)0x55, overridden.Sid, "reply SID override is applied");

        // 写请求载荷必须恰好是 count × 宽度；短一字节即协议错误，不能截短后静默写入。
        var write = FinsMessage.BuildMemoryAreaWrite(
            Sid, TargetNode, SourceNode, dm100, count: 2, data: new byte[] { 0x12, 0x34, 0x56, 0x78 });
        var shortWrite = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, write[..^1]), Sid, 0x01, 0x02, 0);
        t.Equal((ushort)0x1003, shortWrite.EndCode, "write payload length mismatch");

        var shortFrame = FinsMessage.ParseResponse(
            FinsSlaveHandler.Handle(model, validRead[..14]), Sid, 0x01, 0x01, 0);
        t.Equal((ushort)0x1004, shortFrame.EndCode, "a memory-area request shorter than 18 bytes is malformed");

        return Task.CompletedTask;
    }

    private static byte[] Patched(byte[] frame, int index, params byte[] values)
    {
        var copy = (byte[])frame.Clone();
        values.CopyTo(copy, index);
        return copy;
    }

    private static async Task UdpServesOneDatagram(TestContext t)
    {
        var model = new FinsSlaveModel();
        var dm100 = FinsAddress.From(PointAddress.Register("DM", 100));
        model.SeedWord(dm100, 0x1234);

        await using var server = FinsSlaveServer.Start(port: 0, model: model);
        using var udp = new UdpClient(AddressFamily.InterNetwork);

        var request = FinsMessage.BuildMemoryAreaRead(
            sid: 0x7B, targetNode: 1, sourceNode: 2, address: dm100, count: 1);
        await udp.SendAsync(request, new IPEndPoint(IPAddress.Loopback, server.Port), t.Ct);

        var received = await udp.ReceiveAsync(t.Ct);
        var response = FinsMessage.ParseResponse(
            received.Buffer, 0x7B, 0x01, 0x01, expectedDataLength: 2);
        t.Equal("1234", Convert.ToHexString(response.Data), "UDP slave returns the seeded word");
        t.Equal((byte)2, received.Buffer[4], "response DA1 is the client node");
        t.Equal((byte)1, received.Buffer[7], "response SA1 is the server node");
        t.Equal(1, model.RequestCount, "one datagram served");
    }

    private static async Task TcpAllocatesNodeAndServesFrames(TestContext t)
    {
        var model = new FinsSlaveModel();
        var dm100 = FinsAddress.From(PointAddress.Register("DM", 100));
        model.SeedWord(dm100, 0x5678);

        await using var server = FinsSlaveServer.Start(port: 0, model: model);
        using var tcp = new TcpClient();
        await tcp.ConnectAsync(IPAddress.Loopback, server.Port, t.Ct);
        var stream = tcp.GetStream();

        var handshake = FinsTcpFrame.BuildNodeAddressSend(clientNode: 0);
        await stream.WriteAsync(handshake, t.Ct);

        var (clientNode, serverNode) = FinsTcpFrame.ParseNodeAddressResponse(
            await ReadEnvelopeAsync(stream, t.Ct));
        t.Equal((uint)0xC8, clientNode, "server allocates client node 0xC8");
        t.Equal((uint)model.NodeAddress, serverNode, "server reports its own node");

        var fins = FinsMessage.BuildMemoryAreaRead(
            sid: 0x7B, targetNode: (byte)serverNode, sourceNode: (byte)clientNode, address: dm100, count: 1);
        var request = FinsTcpFrame.Build(FinsTcpFrame.CommandFrameSend, 0, fins);
        await stream.WriteAsync(request, t.Ct);

        var packet = FinsTcpFrame.Parse(await ReadEnvelopeAsync(stream, t.Ct));
        t.Equal(FinsTcpFrame.CommandFrameSend, packet.Command, "normal response uses frame send command");
        t.Equal(0u, packet.ErrorCode, "frame send response has no outer error");

        var response = FinsMessage.ParseResponse(packet.Payload, 0x7B, 0x01, 0x01, expectedDataLength: 2);
        t.Equal("5678", Convert.ToHexString(response.Data), "TCP slave returns the seeded word");
        t.Equal(1, model.RequestCount, "one FINS request served");
    }

    private static async Task TcpHandlesPartialReads(TestContext t)
    {
        var model = new FinsSlaveModel { TcpResponseChunkBytes = 3 };
        var dm100 = FinsAddress.From(PointAddress.Register("DM", 100));
        model.SeedWord(dm100, 0x9ABC);

        await using var server = FinsSlaveServer.Start(port: 0, model: model);
        using var tcp = new TcpClient();
        await tcp.ConnectAsync(IPAddress.Loopback, server.Port, t.Ct);
        var stream = tcp.GetStream();

        // 握手帧分两次写：服务端必须按精确长度跨多次 read 拼出完整帧。
        var handshake = FinsTcpFrame.BuildNodeAddressSend(clientNode: 0);
        await stream.WriteAsync(handshake.AsMemory(0, 5), t.Ct);
        await stream.WriteAsync(handshake.AsMemory(5), t.Ct);

        var (clientNode, serverNode) = FinsTcpFrame.ParseNodeAddressResponse(
            await ReadEnvelopeAsync(stream, t.Ct));
        t.Equal((uint)0xC8, clientNode, "handshake survives fragmented writes");

        var fins = FinsMessage.BuildMemoryAreaRead(
            sid: 0x7B, targetNode: (byte)serverNode, sourceNode: (byte)clientNode, address: dm100, count: 1);
        var request = FinsTcpFrame.Build(FinsTcpFrame.CommandFrameSend, 0, fins);
        await stream.WriteAsync(request.AsMemory(0, 7), t.Ct);
        await stream.WriteAsync(request.AsMemory(7), t.Ct);

        var packet = FinsTcpFrame.Parse(await ReadEnvelopeAsync(stream, t.Ct));
        t.Equal(FinsTcpFrame.CommandFrameSend, packet.Command, "response command is 2");
        var response = FinsMessage.ParseResponse(packet.Payload, 0x7B, 0x01, 0x01, expectedDataLength: 2);
        t.Equal("9ABC", Convert.ToHexString(response.Data), "chunked response still parses");
    }

    private static async Task<byte[]> ReadEnvelopeAsync(NetworkStream stream, CancellationToken ct)
    {
        var header = new byte[16];
        await stream.ReadExactlyAsync(header, ct);

        var length = (int)BinaryPrimitives.ReadUInt32BigEndian(header.AsSpan(4));
        var frame = new byte[8 + length];
        header.CopyTo(frame, 0);
        await stream.ReadExactlyAsync(frame.AsMemory(16), ct);
        return frame;
    }
}
