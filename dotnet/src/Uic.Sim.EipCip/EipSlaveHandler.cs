using System.Buffers.Binary;
using System.Text;
using Uic.Codec.EipCip;

namespace Uic.Sim.EipCip;

/// <summary>
/// 把一条裸 CIP 报文变成裸 CIP 响应。纯函数：给定请求与内存模型返回字节，不碰套接字——
/// 与 <c>McSlaveHandler</c>/<c>ModbusSlaveHandler</c> 同一种分层，便于单测直接比对字节。
///
/// 只覆盖驱动实际会发的服务：ReadTag / WriteTag / GetAttributesAll / GetAttributesSingle。
/// 其余服务回 <c>0x08</c>（service not supported）；路径解析失败回 <c>0x04</c>。
/// 分片读写（0x52/0x53）不在 v1 范围，同样落到 0x08。
/// </summary>
public static class EipSlaveHandler
{
    private const ushort StatusOk = 0x0000;
    private const ushort StatusParameterError = 0x03;
    private const ushort StatusPathSegmentError = 0x04;
    private const ushort StatusPathDestinationUnknown = 0x05;
    private const ushort StatusServiceNotSupported = 0x08;
    private const ushort StatusInvalidAttributeValue = 0x09;

    private const byte SegmentDataSymbol = 0x91;
    private const byte SegmentClass = 0x20;
    private const byte SegmentInstance = 0x24;
    private const byte SegmentAttribute = 0x30;

    public static byte[] Handle(EipSlaveModel model, ReadOnlySpan<byte> cip)
    {
        if (cip.Length < 2)
            return Reply(0x00, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var service = cip[0];
        var pathBytes = cip[1] * 2;
        if (cip.Length < 2 + pathBytes)
            return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        if (!TryParsePath(cip.Slice(2, pathBytes), out var path))
            return Reply(service, StatusPathSegmentError, ReadOnlySpan<byte>.Empty);

        var body = cip[(2 + pathBytes)..];

        if (service is CipService.ReadTag or CipService.ReadTagFragmented or
            CipService.WriteTag or CipService.WriteTagFragmented or
            CipService.GetAttributesAll or CipService.GetAttributesSingle)
        {
            Interlocked.Increment(ref model.RequestCount);
        }

        return service switch
        {
            CipService.ReadTag => ReadTag(model, service, path, body),
            CipService.WriteTag => WriteTag(model, service, path, body),
            CipService.GetAttributesAll => GetAttributesAll(model, service, path),
            CipService.GetAttributesSingle => GetAttributesSingle(model, service, path),
            _ => Reply(service, StatusServiceNotSupported, ReadOnlySpan<byte>.Empty),
        };
    }

    // ── 服务实现 ────────────────────────────────────────────────────────

    private static byte[] ReadTag(
        EipSlaveModel model, byte service, EipPath path, ReadOnlySpan<byte> body)
    {
        if (!path.IsTag) return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);
        if (body.Length < 2) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var elements = BinaryPrimitives.ReadUInt16LittleEndian(body[0..2]);
        if (elements == 0) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        if (!model.TryGet(path.TagPath!, out var tag))
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        // 请求超过标签实际的元素数即参数错，而不是把数组尾巴补 0 —— 补 0 会让
        // 上位机把「不存在的元素」当成真值读进缓存。
        if (elements > tag.Elements)
            return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var size = CipTypes.SizeOf(tag.Type) * elements;
        var data = new byte[2 + size];
        BinaryPrimitives.WriteUInt16LittleEndian(data.AsSpan(0, 2), CipTypes.CodeFor(tag.Type));
        tag.Bytes.AsSpan(0, size).CopyTo(data.AsSpan(2));
        return Reply(service, StatusOk, data);
    }

    private static byte[] WriteTag(
        EipSlaveModel model, byte service, EipPath path, ReadOnlySpan<byte> body)
    {
        if (!path.IsTag) return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);
        if (body.Length < 4) return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var typeCode = BinaryPrimitives.ReadUInt16LittleEndian(body[0..2]);
        var elements = BinaryPrimitives.ReadUInt16LittleEndian(body[2..4]);

        if (!model.TryGet(path.TagPath!, out var tag))
            return Reply(service, StatusPathDestinationUnknown, ReadOnlySpan<byte>.Empty);

        DataType written;
        try
        {
            written = CipTypes.DataTypeFor(typeCode);
        }
        catch (Uic.Driver.DriverException)
        {
            return Reply(service, StatusInvalidAttributeValue, ReadOnlySpan<byte>.Empty);
        }

        // 类型与元素数必须与已播种的标签一致：写成另一个类型，回读会得到「长度对、
        // 数值荒谬」的结果，比直接拒绝更难排查。
        if (written != tag.Type)
            return Reply(service, StatusInvalidAttributeValue, ReadOnlySpan<byte>.Empty);

        if (elements != tag.Elements)
            return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        var needed = CipTypes.SizeOf(tag.Type) * elements;
        if (body.Length < 4 + needed)
            return Reply(service, StatusParameterError, ReadOnlySpan<byte>.Empty);

        model.Set(path.TagPath!, tag with { Bytes = body.Slice(4, needed).ToArray() });
        return Reply(service, StatusOk, ReadOnlySpan<byte>.Empty);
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
    /// 逻辑段还原成 Class/Instance/Attribute。任何一段越界或形态不认识即整体拒绝——
    /// 半条路径比「猜一个目标」更危险。
    /// </summary>
    private static bool TryParsePath(ReadOnlySpan<byte> path, out EipPath parsed)
    {
        parsed = default;
        if (path.Length == 0) return false;

        var parts = new List<string>();
        var classId = 0;
        var instance = 0;
        var attribute = 0;

        var i = 0;
        while (i < path.Length)
        {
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