using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>CIP 服务码（§2.2）。</summary>
public static class CipService
{
    public const byte ReadTag = 0x4C;
    public const byte ReadTagFragmented = 0x52;
    public const byte WriteTag = 0x4D;
    public const byte WriteTagFragmented = 0x53;
    public const byte GetAttributesAll = 0x01;
    public const byte GetAttributesSingle = 0x0E;

    // Wave2 批量/位寻址（冻结契约 §4）
    public const byte MultipleService = 0x0A;
    public const byte ReadModifyWrite = 0x4E;
    public const byte GetInstanceAttributeList = 0x55;

    /// <summary>响应服务码 = 请求服务码 | 0x80。</summary>
    public const byte ReplyBit = 0x80;
}

/// <summary>MultipleService 响应里的单个内嵌结果：保留原始 status，不因首项失败丢其余项。</summary>
public readonly record struct EmbeddedReply(ushort Status, ReadOnlyMemory<byte> Data);

/// <summary>解析后的 CIP 响应头 + 数据。</summary>
public readonly record struct CipReply(byte Service, ushort Status, int AdditionalStatusWords, ReadOnlyMemory<byte> Data)
{
    public bool IsOk => Status == 0x00;
}

/// <summary>
/// CIP 报文组帧与拆帧（§2.2）。只处理「服务码 + 路径 + 服务参数」这一段有效载荷；
/// 封装（24B 头 / SendRRData / UCMM）在 <see cref="EipEncap"/>，值字节序在 <c>ValueCodec</c>。
///
/// 报文口径照 pycomm3 的 TagServiceRequestPacket 钉死：
/// ReadTag  = service + pathSize + path + UINT(elements)
/// WriteTag = service + pathSize + path + UINT(typeCode) + UINT(elements) + valueBytes
/// </summary>
public static class CipMessage
{
    /// <summary>ReadTag（0x4C）请求报文。</summary>
    public static byte[] BuildReadTag(EipTarget target, int elements)
    {
        var path = PathFor(target);
        return BuildTagService(CipService.ReadTag, path, elements, ReadOnlySpan<byte>.Empty, typeCode: 0);
    }

    /// <summary>WriteTag（0x4D）请求报文。</summary>
    public static byte[] BuildWriteTag(EipTarget target, DataType type, ReadOnlySpan<byte> values, int elements)
    {
        var path = PathFor(target);
        var typeCode = CipTypes.CodeFor(type);
        return BuildTagService(CipService.WriteTag, path, elements, values, typeCode);
    }

    /// <summary>GetAttributesAll（0x01）：逻辑段 Class + Instance。</summary>
    public static byte[] BuildGetAttributesAll(int classId, int instanceId)
    {
        var path = CipPath.Logical(classId, instanceId);
        return BuildServiceOnly(CipService.GetAttributesAll, path);
    }

    /// <summary>GetAttributesSingle（0x0E）：逻辑段 Class + Instance + Attribute。</summary>
    public static byte[] BuildGetAttributesSingle(int classId, int instanceId, int attributeId)
    {
        var path = CipPath.Logical(classId, instanceId, attributeId);
        return BuildServiceOnly(CipService.GetAttributesSingle, path);
    }

    // ---- Wave2 批量打包 / 分片 / 位寻址（冻结契约 §4）----

