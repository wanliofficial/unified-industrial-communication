using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Sim.EipCip;

namespace Uic.Tests;

/// <summary>
/// 进程内 EtherNet/IP 从站（<see cref="EipTcpSlaveServer"/>/<see cref="EipUdpSlaveServer"/>）的冒烟验收。
///
/// 这里刻意不走驱动，只用 codec 组帧 + 真 TCP/UDP：主站驱动与从站若共用一处错误的
/// 帧口径，回环会「互相迁就」而全绿；先让从站对着手写的 README 级字节流单独验一遍，
/// 后面主站回环才有资格证明驱动是对的。
/// </summary>
internal static class EipSlaveTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("eip/slave_round_trips_one_frame", TcpRoundTrip));
        tests.Add(new TestCase("eip/slave_write_and_unknown_tag", WriteAndUnknownTag));
        tests.Add(new TestCase("eip/slave_udp_round_trips", UdpRoundTrip));
    }

    private static EipTarget Tag(string addressName)
    {
        if (!EipAddress.TryParse(null, addressName, out var target, out var error))
            throw new InvalidOperationException(error);
        return target;
    }

    private static async Task<EipTcpSlaveServer> StartTcpAsync(EipSlaveModel model)
    {
        var server = new EipTcpSlaveServer(IPAddress.Loopback, 0, model);
        server.Start();
        await Task.Yield();
        return server;
    }

    private static Task TcpRoundTrip(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Motor1.Run", DataType.Int, 42);
            await using var server = await StartTcpAsync(model);

            using var client = new TcpClient();
            await client.ConnectAsync(IPAddress.Loopback, server.Port, t.Ct);
            var stream = client.GetStream();

            // 1) Register Session：必须真的回一个非零句柄，否则驱动的会话永远建不起来。
            var register = await ExchangeAsync(stream, EipSession.BuildRegisterRequest(), t.Ct);
            var session = EipSession.ParseRegisterResponse(register);
            t.Ok(session.SessionHandle != 0, "the slave returns a non-zero session handle");
            t.Equal((ushort)1, session.ProtocolVersion, "the reply echoes protocol version 1");

            // 2) ReadTag Motor1.Run → DINT 42。
            var read = EipEncap.BuildSendRRData(
                CipMessage.BuildReadTag(Tag("Motor1.Run"), 1), session.SessionHandle, senderContext: 0);
            var readReply = CipMessage.ParseReply(EipEncap.CipPayloadOf(
                await ExchangeAsync(stream, read, t.Ct)));

            t.Ok(readReply.IsOk, $"the ReadTag reply is a success (status 0x{readReply.Status:X2})");
            var (typeCode, valueBytes) = CipMessage.SplitReadData(readReply.Data);
            t.Equal(CipTypes.DInt, typeCode, "the reply carries the DINT type code");
            t.Equal("2A000000", Convert.ToHexString(valueBytes.Span), "42 is echoed little-endian");

            t.Equal(1, model.RequestCount, "exactly one CIP request touched the model");

            // 3) UnRegister 无响应，但连接必须还能继续用（真机行为）。
            await stream.WriteAsync(EipSession.BuildUnregisterRequest(session.SessionHandle), t.Ct);

            // 4) 注销之后旧句柄必须失效：若从站照常服务，「主站重连后沿用旧句柄、
            //    忘了重新注册」这种 bug 会一直读到好值，回环就永远发现不了它。
            var stale = EipEncap.BuildSendRRData(
                CipMessage.BuildReadTag(Tag("Motor1.Run"), 1), session.SessionHandle, senderContext: 0);
            var staleHeader = EipEncap.ParseHeader(await ExchangeAsync(stream, stale, t.Ct));
            t.Equal(0x0064u, staleHeader.Status, "a logged-out session handle is rejected as invalid");
            t.Equal(1, model.RequestCount, "a stale-handle frame never reaches the CIP layer");
        });
    }

    private static Task WriteAndUnknownTag(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Speed", DataType.Float, 55.5);
            await using var server = await StartTcpAsync(model);

            using var client = new TcpClient();
            await client.ConnectAsync(IPAddress.Loopback, server.Port, t.Ct);
            var stream = client.GetStream();

            var session = EipSession.ParseRegisterResponse(
                await ExchangeAsync(stream, EipSession.BuildRegisterRequest(), t.Ct));

            // 1) WriteTag Speed = 12.5f → 模型里落地的就是 12.5。
            var write = EipEncap.BuildSendRRData(
                CipMessage.BuildWriteTag(Tag("Speed"), DataType.Float, BitConverter.GetBytes(12.5f), 1),
                session.SessionHandle, senderContext: 0);
            var writeReply = CipMessage.ParseReply(EipEncap.CipPayloadOf(
                await ExchangeAsync(stream, write, t.Ct)));
            t.Ok(writeReply.IsOk, $"the WriteTag reply is a success (status 0x{writeReply.Status:X2})");
            t.Close(12.5, model.ValueAt("Speed")!.AsNumber(), 1e-6, "the write landed in the model");

            // 2) 未知标签 → 0x05（路径目的未知），而不是 0x00 加一串零。
            var unknown = EipEncap.BuildSendRRData(
                CipMessage.BuildReadTag(Tag("Nope"), 1), session.SessionHandle, senderContext: 0);
            var unknownReply = CipMessage.ParseReply(EipEncap.CipPayloadOf(
                await ExchangeAsync(stream, unknown, t.Ct)));
            t.Equal((ushort)0x05, unknownReply.Status, "an unknown tag answers path-destination-unknown");

            // 3) 不支持的服务 → 0x08。用一条合法路径 + 不存在的服务码，
            //    确保服务码本身被拒，而不是被路径解析的失败掩盖。
            var unsupportedCip = CipMessage.BuildReadTag(Tag("Speed"), 1);
            unsupportedCip[0] = 0x50;
            var unsupported = EipEncap.BuildSendRRData(
                unsupportedCip, session.SessionHandle, senderContext: 0);
            var unsupportedReply = CipMessage.ParseReply(EipEncap.CipPayloadOf(
                await ExchangeAsync(stream, unsupported, t.Ct)));
            t.Equal((ushort)0x08, unsupportedReply.Status, "an unknown service answers service-not-supported");
        });
    }

    private static Task UdpRoundTrip(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Speed", DataType.Int, 7);
            await using var server = new EipUdpSlaveServer(IPAddress.Loopback, 0, model);
            server.Start();
            await Task.Yield();

            using var udp = new UdpClient(AddressFamily.InterNetwork);
            var endpoint = new IPEndPoint(IPAddress.Loopback, server.Port);

            // 裸 CIP：没有 24B 封装头，也没有会话句柄。
            await udp.SendAsync(CipMessage.BuildReadTag(Tag("Speed"), 1), endpoint, t.Ct);
            var reply = CipMessage.ParseReply((await udp.ReceiveAsync(t.Ct)).Buffer);
            t.Ok(reply.IsOk, $"the UCMM read is a success (status 0x{reply.Status:X2})");

            var (typeCode, valueBytes) = CipMessage.SplitReadData(reply.Data);
            t.Equal(CipTypes.DInt, typeCode, "UCMM reply carries the DINT type code");
            t.Equal("07000000", Convert.ToHexString(valueBytes.Span), "7 is echoed little-endian");

            // 同一条 UDP 路径也能读 Identity：产品码是属性 3（偏移 4，UINT）。
            await udp.SendAsync(CipMessage.BuildGetAttributesAll(1, 1), endpoint, t.Ct);
            var identity = CipMessage.ParseReply((await udp.ReceiveAsync(t.Ct)).Buffer);
            t.Ok(identity.IsOk, "GetAttributesAll over UCMM succeeds");
            t.Equal(EipSlaveModel.IdentitySize, identity.Data.Length, "Identity is the 47-byte standard layout");
            t.Equal(
                EipSlaveModel.ProductCode,
                BinaryPrimitives.ReadUInt16LittleEndian(identity.Data.Span[4..6]),
                "product code sits at offset 4 of the Identity struct");
            t.Equal(
                EipSlaveModel.IdentityStatus,
                BinaryPrimitives.ReadUInt16LittleEndian(identity.Data.Span[8..10]),
                "status sits at offset 8 of the Identity struct");
        });
    }

    /// <summary>发一帧、按 24B 头读回一帧。</summary>
    private static async Task<byte[]> ExchangeAsync(NetworkStream stream, byte[] request, CancellationToken ct)
    {
        await stream.WriteAsync(request, ct);

        var header = new byte[EipConstants.HeaderSize];
        await ReadExactlyAsync(stream, header, ct);

        var length = EipEncap.DataLength(header);
        var frame = new byte[EipConstants.HeaderSize + length];
        header.CopyTo(frame, 0);
        if (length > 0) await ReadExactlyAsync(stream, frame.AsMemory(EipConstants.HeaderSize), ct);

        return frame;
    }

    private static async Task ReadExactlyAsync(NetworkStream stream, Memory<byte> buffer, CancellationToken ct)
    {
        var read = 0;
        while (read < buffer.Length)
        {
            var n = await stream.ReadAsync(buffer[read..], ct);
            if (n == 0) throw new IOException("the slave closed the connection mid-frame");
            read += n;
        }
    }

    private static Task RunAsync(Func<Task> body) => body();
}