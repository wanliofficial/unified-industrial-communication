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

    /// <summary>
    /// Host Link 直连（FA 帧）的命令 ICF。W342 §3-5-3 明写「直连时置 00」——
    /// 不是 80：直连不经过网关，ICF 的 bit7（使用网关）必须清零。
    /// </summary>
    private const byte DirectCommandIcf = 0x00;

    /// <summary>Host Link 直连时 FINS 头只有 ICF/DA2/SA2/SID 四字节（W342 §3-5-3/§3-5-5）。</summary>
    public const int DirectHeaderLength = 4;

    public static byte[] BuildMemoryAreaRead(
        byte sid, byte targetNode, byte sourceNode, FinsAddress address, ushort count)
        => BuildRequest(
            sid, targetNode, sourceNode, address, count,
            FinsConstants.SubRequestMemoryAreaRead, ReadOnlySpan<byte>.Empty);

    public static byte[] BuildMemoryAreaWrite(
        byte sid, byte targetNode, byte sourceNode, FinsAddress address, ushort count,
        ReadOnlySpan<byte> data)
    {
        ValidateWritePayload(address, count, data);
        return BuildRequest(
            sid, targetNode, sourceNode, address, count,
            FinsConstants.SubRequestMemoryAreaWrite, data);
    }

    /// <summary>写数据的宽度与取值校验：网络帧与直连帧共用，避免两处规则分叉。</summary>
    private static void ValidateWritePayload(FinsAddress address, ushort count, ReadOnlySpan<byte> data)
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
    }

    /// <summary>
    /// Host Link FA 帧里的直连 FINS 读命令：头只有 ICF/DA2/SA2/SID 四字节。
    ///
    /// 与 <see cref="BuildMemoryAreaRead"/> 共用同一段命令体（MRC/SRC + 6 字节寻址参数），
    /// 差别只在头：直连没有 DNA/DA1/SNA/SA1，也没有网关计数。
    /// </summary>
    public static byte[] BuildDirectMemoryAreaRead(byte sid, FinsAddress address, ushort count)
        => BuildDirectRequest(sid, address, count, FinsConstants.SubRequestMemoryAreaRead, ReadOnlySpan<byte>.Empty);

    public static byte[] BuildDirectMemoryAreaWrite(
        byte sid, FinsAddress address, ushort count, ReadOnlySpan<byte> data)
    {
        ValidateWritePayload(address, count, data);
        return BuildDirectRequest(sid, address, count, FinsConstants.SubRequestMemoryAreaWrite, data);
    }

    /// <summary>
    /// 解析直连 FA 响应的 FINS 段。
    ///
    /// 直连响应的头是 ICF/DA2/SA2/SID 四字节，<paramref name="frame"/> 是**已去掉
    /// Host Link 外壳**的裸字节。ICF 的 bit6 必须是 1（这是响应），SID 与命令码
    /// 必须与请求一致——Host Link 是半双工串行链路，迟到的上一帧长得和正常响应一模一样。
    /// </summary>
    public static FinsResponse ParseDirectResponse(
        ReadOnlySpan<byte> frame, byte expectedSid, byte expectedMrc, byte expectedSrc,
        int expectedDataLength)
    {
        const int minimum = DirectHeaderLength + FinsConstants.CommandLength + 2;
        if (frame.Length < minimum)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS frame inside Host Link is {frame.Length} bytes; at least {minimum} are required");

        if ((frame[0] & ResponseBit) == 0)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS frame inside Host Link is a command (ICF 0x{frame[0]:X2}), not a response");

        var sid = frame[3];
        if (sid != expectedSid)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS response SID 0x{sid:X2} does not match request SID 0x{expectedSid:X2}");

        var mrc = frame[4];
        var src = frame[5];
        if (mrc != expectedMrc || src != expectedSrc)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS response command {mrc:X2}{src:X2} does not match request " +
                $"{expectedMrc:X2}{expectedSrc:X2}");

        var endCode = BinaryPrimitives.ReadUInt16BigEndian(frame[6..8]);
        var data = frame[8..].ToArray();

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

        var body = BuildBody(address, count, subRequest, data);
        var frame = new byte[FinsConstants.HeaderLength + body.Length];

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

        body.CopyTo(frame.AsSpan(FinsConstants.HeaderLength));
        return frame;
    }

    private static byte[] BuildDirectRequest(
        byte sid, FinsAddress address, ushort count, byte subRequest, ReadOnlySpan<byte> data)
    {
        var body = BuildBody(address, count, subRequest, data);
        var frame = new byte[DirectHeaderLength + body.Length];

        frame[0] = DirectCommandIcf;   // 直连：不使用网关
        frame[1] = 0x00;               // DA2：CPU 单元
        frame[2] = 0x00;               // SA2：CPU 单元
        frame[3] = sid;

        body.CopyTo(frame.AsSpan(DirectHeaderLength));
        return frame;
    }

    /// <summary>MRC/SRC + 6 字节寻址参数 + 数据：网络头与直连头共用的命令体。</summary>
    private static byte[] BuildBody(
        FinsAddress address, ushort count, byte subRequest, ReadOnlySpan<byte> data)
    {
        ValidateCount(address, count);

        var body = new byte[
            FinsConstants.CommandLength + FinsConstants.MemoryAreaParameterLength + data.Length];

        body[0] = FinsConstants.MainRequestMemoryArea;
        body[1] = subRequest;
        body[2] = address.AreaCode;

        BinaryPrimitives.WriteUInt16BigEndian(body.AsSpan(3, 2), (ushort)address.WordAddress);
        body[5] = (byte)address.BitAddress;
        BinaryPrimitives.WriteUInt16BigEndian(body.AsSpan(6, 2), count);

        data.CopyTo(body.AsSpan(8));
        return body;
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
