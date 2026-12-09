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

    /// <summary>响应服务码 = 请求服务码 | 0x80。</summary>
    public const byte ReplyBit = 0x80;
}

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