using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Fins;

/// <summary>一条 FINS 响应的解析结果。结束码保留原始两字节，供驱动映射与日志使用。</summary>
public sealed record FinsResponse(byte Sid, byte Mrc, byte Src, ushort EndCode, byte[] Data);

/// <summary>
/// FINS 0101（内存区读）与 0102（内存区写）的组帧/解析。
///
/// 帧结构是固定头 + 命令 + 6 字节寻址参数：ICF/RSV/GCT/DNA/DA1/DA2/SNA/SA1/SA2/SID
/// 之后紧跟 MRC/SRC，再是 area code、2 字节大端字地址、bit 号、2 字节大端点数。
/// 地址字段与点数一律大端；只有内存区里的 word 数据按现场字节序由
/// <see cref="Uic.Driver.ValueCodec"/> 处理，这里不重排 data。
/// </summary>
public static class FinsMessage
{
    private const string Protocol = "fins";

    /// <summary>命令 ICF：使用网关、命令、要求响应。</summary>
    private const byte CommandIcf = 0x80;

    /// <summary>响应位：ICF 的 bit6。</summary>
    private const byte ResponseBit = 0x40;

    private const byte Reserved = 0x00;

    /// <summary>网关计数：本驱动只走本地网络，固定 2（W342 默认跳数预算）。</summary>
    private const byte GatewayCount = 0x02;

    public static byte[] BuildMemoryAreaRead(
        byte sid, byte targetNode, byte sourceNode, FinsAddress address, ushort count)
        => BuildRequest(
            sid, targetNode, sourceNode, address, count,
            FinsConstants.SubRequestMemoryAreaRead, ReadOnlySpan<byte>.Empty);

    public static byte[] BuildMemoryAreaWrite(
        byte sid, byte targetNode, byte sourceNode, FinsAddress address, ushort count,
        ReadOnlySpan<byte> data)
    {
        var width = address.IsBit ? 1 : 2;
        var expected = count * width;
        if (data.Length != expected)
            throw DriverException.Address(Protocol, "encode",
                $"FINS write needs {expected} data bytes for {count} {(address.IsBit ? "bits" : "words")}, " +
                $"got {data.Length}");

        if (address.IsBit && data.IndexOfAnyExcept((byte)0x00, (byte)0x01) >= 0)
            throw DriverException.Address(Protocol, "encode",
                "FINS bit write accepts only 0x00 (OFF) or 0x01 (ON) per bit");

        return BuildRequest(
            sid, targetNode, sourceNode, address, count,
            FinsConstants.SubRequestMemoryAreaWrite, data);
    }

    /// <summary>
    /// 解析响应并校验「这条响应确实属于刚发出的请求」。
    ///
    /// 校验项没有一项是装饰：UDP 上迟到的上一帧、TCP 上错误通知后的残留，
    /// 都长得像一条正常响应。只靠结束码判断会把别的请求的数据写进当前点位。
    /// 结束码非 0 时要求无数据载荷；数据长度与请求不符同样按协议错误处理。
    /// </summary>
    public static FinsResponse ParseResponse(
        ReadOnlySpan<byte> frame, byte expectedSid, byte expectedMrc, byte expectedSrc,
        int expectedDataLength)
    {
        const int minimum = FinsConstants.HeaderLength + FinsConstants.CommandLength + 2;
        if (frame.Length < minimum)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS response is {frame.Length} bytes; at least {minimum} are required");

        if ((frame[0] & ResponseBit) == 0)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS frame is a command (ICF 0x{frame[0]:X2}), not a response");

        var sid = frame[9];
        if (sid != expectedSid)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS response SID 0x{sid:X2} does not match request SID 0x{expectedSid:X2}");

        var mrc = frame[10];
        var src = frame[11];
        if (mrc != expectedMrc || src != expectedSrc)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS response command {mrc:X2}{src:X2} does not match request " +
                $"{expectedMrc:X2}{expectedSrc:X2}");

        var endCode = BinaryPrimitives.ReadUInt16BigEndian(frame[12..14]);
        var data = frame[14..].ToArray();

        if (endCode == 0)
        {
            if (data.Length != expectedDataLength)
                throw DriverException.ProtocolError(Protocol, "decode",
                    $"FINS response carries {data.Length} data bytes; expected {expectedDataLength}");
        }
        else if (data.Length != 0)
        {
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS error response 0x{endCode:X4} must not carry data, got {data.Length} bytes");
        }

        return new FinsResponse(sid, mrc, src, endCode, data);
    }

    private static byte[] BuildRequest(
        byte sid, byte targetNode, byte sourceNode, FinsAddress address, ushort count,
        byte subRequest, ReadOnlySpan<byte> data)
    {
        ValidateNode(targetNode, nameof(targetNode));
        ValidateNode(sourceNode, nameof(sourceNode));
        ValidateCount(address, count);

        var frame = new byte[
            FinsConstants.HeaderLength + FinsConstants.CommandLength +
            FinsConstants.MemoryAreaParameterLength + data.Length];

        frame[0] = CommandIcf;
        frame[1] = Reserved;
        frame[2] = GatewayCount;
        frame[3] = 0x00;              // DNA：本地网络
        frame[4] = targetNode;        // DA1
        frame[5] = 0x00;              // DA2：CPU 单元
        frame[6] = 0x00;              // SNA：本地网络
        frame[7] = sourceNode;        // SA1
        frame[8] = 0x00;              // SA2：CPU 单元
        frame[9] = sid;
        frame[10] = FinsConstants.MainRequestMemoryArea;
        frame[11] = subRequest;
        frame[12] = address.AreaCode;

        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(13, 2), (ushort)address.WordAddress);
        frame[15] = (byte)address.BitAddress;
        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(16, 2), count);

        data.CopyTo(frame.AsSpan(18));
        return frame;
    }

    private static void ValidateNode(byte node, string what)
    {
        // 0 只出现在 FINS/TCP 握手的「请自动分配」字段里；真正上线时节点号是 1..254。
        if (node is < 1 or > 254)
            throw DriverException.Address(Protocol, "encode",
                $"FINS {what} {node} must be 1..254");
    }

    private static void ValidateCount(FinsAddress address, ushort count)
    {
        if (count == 0)
            throw DriverException.Address(Protocol, "encode",
                "FINS request count must be at least 1");

        if (address.IsBit)
        {
            var lastBit = (long)address.WordAddress * 16 + address.BitAddress + count - 1;
            if (lastBit > FinsConstants.MaxAddress * 16L + 15)
                throw DriverException.Address(Protocol, "encode",
                    $"FINS bit range starting at {address.WordAddress}.{address.BitAddress} " +
                    $"with {count} items exceeds the 16-bit address space");
            return;
        }

        var lastWord = (long)address.WordAddress + count - 1;
        if (lastWord > FinsConstants.MaxAddress)
            throw DriverException.Address(Protocol, "encode",
                $"FINS word range starting at {address.WordAddress} with {count} items " +
                $"exceeds {FinsConstants.MaxAddress}");
    }
}
