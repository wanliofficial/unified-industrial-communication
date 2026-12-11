using System.Buffers.Binary;
using System.Net;
using System.Net.Sockets;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver.EipCip;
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
        tests.Add(new TestCase("eip/slave_multiple_service_reads_each_item", MultipleServiceReadsEachItem));
        tests.Add(new TestCase("eip/slave_multiple_service_reports_item_status", MultipleServiceReportsItemStatus));
        tests.Add(new TestCase("eip/slave_fragmented_read_and_write", FragmentedReadAndWrite));
        tests.Add(new TestCase("eip/slave_masked_write_bit", MaskedWriteBit));
        tests.Add(new TestCase("eip/slave_template_and_symbol_list", TemplateAndSymbolList));
        tests.Add(new TestCase("eip/slave_forward_open_and_unit_data", ForwardOpenAndUnitData));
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


    // ── Task 6：批量 / 分片 / 掩码 / 模板 / 连接传输 ───────────────────────

    private static Task MultipleServiceReadsEachItem(TestContext t)
    {
        var model = new EipSlaveModel();
        model.Seed("A", DataType.Int, 42);
        model.Seed("B", DataType.Short, 1, 2);

        var cip = CipMessage.BuildMultipleService(new[]
        {
            (ReadOnlyMemory<byte>)CipMessage.BuildReadTag(Tag("A"), 1),
            CipMessage.BuildReadTag(Tag("B"), 2),
        });

        var reply = CipMessage.ParseReply(EipSlaveHandler.Handle(model, cip));
        t.Ok(reply.IsOk, $"the batch reply is a success (status 0x{reply.Status:X2})");

        var items = CipMessage.ParseMultipleServiceReply(reply.Data);
        t.Equal(2, items.Count, "both embedded reads are answered");
        t.Equal((ushort)0x00, items[0].Status, "item 0 succeeds");
        var (typeA, bytesA) = CipMessage.SplitReadData(items[0].Data.ToArray());
        t.Equal(CipTypes.DInt, typeA, "item 0 keeps the DINT type code");
        t.Equal(42, BitConverter.ToInt32(bytesA.Span[..4]), "item 0 value is 42");

        var (typeB, bytesB) = CipMessage.SplitReadData(items[1].Data.ToArray());
        t.Equal(CipTypes.Int, typeB, "item 1 keeps the INT type code");
        t.Equal("01000200", Convert.ToHexString(bytesB.Span), "item 1 carries both elements in order");

        return Task.CompletedTask;
    }

    private static Task MultipleServiceReportsItemStatus(TestContext t)
    {
        var model = new EipSlaveModel();
        model.Seed("Good", DataType.Int, 7);

        var cip = CipMessage.BuildMultipleService(new[]
        {
            (ReadOnlyMemory<byte>)CipMessage.BuildReadTag(Tag("Nope"), 1),
            CipMessage.BuildReadTag(Tag("Good"), 1),
        });

        var items = CipMessage.ParseMultipleServiceReply(
            CipMessage.ParseReply(EipSlaveHandler.Handle(model, cip)).Data);

        t.Equal(2, items.Count, "a failing item never truncates the batch");
        t.Equal((ushort)0x05, items[0].Status, "the unknown tag reports path-destination-unknown");
        t.Equal(0, items[0].Data.Length, "a failed item carries no data");
        t.Equal((ushort)0x00, items[1].Status, "the good item still succeeds");
        t.Equal(7, BitConverter.ToInt32(CipMessage.SplitReadData(items[1].Data.ToArray()).ValueBytes.Span[..4]),
            "the good item keeps its value");

        return Task.CompletedTask;
    }

    private static Task FragmentedReadAndWrite(TestContext t)
    {
        var model = new EipSlaveModel();
        model.Seed("Arr", DataType.Short, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10);

        // 前 4 个元素（8 字节）：还有剩余，回 partial transfer。
        var first = CipMessage.ParseReply(EipSlaveHandler.Handle(
            model, CipMessage.BuildReadTagFragmented(Tag("Arr"), 4, byteOffset: 0)));
        t.Equal((ushort)0x06, first.Status, "a partial fragment reports partial transfer");
        var (type1, bytes1) = CipMessage.SplitReadData(first.Data);
        t.Equal(CipTypes.Int, type1, "fragment keeps the INT type code");
        t.Equal("0100020003000400", Convert.ToHexString(bytes1.Span), "first fragment is elements 1..4");

        // 从第 8 字节起读完剩余 8 个元素：整段结束，回成功。
        var second = CipMessage.ParseReply(EipSlaveHandler.Handle(
            model, CipMessage.BuildReadTagFragmented(Tag("Arr"), 8, byteOffset: 8)));
        t.Equal((ushort)0x00, second.Status, "the last fragment reports success");
        t.Equal("050006000700080009000A00", Convert.ToHexString(CipMessage.SplitReadData(second.Data).ValueBytes.Span),
            "second fragment is elements 5..10");

        // 越界 offset：参数错，不读越界。
        var bad = CipMessage.ParseReply(EipSlaveHandler.Handle(
            model, CipMessage.BuildReadTagFragmented(Tag("Arr"), 2, byteOffset: 4096)));
        t.Equal((ushort)0x03, bad.Status, "an out-of-range fragment offset is a parameter error");

        // 分片写：从第 8 字节写入 2 个元素 20/21，只有这两个元素变。
        var writeValues = new byte[4];
        BinaryPrimitives.WriteInt16LittleEndian(writeValues.AsSpan(0, 2), 20);
        BinaryPrimitives.WriteInt16LittleEndian(writeValues.AsSpan(2, 2), 21);
        var write = CipMessage.ParseReply(EipSlaveHandler.Handle(
            model, CipMessage.BuildWriteTagFragmented(
                Tag("Arr"), DataType.Short, byteOffset: 8, writeValues, elements: 2)));
        t.Ok(write.IsOk, $"the fragmented write succeeds (status 0x{write.Status:X2})");
        t.Equal("1,2,3,4,20,21,7,8,9,10",
            string.Join(',', model.ValueAt("Arr")!.Array!), "only the written elements changed");

        return Task.CompletedTask;
    }

    private static Task MaskedWriteBit(TestContext t)
    {
        var model = new EipSlaveModel();
        model.Seed("Word", DataType.Int, 0);

        // 置 bit0：AND 清掉 bit0、OR 置上 bit0，其余位保持。
        var and = BitConverter.GetBytes(0xFFFFFFFEu);
        var or = BitConverter.GetBytes(0x00000001u);
        var set = CipMessage.ParseReply(EipSlaveHandler.Handle(
            model, CipMessage.BuildMaskedWrite(Tag("Word"), DataType.Int, and, or)));
        t.Ok(set.IsOk, "the masked write succeeds");
        t.Equal(1u, (uint)model.ValueAt("Word")!.AsNumber(), "bit0 is set");

        // 再置 bit2：bit0 必须保留，证明是读-改-写而不是整字覆盖。
        var and2 = BitConverter.GetBytes(0xFFFFFFFBu);
        var or2 = BitConverter.GetBytes(0x00000004u);
        CipMessage.ParseReply(EipSlaveHandler.Handle(
            model, CipMessage.BuildMaskedWrite(Tag("Word"), DataType.Int, and2, or2)));
        t.Equal(5u, (uint)model.ValueAt("Word")!.AsNumber(), "bit0 is preserved while bit2 is set");

        // 清 bit0：OR 0 且 AND 清 bit0，bit2 保留。
        var and3 = BitConverter.GetBytes(0xFFFFFFFEu);
        var or3 = new byte[4];
        CipMessage.ParseReply(EipSlaveHandler.Handle(
            model, CipMessage.BuildMaskedWrite(Tag("Word"), DataType.Int, and3, or3)));
        t.Equal(4u, (uint)model.ValueAt("Word")!.AsNumber(), "clearing bit0 leaves bit2 untouched");

        return Task.CompletedTask;
    }

    private static Task TemplateAndSymbolList(TestContext t)
    {
        var model = new EipSlaveModel();
        var members = new[]
        {
            new EipStructMemberDef("Count", DataType.Int, 0),
            new EipStructMemberDef("Speed", DataType.Float, 4),
            new EipStructMemberDef("Run", DataType.Bool, 8),
        };
        const ushort handle = 0x1234;
        model.SeedStruct("MyTag", handle, members, 12);
        model.SeedTemplate(handle, members, 12);

        // 结构体整体读：0x02A0 + u16 句柄 + 成员字节。
        var read = CipMessage.ParseReply(EipSlaveHandler.Handle(model, CipMessage.BuildReadTag(Tag("MyTag"), 1)));
        t.Ok(read.IsOk, "the struct tag reads successfully");
        t.Equal(0x02A0, BinaryPrimitives.ReadUInt16LittleEndian(read.Data.Span[..2]), "struct read answers the 0x02A0 marker");
        t.Equal(handle, BinaryPrimitives.ReadUInt16LittleEndian(read.Data.Span[2..4]), "the struct handle follows the marker");
        t.Equal(12, read.Data.Length - 4, "the member bytes are the structure size");

        // 模板：0x55 on Class 0x6C，属性块形态解析回三成员。
        var templateCip = EipCipDaq.BuildPaddedInstanceAttributeList(0x6C, handle, new ushort[] { 1, 2, 4, 5 });
        var templateReply = CipMessage.ParseReply(EipSlaveHandler.Handle(model, templateCip));
        t.Ok(templateReply.IsOk, "the template attribute list succeeds");
        var template = CipStructCodec.ParseTemplate(templateReply.Data.Span, handle);
        t.Equal(3, template.MemberCount, "the template reports three members");
        t.Equal(12, template.StructureSize, "the template reports the structure size");
        t.Equal("Count,Speed,Run", string.Join(',', template.Members.Select(m => m.Name)),
            "member names are carried in order");
        t.Equal(4, template.Members[1].BitOffset / 8, "Speed keeps its byte offset");

        // 符号枚举：0x55 on Class 0x6B，从实例 1 起回全部记录。
        model.SeedSymbol("Program:Main.Count", 1, CipTypes.DInt, SymbolExternalAccess.ReadWrite);
        model.SeedSymbol("Program:Main.Speed", 2, CipTypes.Real, SymbolExternalAccess.ReadOnly);
        var symbolCip = EipCipDaq.BuildPaddedInstanceAttributeList(
            0x6B, 1, new ushort[] { 1, 2, 3, 5, 6, 8, 10 });
        var symbolReply = CipMessage.ParseReply(EipSlaveHandler.Handle(model, symbolCip));
        t.Ok(symbolReply.IsOk, "the symbol attribute list succeeds");
        var nodes = CipSymbolBrowser.ParseInstanceAttributeList(0x6B, symbolReply.Data.Span, new CipSymbolTree());
        t.Equal(2, nodes.Count, "both symbols are enumerated");
        t.Equal("Program:Main.Count", nodes[0].Name, "symbol name is carried");
        t.Equal(SymbolExternalAccess.ReadWrite, nodes[0].Access, "access 0 maps to Read/Write");
        t.Equal(SymbolExternalAccess.ReadOnly, nodes[1].Access, "access 2 maps to Read Only");

        return Task.CompletedTask;
    }

    private static Task ForwardOpenAndUnitData(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Motor1.Run", DataType.Int, 42);
            await using var server = await StartTcpAsync(model);

            using var client = new TcpClient();
            await client.ConnectAsync(IPAddress.Loopback, server.Port, t.Ct);
            var stream = client.GetStream();

            var session = EipSession.ParseRegisterResponse(
                await ExchangeAsync(stream, EipSession.BuildRegisterRequest(), t.Ct));

            // ForwardOpen（经 SendRRData）：从站回 CID/Size/起始序号。
            var parameters = new ForwardOpenParams(
                Priority: 0, TimeTick: 0, OToTConnectionId: 0, TToOConnectionId: 0,
                OToTSize: 500, TToOSize: 500, TimeoutMultiplier: 5, TimeoutExponent: 8,
                VendorIdOrPin: 1,
                ConnectionPath: CipPath.SlotPortSegment(1, CipPath.Logical(2, 1)));
            var open = EipEncap.ParseForwardOpenResponse(await ExchangeAsync(
                stream, EipEncap.BuildForwardOpen(session.SessionHandle, 0, large: false, parameters), t.Ct));

            t.Ok(open.OToTConnectionId != 0, "the slave assigns a connection id");
            t.Equal(500u, open.OToTSize, "the negotiated packet size is echoed");
            t.Equal((ushort)1, open.SequenceNumber, "the starting sequence is 1");

            // SendUnitData：序号原样回显，CIP 载荷照常服务。
            var seq = open.SequenceNumber;
            var unitRead = EipEncap.BuildSendUnitData(
                session.SessionHandle, 0, open.OToTConnectionId, seq,
                CipMessage.BuildReadTag(Tag("Motor1.Run"), 1));
            var unitReply = await ExchangeAsync(stream, unitRead, t.Ct);

            t.Equal(EipConstants.CmdSendUnitData, EipEncap.ParseHeader(unitReply).Command,
                "the reply comes back on SendUnitData");
            t.Ok(EipEncap.TryGetUnitDataSequence(unitReply, out var echoed), "the reply carries a sequence");
            t.Equal(seq, echoed, "the slave echoes the request sequence");
            var unitCip = CipMessage.ParseReply(EipEncap.CipPayloadOf(unitReply, connected: true));
            t.Ok(unitCip.IsOk, "the connected read succeeds");
            t.Equal(42, BitConverter.ToInt32(CipMessage.SplitReadData(unitCip.Data).ValueBytes.Span[..4]),
                "the connected read returns the tag value");

            // 故障注入：先回一条 stale 序号帧，再回正确帧。驱动必须跳过 stale。
            server.MisdirectReplies = 1;
            var staleSeq = (ushort)(seq + 1);
            var staleRequest = EipEncap.BuildSendUnitData(
                session.SessionHandle, 0, open.OToTConnectionId, staleSeq,
                CipMessage.BuildReadTag(Tag("Motor1.Run"), 1));

            await stream.WriteAsync(staleRequest, t.Ct);
            var firstFrame = await ReadFrameAsync(stream, t.Ct);
            var secondFrame = await ReadFrameAsync(stream, t.Ct);

            t.Ok(EipEncap.TryGetUnitDataSequence(firstFrame, out var firstSeq), "the stale frame carries a sequence");
            t.Ok(firstSeq != staleSeq, "the injected frame has a mismatched sequence");
            t.Ok(EipEncap.TryGetUnitDataSequence(secondFrame, out var secondSeq), "the good frame carries a sequence");
            t.Equal(staleSeq, secondSeq, "the good frame echoes the request sequence");
        });
    }

    private static async Task<byte[]> ReadFrameAsync(NetworkStream stream, CancellationToken ct)
    {
        var header = new byte[EipConstants.HeaderSize];
        await ReadExactlyAsync(stream, header, ct);
        var length = EipEncap.DataLength(header);
        var frame = new byte[EipConstants.HeaderSize + length];
        header.CopyTo(frame, 0);
        if (length > 0) await ReadExactlyAsync(stream, frame.AsMemory(EipConstants.HeaderSize), ct);
        return frame;
    }

    private static Task RunAsync(Func<Task> body) => body();
}