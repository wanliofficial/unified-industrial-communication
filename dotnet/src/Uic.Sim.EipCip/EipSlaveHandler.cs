using System.Buffers.Binary;
using System.Text;
using Uic.Codec.EipCip;

namespace Uic.Sim.EipCip;

/// <summary>
/// 把一条裸 CIP 报文变成裸 CIP 响应。纯函数：给定请求与内存模型返回字节，不碰套接字——
/// 与 <c>McSlaveHandler</c>/<c>ModbusSlaveHandler</c> 同一种分层，便于单测直接比对字节。
///
/// 只覆盖驱动实际会发的服务：ReadTag / WriteTag / GetAttributesAll / GetAttributesSingle /
/// MultipleService(0x0A) / 分片读写(0x52/0x53) / ReadModifyWrite(0x4E) / 模板(0x6C) /
/// 符号列表(0x6B) / 属性列表(0x55)。其余服务回 <c>0x08</c>（service not supported）；路径解析失败回 <c>0x04</c>。
/// </summary>
public static class EipSlaveHandler
{
    private const ushort StatusOk = 0x0000;
    private const ushort StatusParameterError = 0x03;
    private const ushort StatusPathSegmentError = 0x04;
    private const ushort StatusPathDestinationUnknown = 0x05;
    private const ushort StatusInvalidAttributeValue = 0x09;
    private const ushort StatusNoResource = 0x02;
    private const ushort StatusPartialTransfer = 0x06;

    private const byte SegmentClass = 0x20;
    private const byte SegmentInstance = 0x24;
    private const byte SegmentAttribute = 0x30;
    private const byte SegmentDataSymbol = 0x91;
    private const byte SegmentBit = 0x00;

    private const byte ServiceReadTag = 0x4C;
    private const byte ServiceReadTagFragmented = 0x52;
    private const byte ServiceWriteTag = 0x4D;
    private const byte ServiceWriteTagFragmented = 0x53;
    private const byte ServiceMaskedWrite = 0x4E;
    private const byte ServiceMultipleService = 0x0A;
    private const byte ServiceGetAttributeList = 0x55;
    private const byte ServiceGetAttributesAll = 0x01;
    private const byte ServiceGetAttributesSingle = 0x0E;

    private const ushort StructWithHandle = 0x02A0;
    private const ushort BoolType = 0xC1;

