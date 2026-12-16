using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using Uic.Codec.Mitsubishi;
using Uic.Sim.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// MC 从站 smoke：真起一条 TCP 服务，按 3E 帧收发，逐字节核对。
///
/// 只钉「从站确实按帧长分帧、按子命令读写、回端码」这条最小闭环；完整的
/// 主站↔从站回环在 <c>McLoopbackTests</c>。这里不经过驱动，是为了让「从站自身」
/// 的 bug（例如把请求数据长度当整帧长度）在驱动出问题之前先暴露。
/// </summary>
internal static class McSlaveTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mc/slave_round_trips_one_frame", RoundTripsOneFrame));
        tests.Add(new TestCase("a1e-ascii/slave_handler_round_trip", A1eAsciiHandlerRoundTrip));
        tests.Add(new TestCase("4e/slave_handler_round_trip", R4eHandlerRoundTrip));
    }

    /// <summary>
    /// 4E 从站 handler 直接对字节：不经过套接字，让「从站自己」的解析/组帧错误
    /// （长度字段偏移、设备号 4 字节、子命令 0002/0003、序号回显）在驱动之前先暴露。
    /// 请求/响应都按手册第 5/8 章的字段定义逐字节写出。
    /// </summary>
    private static Task R4eHandlerRoundTrip(TestContext t)
    {
        var model = new McSlaveModel();
        var dCode = Code("D");
        var mCode = Code("M");
        model.SeedWord(dCode, 100, 0x1234);
        model.SeedWord(dCode, 101, 0x9876);
        model.SeedWord(dCode, 102, 0x0109);
        model.SeedBit(mCode, 100, true);
        model.SeedBit(mCode, 101, false);
        model.SeedBit(mCode, 102, true);

        // 字读 D100×3：响应 = D400 + 回显序号 0100 + 路径 + 长度 0800 + 端码 0000 + 三字小端。
        var readWords = McSlaveHandler.Handle4e(
            model, Convert.FromHexString("54000100000000FFFF03000E0010000104020064000000A8000300"));
        t.Equal("D4000100000000FFFF030008000000341276980901", Convert.ToHexString(readWords),
            "word read echoes the serial, the route, and three little-endian words");

        // 位读 M100×3（奇数点）：响应 = 0000 + 1010（2 字节，末点低 4 位补 0）。
        var readBits = McSlaveHandler.Handle4e(
            model, Convert.FromHexString("54000100000000FFFF03000E001000010403006400000090000300"));
        t.Equal("D4000100000000FFFF0300040000001010", Convert.ToHexString(readBits),
            "three bit points are packed two per byte, first point in the high nibble");

        // 字写 D100×3：响应只有头 + 端码 0000，没有数据；随后读回验证落值。
        var writeWords = McSlaveHandler.Handle4e(
            model, Convert.FromHexString(
                "54000100000000FFFF0300140010000114020064000000A8000300341276980901"));
        t.Equal("D4000100000000FFFF030002000000", Convert.ToHexString(writeWords),
            "a write response carries only the end code");
        t.Equal((ushort)0x1234, model.WordAt(dCode, 100), "the slave stored the written word");

        // 位写 M100×3：响应 0000，且只改目标位。
        var writeBits = McSlaveHandler.Handle4e(
            model, Convert.FromHexString(
                "54000100000000FFFF0300100010000114030064000000900003001010"));
        t.Equal("D4000100000000FFFF030002000000", Convert.ToHexString(writeBits),
            "bit write answered end code 0000");
        t.Equal(true, model.BitAt(mCode, 100), "M100 set");
        t.Equal(false, model.BitAt(mCode, 101), "M101 cleared");
        t.Equal(true, model.BitAt(mCode, 102), "M102 set");

        // 未知软元件码 00FF：回 C05C（软元件代码错误），序号与路径照样回显。
        var badCode = McSlaveHandler.Handle4e(
            model, Convert.FromHexString("54000100000000FFFF03000E0010000104020064000000FF000300"));
        t.Equal("D4000100000000FFFF030002005CC0", Convert.ToHexString(badCode),
            "an unknown device code is answered with C05C (little-endian on the wire)");

        t.Ok(model.RequestCount >= 4, "every served request reached the handler");

        return Task.CompletedTask;
    }

    /// <summary>
    /// 1E ASCII 从站 handler 直接对字节：不经过套接字，让「从站自己」的解析/组帧错误
    /// （码在号之后、点数 00 当 0、位读不补 dummy）在驱动之前先暴露。
    /// 请求/响应都取自手册第 18 章的例子。
    /// </summary>
    private static Task A1eAsciiHandlerRoundTrip(TestContext t)
    {
        var model = new McSlaveModel();
        var dCode = A1eCode("D");
        var mCode = A1eCode("M");
        model.SeedWord(dCode, 100, 0x1234);
        model.SeedWord(dCode, 101, 0x9876);
        model.SeedWord(dCode, 102, 0x0109);
        model.SeedBit(mCode, 100, true);
        model.SeedBit(mCode, 101, false);
        model.SeedBit(mCode, 102, true);

        // 字读 D100×3（p.411 的请求形状）：响应 = 81 00 + 每字 4 位 hex。
        var readWords = McSlaveHandler.Handle1eAscii(model, Ascii("01FF00104420000000640300"));
        t.Ok(readWords is not null, "a word read is served");
        t.Equal("8100123498760109", A1eText(readWords!), "word read echoes the three words high-byte first");

        // 位读 M100×3（奇数点）：响应 = 80 00 + 101 + 1 个 dummy '0'（p.403）。
        var readBits = McSlaveHandler.Handle1eAscii(model, Ascii("00FF00104D20000000640300"));
        t.Ok(readBits is not null, "a bit read is served");
        t.Equal("80001010", A1eText(readBits!), "three bit points are padded with one dummy '0'");

        // 字写 D100×3：响应只有 83 00，没有数据；随后读回验证落值。
        var writeWords = McSlaveHandler.Handle1eAscii(
            model, Ascii("03FF00104420000000640300" + "123498760109"));
        t.Ok(writeWords is not null, "a word write is served");
        t.Equal("8300", A1eText(writeWords!), "a write response carries only the subheader and end code");
        t.Equal((ushort)0x1234, model.WordAt(dCode, 100), "the slave stored the written word");

        // 位写 M100×3：响应 82 00，且只改目标位。
        var writeBits = McSlaveHandler.Handle1eAscii(model, Ascii("02FF00104D20000000640300" + "101"));
        t.Ok(writeBits is not null, "a bit write is served");
        t.Equal("8200", A1eText(writeBits!), "bit write answered 82 00");
        t.Equal(true, model.BitAt(mCode, 100), "M100 set");
        t.Equal(false, model.BitAt(mCode, 101), "M101 cleared");
        t.Equal(true, model.BitAt(mCode, 102), "M102 set");

        // 站号 0 不是合法 PC 号：回 5B + 10（p.395）。
        var badPc = McSlaveHandler.Handle1eAscii(model, Ascii("01" + "00" + "00104420000000640300"));
        t.Ok(badPc is not null, "a bad PC number still produces a response frame");
        t.Equal("815B10", A1eText(badPc!), "PC number error is 5B + abnormal code 10");

        t.Ok(model.RequestCount >= 4, "every served request reached the handler");

        return Task.CompletedTask;
    }

    private static byte[] Ascii(string text) => System.Text.Encoding.ASCII.GetBytes(text);

    private static string A1eText(byte[] bytes) => System.Text.Encoding.ASCII.GetString(bytes);

    private static ushort A1eCode(string name) =>
        Mc1eProfiles.Melsec.TryResolve(name, out var device)
            ? device.Code
            : throw new InvalidOperationException(name);

    private static async Task RoundTripsOneFrame(TestContext t)
    {
        var model = new McSlaveModel();
        var dCode = Code("D");
        model.SeedWord(dCode, 100, 0x1234);
        model.SeedWord(dCode, 101, 0x5678);

        await using var server = new McTcpSlaveServer(IPAddress.Loopback, 0, model);
        server.Start();

        using var client = new TcpClient();
        await client.ConnectAsync(IPAddress.Loopback, server.Port, t.Ct);
        var stream = client.GetStream();

        // 读 D100×2：响应 = 头 + 端码 0x0000 + 线上小端数据 34 12 78 56。
        var read = McRead.BuildRequest(McStation.Default, Device(dCode), 100, 2, bits: false);
        var readResponse = await SendAsync(stream, read, t.Ct);
        t.Equal("D00000FFFF03000600000034127856", Convert.ToHexString(readResponse),
            "word read echoes a well-formed response");

        // 写 D100=0xABCD，再读回，确认从站真的落了值。
        var write = McWrite.BuildRequest(McStation.Default, Device(dCode), 100, 1, bits: false,
            new byte[] { 0xCD, 0xAB });
        var writeResponse = await SendAsync(stream, write, t.Ct);
        t.Equal("D00000FFFF030002000000", Convert.ToHexString(writeResponse),
            "write response carries only the end code");
        t.Equal((ushort)0xABCD, model.WordAt(dCode, 100), "the slave stored the written word");

        // 位读 M10..M12 = 1,0,1：数据 10 10，先出现的点在高 4 位。
        var mCode = Code("M");
        model.SeedBit(mCode, 10, true);
        model.SeedBit(mCode, 11, false);
        model.SeedBit(mCode, 12, true);
        var bitRead = McRead.BuildRequest(McStation.Default, Device(mCode), 10, 3, bits: true);
        var bitResponse = await SendAsync(stream, bitRead, t.Ct);
        t.Equal("D00000FFFF0300040000001010", Convert.ToHexString(bitResponse),
            "bit read packs two points per byte, high nibble first");

        t.Ok(model.RequestCount >= 3, "every request reached the handler");
    }

    private static async Task<byte[]> SendAsync(NetworkStream stream, byte[] request, CancellationToken ct)
    {
        await stream.WriteAsync(request, ct);

        var header = new byte[McConstants.HeaderLength];
        await ReadExactlyAsync(stream, header, ct);
        var dataLength = BinaryPrimitives.ReadUInt16LittleEndian(header.AsSpan(7, 2));

        var rest = new byte[dataLength];
        await ReadExactlyAsync(stream, rest, ct);

        var frame = new byte[McConstants.HeaderLength + dataLength];
        header.CopyTo(frame, 0);
        rest.CopyTo(frame, McConstants.HeaderLength);
        return frame;
    }

    private static async Task ReadExactlyAsync(NetworkStream stream, byte[] buffer, CancellationToken ct)
    {
        var read = 0;
        while (read < buffer.Length)
        {
            var n = await stream.ReadAsync(buffer.AsMemory(read), ct);
            if (n == 0) throw new EndOfStreamException("slave closed the connection");
            read += n;
        }
    }

    private static McDeviceInfo Device(ushort code)
        => McAddress.TryResolve(CodeName(code), out var device) ? device : throw new InvalidOperationException();

    private static ushort Code(string name)
        => McAddress.TryResolve(name, out var device) ? device.Code : throw new InvalidOperationException(name);

    private static string CodeName(ushort code)
    {
        foreach (var name in McAddress.SupportedDeviceNames)
            if (McAddress.TryResolve(name, out var device) && device.Code == code)
                return name;
        throw new InvalidOperationException($"unknown device code 0x{code:X2}");
    }
}