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
    }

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