    /// <summary>
    /// 带连接状态的处理（供 TCP 从站的 SendRRData 承载 ForwardOpen 用）。从站对 ForwardOpen
    /// 的应答是固定的成功响应 + 协商的 CID + 请求里的 Size + 起始序号 1；驱动按回包里的
    /// 起始序号递增发 SendUnitData。
    /// </summary>
    public static byte[] HandleWithConnection(EipSlaveModel model, ReadOnlySpan<byte> cip, EipConnectionState state)
    {
        if (cip.Length < 1) return Reply(0x00, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var large = cip[0] == 0x5B;
        if (cip[0] != 0x54 && !large)
            return Handle(model, cip); // SendUnitData 承载的其它 CIP 报文按普通服务处理

        // 故障注入：拒绝大包协商，驱动必须回退标准 ForwardOpen。
        if (large && state.RejectLargeForwardOpen)
            return Reply(cip[0], 0x08, ReadOnlySpan<byte>.Empty);

        // 请求：service + 32B 参数 + 1B pathSize + path。Size 在参数偏移 15（标准 2B / 大包 4B）。
        if (cip.Length < 1 + 32) return Reply(cip[0], StatusParameterError, ReadOnlySpan<byte>.Empty);
        var size = large
            ? (int)BinaryPrimitives.ReadUInt32LittleEndian(cip.Slice(1 + 15, 4))
            : BinaryPrimitives.ReadUInt16LittleEndian(cip.Slice(1 + 15, 2));

        state.ConnectionId = state.ConnectionId == 0
            ? 0x01020304u
            : state.ConnectionId;
        state.PacketSize = size;
        state.Sequence = 1;
        state.ResyncSequence = 1;

        // 回包数据：O→T CID / T→O CID / O→T Size / T→O Size / 起始序号。
        var header = new byte[large ? 18 : 14];
        BinaryPrimitives.WriteUInt32LittleEndian(header.AsSpan(0, 4), state.ConnectionId);
        BinaryPrimitives.WriteUInt32LittleEndian(header.AsSpan(4, 4), state.ConnectionId);
        if (large)
        {
            BinaryPrimitives.WriteUInt32LittleEndian(header.AsSpan(8, 4), (uint)size);
            BinaryPrimitives.WriteUInt32LittleEndian(header.AsSpan(12, 4), (uint)size);
            BinaryPrimitives.WriteUInt16LittleEndian(header.AsSpan(16, 2), state.Sequence);
        }
        else
        {
            BinaryPrimitives.WriteUInt16LittleEndian(header.AsSpan(8, 2), (ushort)size);
            BinaryPrimitives.WriteUInt16LittleEndian(header.AsSpan(10, 2), (ushort)size);
            BinaryPrimitives.WriteUInt16LittleEndian(header.AsSpan(12, 2), state.Sequence);
        }

        return Reply(cip[0], StatusOk, header);
    }

    /// <summary>把一条裸 CIP 请求变成裸 CIP 响应。</summary>
    public static byte[] Handle(EipSlaveModel model, ReadOnlySpan<byte> cip)
    {
        if (cip.Length < 2) return Reply(0x00, StatusParameterError, ReadOnlySpan<byte>.Empty);
        var service = cip[0];
        var pathSize = cip[1];
        var headerLen = 2 + pathSize * 2;
        if (cip.Length < headerLen) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var path = cip.Slice(2, pathSize * 2);

        if (service is ServiceReadTag or ServiceReadTagFragmented or ServiceWriteTag
            or ServiceWriteTagFragmented or ServiceGetAttributesAll or ServiceGetAttributesSingle)
            Interlocked.Increment(ref model.RequestCount);

        // 对象服务（Identity 属性）走逻辑路径解析，标签服务保留原始字节路径。
        if (service is ServiceGetAttributesAll or ServiceGetAttributesSingle)
        {
            if (!TryParsePath(path, out var objectPath, out _))
                return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);
            return service == ServiceGetAttributesAll
                ? GetAttributesAll(model, service, objectPath)
                : GetAttributesSingle(model, service, objectPath);
        }

        return service switch
        {
            ServiceReadTag => ReadTag(model, service, path, cip[headerLen..]),
            ServiceReadTagFragmented => ReadTagFragmented(model, service, path, cip[headerLen..]),
            ServiceWriteTag => WriteTag(model, service, path, cip[headerLen..]),
            ServiceWriteTagFragmented => WriteTagFragmented(model, service, path, cip[headerLen..]),
            ServiceMaskedWrite => MaskedWrite(model, service, path, cip[headerLen..]),
            ServiceMultipleService => MultipleService(model, service, path, cip[headerLen..]),
            ServiceGetAttributeList => GetAttributeList(model, service, path, cip[headerLen..]),
            _ => Reply(service, 0x08, ReadOnlySpan<byte>.Empty),
        };
    }

    // ── ReadTag ─────────────────────────────────────────────────────────

    private static byte[] ReadTag(EipSlaveModel model, byte service, ReadOnlySpan<byte> path, ReadOnlySpan<byte> body)
    {
        if (!TryParsePath(path, out var parsed, out var bit))
            return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);