    /// <summary>
    /// MultipleService（0x0A）请求：service + pathSize(0) + serviceCount(UINT) +
    /// 每项 [byteCount(UINT) + 完整内嵌请求(service+path+params)]。纯函数、小端。
    /// </summary>
    public static byte[] BuildMultipleService(IReadOnlyList<ReadOnlyMemory<byte>> embeddedRequests)
    {
        if (embeddedRequests is null)
            throw DriverException.Address(EipConstants.ProtocolName, "multiple_service", "embedded requests are null");
        if (embeddedRequests.Count > ushort.MaxValue)
            throw DriverException.Address(
                EipConstants.ProtocolName, "multiple_service",
                $"service count {embeddedRequests.Count} exceeds the 16-bit field");
        foreach (var req in embeddedRequests)
            if (req.Length > ushort.MaxValue)
                throw DriverException.Address(
                    EipConstants.ProtocolName, "multiple_service",
                    $"embedded request is {req.Length} bytes, exceeds the 16-bit byte-count field");

        var head = 1 + 1 + 2; // service + pathSize + count
        var total = head + embeddedRequests.Count * 2 + embeddedRequests.Sum(r => r.Length);
        var msg = new byte[total];
        var o = 0;
        msg[o++] = CipService.MultipleService;
        msg[o++] = 0;                                                     // 外层无请求路径
        BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), (ushort)embeddedRequests.Count); o += 2;
        foreach (var req in embeddedRequests)
        {
            BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), (ushort)req.Length); o += 2;
            req.Span.CopyTo(msg.AsSpan(o));
            o += req.Length;
        }
        return msg;
    }

    /// <summary>
    /// 拆 MultipleService 响应：data 起头是 serviceCount(UINT)，其后每项
    /// status(UINT) + byteCount(UINT) + data。逐项保留 status，首项失败不影响后续项解析。
    /// </summary>
    public static IReadOnlyList<EmbeddedReply> ParseMultipleServiceReply(ReadOnlyMemory<byte> replyData)
    {
        var d = replyData.Span;
        if (d.Length < 2)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "multiple_service",
                $"reply carries {d.Length} bytes, shorter than the 2-byte service count");
        var count = BinaryPrimitives.ReadUInt16LittleEndian(d[0..2]);
        var o = 2;
        var replies = new List<EmbeddedReply>(count);
        for (var i = 0; i < count; i++)
        {
            if (d.Length < o + 4)
                throw DriverException.ProtocolError(
                    EipConstants.ProtocolName, "multiple_service",
                    $"embedded reply {i} is truncated before its status/byte-count");
            var status = BinaryPrimitives.ReadUInt16LittleEndian(d[o..(o + 2)]);
            o += 2;
            var byteCount = BinaryPrimitives.ReadUInt16LittleEndian(d[o..(o + 2)]);
            o += 2;
            if (d.Length < o + byteCount)
                throw DriverException.ProtocolError(
                    EipConstants.ProtocolName, "multiple_service",
                    $"embedded reply {i} declares {byteCount} data bytes but only {d.Length - o} remain");
            replies.Add(new EmbeddedReply(status, replyData.Slice(o, byteCount)));
            o += byteCount;
        }
        return replies;
    }

    /// <summary>ReadTagFragmented（0x52）：service + pathSize + path + byteOffset(UDINT) + elements(UINT)。</summary>
    public static byte[] BuildReadTagFragmented(EipTarget target, int elements, uint byteOffset)
    {
        var path = PathFor(target);
        var size = CipPath.WordSize(path);
        if (elements < 0 || elements > ushort.MaxValue)
            throw DriverException.Address(
                EipConstants.ProtocolName, "read_tag_fragmented",
                $"element count {elements} is outside the 16-bit field");

        var msg = new byte[1 + 1 + path.Length + 4 + 2];
        var o = 0;
        msg[o++] = CipService.ReadTagFragmented;
        msg[o++] = size;
        path.CopyTo(msg.AsSpan(o));
        o += path.Length;
        BinaryPrimitives.WriteUInt32LittleEndian(msg.AsSpan(o), byteOffset);
        o += 4;
        BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), (ushort)elements);
        return msg;
    }

    /// <summary>
    /// WriteTagFragmented（0x53）：service + pathSize + path + typeCode(UINT) +
    /// elements(UINT) + byteOffset(UDINT) + valueBytes。
    /// </summary>
    public static byte[] BuildWriteTagFragmented(
        EipTarget target, DataType type, uint byteOffset, ReadOnlySpan<byte> values, int elements)
    {
        var path = PathFor(target);
        var size = CipPath.WordSize(path);
        var typeCode = CipTypes.CodeFor(type);
        if (elements < 0 || elements > ushort.MaxValue)
            throw DriverException.Address(
                EipConstants.ProtocolName, "write_tag_fragmented",
                $"element count {elements} is outside the 16-bit field");

        var head = 1 + 1 + path.Length + 2 + 2 + 4;
        var msg = new byte[head + values.Length];
        var o = 0;
        msg[o++] = CipService.WriteTagFragmented;
        msg[o++] = size;
        path.CopyTo(msg.AsSpan(o));
        o += path.Length;
        BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), typeCode);
        o += 2;
        BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), (ushort)elements);
        o += 2;
        BinaryPrimitives.WriteUInt32LittleEndian(msg.AsSpan(o), byteOffset);
        o += 4;
        values.CopyTo(msg.AsSpan(o));
        return msg;
    }

    /// <summary>
    /// ReadModifyWrite / MaskedWrite（0x4E）：service + pathSize + path + AND mask + OR mask。
    /// <paramref name="type"/> 决定掩码字节宽度（调用方按掩码的 CIP 类型传，如 DINT 掩码传 Int），
    /// 两掩码宽度不一致当场报 Address，避免写进错误量级的位。
    /// </summary>
    public static byte[] BuildMaskedWrite(
        EipTarget target, DataType type, ReadOnlySpan<byte> andMask, ReadOnlySpan<byte> orMask)
    {
        var path = PathFor(target);
        var size = CipPath.WordSize(path);
        var width = CipTypes.SizeOf(type);
        if (andMask.Length != width || orMask.Length != width)
            throw DriverException.Address(
                EipConstants.ProtocolName, "masked_write",
                $"AND/OR masks must both be {width} bytes for {type}; got {andMask.Length}/{orMask.Length}");

        var msg = new byte[2 + path.Length + width * 2];
        var o = 0;
        msg[o++] = CipService.ReadModifyWrite;
        msg[o++] = size;
        path.CopyTo(msg.AsSpan(o));
        o += path.Length;
        andMask.CopyTo(msg.AsSpan(o));
        o += width;
        orMask.CopyTo(msg.AsSpan(o));
        return msg;
    }

    /// <summary>
    /// Get_Instance_Attribute_List（0x55）：逻辑段 Class + Instance + count(UINT) + 各属性号(UINT)。
    /// </summary>
    public static byte[] BuildGetInstanceAttributeList(
        int classId, int instanceId, IReadOnlyList<ushort> attributeIds)
    {
        if (attributeIds is null)
            throw DriverException.Address(
                EipConstants.ProtocolName, "get_instance_attribute_list", "attribute ids are null");
        if (attributeIds.Count > ushort.MaxValue)
            throw DriverException.Address(
                EipConstants.ProtocolName, "get_instance_attribute_list",
                $"attribute count {attributeIds.Count} exceeds the 16-bit field");

        var path = CipPath.Logical(classId, instanceId);
        var size = CipPath.WordSize(path);
        var msg = new byte[2 + path.Length + 2 + attributeIds.Count * 2];
        var o = 0;
        msg[o++] = CipService.GetInstanceAttributeList;
        msg[o++] = size;
        path.CopyTo(msg.AsSpan(o));
        o += path.Length;
        BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), (ushort)attributeIds.Count);
        o += 2;
        foreach (var id in attributeIds)
        {
            BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), id);
            o += 2;
        }
        return msg;
    }

    // ReadTag: [service][pathSize][path...][elements:UINT]
    // WriteTag: [service][pathSize][path...][typeCode:UINT][elements:UINT][values...]
    private static byte[] BuildTagService(
        byte service, byte[] path, int elements, ReadOnlySpan<byte> values, ushort typeCode)
    {
        var size = CipPath.WordSize(path);
        var withType = service == CipService.WriteTag;
        var head = 1 + 1 + path.Length + (withType ? 2 : 0) + 2;

        var msg = new byte[head + values.Length];
        var o = 0;
        msg[o++] = service;
        msg[o++] = size;
        path.CopyTo(msg.AsSpan(o));
        o += path.Length;
        if (withType)
        {
            BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), typeCode);
            o += 2;
        }
        BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), (ushort)elements);
        o += 2;
        values.CopyTo(msg.AsSpan(o));
        return msg;
    }

    private static byte[] BuildServiceOnly(byte service, byte[] path)
    {
        var size = CipPath.WordSize(path);
        var msg = new byte[2 + path.Length];
        msg[0] = service;
        msg[1] = size;
        path.CopyTo(msg.AsSpan(2));
        return msg;
    }

    private static byte[] PathFor(EipTarget target)
        => target.Kind switch
        {
            EipKind.Tag when !string.IsNullOrEmpty(target.TagPath) => CipPath.Symbolic(target.TagPath!),
            EipKind.Object => CipPath.Logical(target.Class, target.Instance, target.Attribute),
            _ => throw DriverException.Address(
                EipConstants.ProtocolName, "message",
                $"EipTarget has no usable path (Kind={target.Kind}, TagPath='{target.TagPath}')"),
        };

    // ---- 响应拆解 ----

    /// <summary>
    /// 拆 CIP 响应：service | 0x80 + 保留 + status(1) + 附加状态尺寸(1) + 数据。
    /// 不在此判断 status 的业务含义——调用方拿 <see cref="CipStatus"/> 分类，保持「拆帧」与「判错」两件事分开。
    /// </summary>
    public static CipReply ParseReply(ReadOnlySpan<byte> cip)
    {
        if (cip.Length < 4)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "cip", $"CIP reply is {cip.Length} bytes, shorter than the 4-byte header");

        var service = cip[0];
        if ((service & CipService.ReplyBit) == 0)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "cip",
                $"expected a CIP reply (service|0x80) but got service 0x{service:X2}");

        var status = cip[2];
        var addlWords = cip[3];
        var dataStart = 4 + addlWords * 2;
        if (cip.Length < dataStart)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "cip",
                $"CIP reply declares {addlWords} additional status words but carries only {cip.Length - 4} bytes");

        return new CipReply(service, status, addlWords, cip[dataStart..].ToArray());
    }

    /// <summary>
    /// 拆 ReadTag/ReadTagFragmented 响应：data 前 2 字节是类型码，其后是 N 个标量值的原始字节。
    /// </summary>
    public static (ushort TypeCode, ReadOnlyMemory<byte> ValueBytes) SplitReadData(ReadOnlyMemory<byte> data)
    {
        if (data.Length < 2)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "read_tag",
                $"read reply carries {data.Length} data bytes, expected at least the 2-byte type code");
        var span = data.Span;
        var typeCode = BinaryPrimitives.ReadUInt16LittleEndian(span[0..2]);
        return (typeCode, data[2..]);
    }
}