        if (!parsed.IsTag)
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        // 位读取：host 必须是 DINT/DWORD（4 字节），回 typeCode(BOOL) + 1 字节值；CIP 读回包必带类型码。
        if (bit >= 0)
        {
            if (!model.TryGet(parsed.TagPath!, out var hostTag) || hostTag.Bytes.Length < 4)
                return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);
            var mask = 1u << bit;
            var value = (BinaryPrimitives.ReadUInt32LittleEndian(hostTag.Bytes) & mask) != 0 ? 1 : 0;
            var bitData = new byte[3];
            BinaryPrimitives.WriteUInt16LittleEndian(bitData.AsSpan(0, 2), BoolType);
            bitData[2] = (byte)value;
            return Reply(service, StatusOk, bitData);
        }

        // 结构体整体读：回 0x02A0 + u16 handle + 成员字节（驱动随后按 handle 取模板）。
        if (model.TryGetStruct(parsed.TagPath!, out var structTag))
        {
            var structData = new byte[4 + structTag.Bytes.Length];
            BinaryPrimitives.WriteUInt16LittleEndian(structData.AsSpan(0, 2), StructWithHandle);
            BinaryPrimitives.WriteUInt16LittleEndian(structData.AsSpan(2, 2), structTag.Handle);
            structTag.Bytes.CopyTo(structData.AsSpan(4));
            return Reply(service, StatusOk, structData);
        }

        if (body.Length < 2) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);
        var elements = BinaryPrimitives.ReadUInt16LittleEndian(body[0..2]);
        if (elements == 0) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        if (!model.TryGet(parsed.TagPath!, out var tag))
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        // 请求超过标签实际的元素数即参数错，而不是把数组尾巴补 0。
        if (elements > tag.Elements)
            return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var size = CipTypes.SizeOf(tag.Type) * elements;
        var result = new byte[2 + size];
        BinaryPrimitives.WriteUInt16LittleEndian(result.AsSpan(0, 2), CipTypes.CodeFor(tag.Type));
        tag.Bytes.AsSpan(0, size).CopyTo(result.AsSpan(2));
        return Reply(service, StatusOk, result);
    }

    // ── ReadTagFragmented（0x52）────────────────────────────────────────

    private static byte[] ReadTagFragmented(EipSlaveModel model, byte service, ReadOnlySpan<byte> path, ReadOnlySpan<byte> body)
    {
        if (!TryParsePath(path, out var parsed, out var bit) || !parsed.IsTag)
            return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);
        if (body.Length < 6) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var byteOffset = (int)BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(0, 4));
        var elements = BinaryPrimitives.ReadUInt16LittleEndian(body.Slice(4, 2));

        if (bit >= 0)
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        if (model.TryGetStruct(parsed.TagPath!, out _))
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty); // 结构体不分片

        if (!model.TryGet(parsed.TagPath!, out var tag))
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        if (byteOffset < 0 || byteOffset > tag.Bytes.Length)
            return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var width = EipSlaveModel.TypeWidth(tag.Type);
        var available = (tag.Bytes.Length - byteOffset) / width;
        var count = Math.Min(elements, available);

        var data = new byte[2 + count * width];
        BinaryPrimitives.WriteUInt16LittleEndian(data.AsSpan(0, 2), CipTypes.CodeFor(tag.Type));
        Array.Copy(tag.Bytes, byteOffset, data, 2, count * width);

        // 数据未取完：回 partial transfer（驱动据此续读）。
        var status = byteOffset + count * width < tag.Bytes.Length ? StatusPartialTransfer : StatusOk;
        return Reply(service, status, data);
    }

    // ── WriteTag ────────────────────────────────────────────────────────

    private static byte[] WriteTag(EipSlaveModel model, byte service, ReadOnlySpan<byte> path, ReadOnlySpan<byte> body)
    {
        if (!TryParsePath(path, out var parsed, out var bit))
            return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);
        if (!parsed.IsTag)
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);
        if (bit >= 0)
            return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty); // 位写走 0x4E

        // 结构体整体写：typeCode 0x02A0 + u16 元素数 + u16 句柄 + 成员字节。
        // 驱动按 CIP WriteTag 口径组帧（BuildWriteTagStruct），故成员字节在 typeCode/元素数/句柄之后。
        if (body.Length >= 6 && BinaryPrimitives.ReadUInt16LittleEndian(body.Slice(0, 2)) == StructWithHandle)
        {
            if (!model.TryGetStruct(parsed.TagPath!, out _))
                return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);
            if (!model.TryUpdateStruct(parsed.TagPath!, body.Slice(6).ToArray()))
                return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);
            return Reply(service, StatusOk, ReadOnlySpan<byte>.Empty);
        }

        if (body.Length < 4) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);
        var typeCode = BinaryPrimitives.ReadUInt16LittleEndian(body.Slice(0, 2));
        var elements = BinaryPrimitives.ReadUInt16LittleEndian(body.Slice(2, 2));

        try
        {
            var type = CipTypes.DataTypeFor(typeCode);
            if (!model.TryGet(parsed.TagPath!, out var tag) || tag.Type != type)
                return Reply(service, StatusInvalidAttributeValue, ReadOnlySpan<byte>.Empty);
            if (elements != tag.Elements)
                return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

            var needed = CipTypes.SizeOf(type) * elements;
            if (body.Length < 4 + needed)
                return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

            model.Set(parsed.TagPath!, tag with { Bytes = body.Slice(4, needed).ToArray() });
            return Reply(service, StatusOk, ReadOnlySpan<byte>.Empty);
        }
        catch (Uic.Driver.DriverException)
        {
            return Reply(service, StatusInvalidAttributeValue, ReadOnlySpan<byte>.Empty);
        }
    }

    // ── WriteTagFragmented（0x53）───────────────────────────────────────

    private static byte[] WriteTagFragmented(EipSlaveModel model, byte service, ReadOnlySpan<byte> path, ReadOnlySpan<byte> body)
    {
        if (!TryParsePath(path, out var parsed, out var bit) || !parsed.IsTag)
            return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);
        if (bit >= 0) return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);
        if (body.Length < 8) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var typeCode = BinaryPrimitives.ReadUInt16LittleEndian(body.Slice(0, 2));
        var elements = BinaryPrimitives.ReadUInt16LittleEndian(body.Slice(2, 2));
        var byteOffset = (int)BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(4, 4));
        var values = body.Slice(8);

        try
        {
            var type = CipTypes.DataTypeFor(typeCode);
            if (!model.TryGet(parsed.TagPath!, out var tag) || tag.Type != type)
                return Reply(service, StatusInvalidAttributeValue, ReadOnlySpan<byte>.Empty);

            var width = CipTypes.SizeOf(type);
            var needed = elements * width;
            if (values.Length < needed)
                return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);
            if (byteOffset < 0 || byteOffset + needed > tag.Bytes.Length)
                return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

            var buffer = tag.Bytes.ToArray();
            Array.Copy(values.ToArray(), 0, buffer, byteOffset, needed);
            model.Set(parsed.TagPath!, tag with { Bytes = buffer });
            return Reply(service, StatusOk, ReadOnlySpan<byte>.Empty);
        }
        catch (Uic.Driver.DriverException)
        {
            return Reply(service, StatusInvalidAttributeValue, ReadOnlySpan<byte>.Empty);
        }
    }

    // ── ReadModifyWrite（0x4E）──────────────────────────────────────────

    private static byte[] MaskedWrite(EipSlaveModel model, byte service, ReadOnlySpan<byte> path, ReadOnlySpan<byte> body)
    {
        if (!TryParsePath(path, out var parsed, out var bit))
            return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);
        if (!parsed.IsTag)
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);
        if (body.Length < 8) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var andMask = BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(0, 4));
        var orMask = BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(4, 4));

        if (!model.TryGet(parsed.TagPath!, out var tag) || tag.Bytes.Length < 4)
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        var buffer = tag.Bytes.ToArray();
        var old = BinaryPrimitives.ReadUInt32LittleEndian(buffer);
        var updated = (old & andMask) | (orMask & ~andMask);
        BinaryPrimitives.WriteUInt32LittleEndian(buffer, updated);
        model.Set(parsed.TagPath!, tag with { Bytes = buffer });
        return Reply(service, StatusOk, ReadOnlySpan<byte>.Empty);
    }

    // ── MultipleService（0x0A）──────────────────────────────────────────

    private static byte[] MultipleService(EipSlaveModel model, byte service, ReadOnlySpan<byte> path, ReadOnlySpan<byte> body)
    {
        if (path.Length != 0) return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);
        if (body.Length < 2) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var count = BinaryPrimitives.ReadUInt16LittleEndian(body);
        var replies = new List<byte[]>();
        var o = 2;

        for (var i = 0; i < count; i++)
        {
            if (o + 2 > body.Length) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);
            var len = BinaryPrimitives.ReadUInt16LittleEndian(body.Slice(o, 2));
            o += 2;
            if (o + len > body.Length) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

            var embedded = body.Slice(o, len).ToArray();
            o += len;
            replies.Add(Handle(model, embedded));
        }

        // 每项：status(UINT) + byteCount(UINT) + 内嵌回包的数据段（剥掉 4 字节 CIP 头）。
        var payload = new List<byte>();
        payload.AddRange(BitConverter.GetBytes((ushort)replies.Count));
        foreach (var reply in replies)
        {
            var status = reply.Length >= 4 ? BinaryPrimitives.ReadUInt16LittleEndian(reply.AsSpan(2, 2)) : (ushort)0;
            var dataLen = Math.Max(0, reply.Length - 4);
            payload.AddRange(BitConverter.GetBytes(status));
            payload.AddRange(BitConverter.GetBytes((ushort)dataLen));
            if (dataLen > 0) payload.AddRange(reply.AsSpan(4, dataLen));
        }

        return Reply(service, StatusOk, payload.ToArray());
    }

    // ── GetAttributeList（0x55）─────────────────────────────────────────

    /// <summary>
    /// 0x55 Get_Instance_Attribute_List：Class 0x6C = 结构模板，Class 0x6B = 符号实例枚举。
    /// 驱动两类请求走同一个服务码，靠路径里的 Class 分流。
    /// </summary>
    private static byte[] GetAttributeList(EipSlaveModel model, byte service, ReadOnlySpan<byte> path, ReadOnlySpan<byte> body)
    {
        if (!TryParsePath(path, out var parsed, out _) || parsed.IsTag)
            return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);

        if (parsed.Class == 0x6C)
            return TemplateReply(model, service, (ushort)parsed.Instance);

        if (parsed.Class != 0x6B)
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        return SymbolInstanceList(model, service, parsed.Instance);
    }

    // ── Symbol Instance List（0x6B，经 0x55 属性列表回包）──────────────

    /// <summary>
    /// 符号实例枚举：从起始实例号起逐条回记录（无 count 前缀）。
    /// 单实例布局：UDINT 实例号 / UINT 名字长度 + 名字 / UINT 类型 / UDINT×5 地址字段 /
    /// UDINT 维度3 / USINT 外部访问。驱动按最后实例号 +1 继续分页。
    /// </summary>
    private static byte[] SymbolInstanceList(EipSlaveModel model, byte service, int start)
    {
        if (start < 1) start = 1;

        var data = new List<byte>();
        var wrote = 0;
        foreach (var symbol in model.Symbols.Values
                     .Where(s => s.InstanceId >= start)
                     .OrderBy(s => s.InstanceId))
        {
            var nameBytes = Encoding.ASCII.GetBytes(symbol.Name);
            data.AddRange(BitConverter.GetBytes((uint)symbol.InstanceId));
            data.AddRange(BitConverter.GetBytes((ushort)nameBytes.Length));
            data.AddRange(nameBytes);
            data.AddRange(BitConverter.GetBytes(symbol.TypeCode));
            data.AddRange(new byte[24]); // 地址字段 5×UDINT + 维度3（4B）
            data.Add((byte)(symbol.Access switch
            {
                SymbolExternalAccess.ReadWrite => 0,
                SymbolExternalAccess.ReadOnly => 2,
                SymbolExternalAccess.None => 3,
                _ => 0xFF,
            }));
            wrote++;
        }

        if (wrote == 0)
            return Reply(service, StatusOk, ReadOnlySpan<byte>.Empty);

        return Reply(service, StatusOk, data.ToArray());
    }

    // ── Template（0x6C，经 0x55 属性列表回包）────────────────────────────

    /// <summary>
    /// 结构模板回包，属性块形态：UINT 属性数 + 每项(UINT 属性号, UINT 状态, 值)。
    /// 属性 1=句柄、2=成员数、4=模板大小(字)、5=结构大小；随后 MemberCount×8B 成员项与 NUL 分隔名字串。
    /// 与 <c>CipStructCodec.ParseTemplate</c> 的属性块分支同一口径。
    /// </summary>
    private static byte[] TemplateReply(EipSlaveModel model, byte service, ushort handle)
    {
        if (!model.TryGetTemplate(handle, out var definition))
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        var members = definition.Members;
        var structureSize = definition.StructureSize;

        var data = new List<byte>();
        data.AddRange(BitConverter.GetBytes((ushort)4));          // 属性数
        data.AddRange(BitConverter.GetBytes((ushort)1));          // 属性 1：结构句柄
        data.AddRange(BitConverter.GetBytes((ushort)0));          // 状态
        data.AddRange(BitConverter.GetBytes(handle));
        data.AddRange(BitConverter.GetBytes((ushort)2));          // 属性 2：成员数
        data.AddRange(BitConverter.GetBytes((ushort)0));
        data.AddRange(BitConverter.GetBytes((ushort)members.Length));
        data.AddRange(BitConverter.GetBytes((ushort)4));          // 属性 4：模板大小（字）
        data.AddRange(BitConverter.GetBytes((ushort)0));
        data.AddRange(BitConverter.GetBytes((uint)(structureSize * 2)));
        data.AddRange(BitConverter.GetBytes((ushort)5));          // 属性 5：结构大小
        data.AddRange(BitConverter.GetBytes((ushort)0));
        data.AddRange(BitConverter.GetBytes((uint)structureSize));

        var info = new byte[2];
        var rawType = new byte[2];
        var offset = new byte[4];
        foreach (var m in members)
        {
            var typeCode = m.Type == DataType.Bool
                ? CipTypes.CodeFor(DataType.Bool)
                : CipTypes.CodeFor(m.Type);
            BinaryPrimitives.WriteUInt16LittleEndian(info, (ushort)(m.Type == DataType.Bool ? 1 : 0));
            BinaryPrimitives.WriteUInt16LittleEndian(rawType, typeCode);
            BinaryPrimitives.WriteUInt32LittleEndian(offset, (uint)m.Offset);
            data.AddRange(info);
            data.AddRange(rawType);
            data.AddRange(offset);
        }

        var names = new List<string> { "MyUDT" };
        names.AddRange(members.Select(m => m.Name));
        data.AddRange(Encoding.ASCII.GetBytes(string.Join('\0', names) + '\0'));

        return Reply(service, StatusOk, data.ToArray());
    }

    private static byte[] GetAttributesAll(EipSlaveModel model, byte service, EipPath path)
    {
        if (path.IsTag || path.Class != 1 || path.Instance != 1)
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        return Reply(service, StatusOk, model.IdentityBytes());
    }

    private static byte[] GetAttributesSingle(EipSlaveModel model, byte service, EipPath path)
    {
        if (path.IsTag || path.Class != 1 || path.Instance != 1)
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        if (!model.TryIdentityAttribute(path.Attribute, out var bytes))
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        return Reply(service, StatusOk, bytes);
    }

    // ── 路径解析（CipPath 的逆过程）──────────────────────────────────────

    private readonly record struct EipPath(bool IsTag, string? TagPath, int Class, int Instance, int Attribute);

    /// <summary>
    /// 解析路径段：<c>0x91</c> 数据段还原成点号连接的标签名，<c>0x20/0x24/0x30</c>
    /// 逻辑段还原成 Class/Instance/Attribute，<c>0x00</c> 位段还原成位号。
    /// 任何一段越界或形态不认识即整体拒绝——半条路径比「猜一个目标」更危险。
    /// </summary>
    private static bool TryParsePath(ReadOnlySpan<byte> path, out EipPath parsed, out int bit)
    {
        parsed = default;
        bit = -1;
        if (path.Length == 0) return false;

        var parts = new List<string>();
        var classId = 0;
        var instance = 0;
        var attribute = 0;

        var i = 0;
        while (i < path.Length)
        {
            // EPATH 以 16 位字为单位，奇数长路径末尾会补一个 0x00 对齐字节。
            if (i == path.Length - 1 && path[i] == 0x00)
            {
                i++;
                break;
            }

            var type = path[i];

            if (type == SegmentDataSymbol)
            {
                if (i + 2 > path.Length) return false;
                var len = path[i + 1];
                if (i + 2 + len > path.Length) return false;

                var name = Encoding.ASCII.GetString(path.Slice(i + 2, len));
                if (name.Length == 0) return false;
                parts.Add(name);

                i += 2 + len;
                if (len % 2 != 0) i++; // 奇数长补一个对齐字节
                continue;
            }

            if (type == SegmentBit)
            {
                if (i + 2 > path.Length) return false;
                bit = path[i + 1];
                i += 2;
                continue;
            }

            var segment = (byte)(type & 0xFC);
            var format = type & 0x03;
            var width = format switch { 0 => 1, 1 => 2, 3 => 4, _ => -1 };
            if (width < 0 || i + 1 + width > path.Length) return false;

            var value = format switch
            {
                0 => path[i + 1],
                1 => BinaryPrimitives.ReadUInt16LittleEndian(path.Slice(i + 1, 2)),
                _ => (int)BinaryPrimitives.ReadUInt32LittleEndian(path.Slice(i + 1, 4)),
            };

            switch (segment)
            {
                case SegmentClass: classId = value; break;
                case SegmentInstance: instance = value; break;
                case SegmentAttribute: attribute = value; break;
                default: return false;
            }

            i += 1 + width;
        }

        if (i != path.Length) return false;
        if (parts.Count > 0 && (classId != 0 || instance != 0 || attribute != 0)) return false;

        parsed = parts.Count > 0
            ? new EipPath(true, string.Join('.', parts), 0, 0, 0)
            : new EipPath(false, null, classId, instance, attribute);
        return true;
    }

    // ── 回包 ────────────────────────────────────────────────────────────

    /// <summary>回包：service|0x80 + 保留 + status(1) + 附加状态尺寸(0) + 数据。</summary>
    private static byte[] Reply(byte service, ushort status, ReadOnlySpan<byte> data)
    {
        var reply = new byte[4 + data.Length];
        reply[0] = (byte)(service | CipService.ReplyBit);
        reply[1] = 0;
        reply[2] = (byte)status;
        reply[3] = 0;
        data.CopyTo(reply.AsSpan(4));
        return reply;
    }
}
