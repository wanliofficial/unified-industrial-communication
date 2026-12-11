using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>
/// 解析后的封装头。字段与 §2.1 的 24 字节一一对应。
/// </summary>
public readonly record struct EipHeader(
    ushort Command,
    ushort Length,
    uint SessionHandle,
    uint Status,
    ulong SenderContext,
    uint Options)
{
    /// <summary>命令数据的字节范围起点（封装头之后）。</summary>
    public int DataOffset => EipConstants.HeaderSize;
}

/// <summary>
/// ForwardOpen / LargeForwardOpen 的连接参数（冻结契约 §2）。
/// Size 统一用 uint 承载：标准帧按 2 字节写、大包帧按 4 字节写，越界在组帧处抛 Address。
/// </summary>
public readonly record struct ForwardOpenParams(
    byte Priority, byte TimeTick,
    uint OToTConnectionId, uint TToOConnectionId,
    uint OToTSize, uint TToOSize,
    byte TimeoutMultiplier, byte TimeoutExponent,
    uint VendorIdOrPin,
    ReadOnlyMemory<byte> ConnectionPath);

/// <summary>ForwardOpen 响应回读的连接标识、包大小与起始序号。</summary>
public readonly record struct ForwardOpenResult(
    uint OToTConnectionId, uint TToOConnectionId,
    uint OToTSize, uint TToOSize,
    ushort SequenceNumber);

/// <summary>
/// EtherNet/IP 封装头（24 字节，小端）的编解码。
///
/// 只做「头 + 命令数据」的拼接与拆解，不理解 CIP 报文语义——那样封装层与 CIP 路由
/// 才各守一摊：谁都不需要在读一帧时同时想着 24 字节头和一段 CIP 服务。
/// </summary>
public static class EipEncap
{
    /// <summary>
    /// 组一帧：24 字节头 + <paramref name="data"/>。<see cref="EipHeader.Length"/> 自动取数据长度。
    /// </summary>
    public static byte[] BuildFrame(
        ushort command,
        uint sessionHandle,
        ulong senderContext,
        ReadOnlySpan<byte> data,
        uint status = 0,
        uint options = 0)
    {
        var frame = new byte[EipConstants.HeaderSize + data.Length];
        WriteHeader(frame.AsSpan(0, EipConstants.HeaderSize), command, (ushort)data.Length, sessionHandle, status, senderContext, options);
        data.CopyTo(frame.AsSpan(EipConstants.HeaderSize));
        return frame;
    }

    /// <summary>只组 24 字节头（不含数据），用于需要先写头、再流式写数据的场景。</summary>
    public static byte[] BuildHeader(
        ushort command,
        ushort length,
        uint sessionHandle,
        ulong senderContext,
        uint status = 0,
        uint options = 0)
    {
        var header = new byte[EipConstants.HeaderSize];
        WriteHeader(header, command, length, sessionHandle, status, senderContext, options);
        return header;
    }

    private static void WriteHeader(
        Span<byte> buf, ushort command, ushort length, uint sessionHandle, uint status, ulong senderContext, uint options)
    {
        BinaryPrimitives.WriteUInt16LittleEndian(buf[0..2], command);
        BinaryPrimitives.WriteUInt16LittleEndian(buf[2..4], length);
        BinaryPrimitives.WriteUInt32LittleEndian(buf[4..8], sessionHandle);
        BinaryPrimitives.WriteUInt32LittleEndian(buf[8..12], status);
        BinaryPrimitives.WriteUInt64LittleEndian(buf[12..20], senderContext);
        BinaryPrimitives.WriteUInt32LittleEndian(buf[20..24], options);
    }

    /// <summary>
    /// 拆一帧的头。校验两点：帧不短于 24 字节；头里声明的 Length 等于「帧长 − 24」。
    /// 后者是流式读取的锚——读满头后据此知道还要读多少数据，一旦不自洽，多读一个字节就会
    /// 把下一帧的头吃进来，整条连接错位，所以这里当场拒绝而不是将错就错。
    /// </summary>
    public static EipHeader ParseHeader(ReadOnlySpan<byte> frame)
    {
        if (frame.Length < EipConstants.HeaderSize)
        {
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "encap",
                $"encapsulation frame is {frame.Length} bytes, shorter than the 24-byte header");
        }

        var header = new EipHeader(
            BinaryPrimitives.ReadUInt16LittleEndian(frame[0..2]),
            BinaryPrimitives.ReadUInt16LittleEndian(frame[2..4]),
            BinaryPrimitives.ReadUInt32LittleEndian(frame[4..8]),
            BinaryPrimitives.ReadUInt32LittleEndian(frame[8..12]),
            BinaryPrimitives.ReadUInt64LittleEndian(frame[12..20]),
            BinaryPrimitives.ReadUInt32LittleEndian(frame[20..24]));

        var expected = frame.Length - EipConstants.HeaderSize;
        if (header.Length != expected)
        {
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "encap",
                $"encapsulation header declares {header.Length} data bytes but the frame carries {expected}");
        }

        return header;
    }

    /// <summary>取一帧的头 + 数据（调用方已保证长度自洽）。</summary>
    public static ReadOnlySpan<byte> DataOf(ReadOnlySpan<byte> frame) => frame[EipConstants.HeaderSize..];

    /// <summary>
    /// 只读 24B 头里的 Length 字段，用于「先读头、再据此读数据」的流式接收。
    /// 与 <see cref="ParseHeader"/> 不同，这里不要求帧已完整，只看偏移 2 处的 2 字节。
    /// </summary>
    public static ushort DataLength(ReadOnlySpan<byte> header)
    {
        if (header.Length < 8)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "encap",
                $"encapsulation header prefix is {header.Length} bytes, need at least 8 to read Command+Length");
        return BinaryPrimitives.ReadUInt16LittleEndian(header[2..4]);
    }

    /// <summary>
    /// 组 SendRRData 帧（§2.1）：24B 头 + 命令数据。
    /// 命令数据 = 接口句柄(4B,0) + 超时(2B) + 项数(2B,2) + Null 地址项(类型 0x0000/长度 0)
    ///            + Unconnected 数据项(类型 0x00B2/长度 = CIP 报文长) + CIP 报文。
    /// </summary>
    public static byte[] BuildSendRRData(ReadOnlySpan<byte> cip, uint sessionHandle, ulong senderContext)
    {
        const int prefix = 16; // 接口句柄4 + 超时2 + 项数2 + 地址项4 + 数据项头4
        var dataLen = prefix + cip.Length;
        var frame = new byte[EipConstants.HeaderSize + dataLen];
        WriteHeader(
            frame.AsSpan(0, EipConstants.HeaderSize),
            EipConstants.CmdSendRRData, (ushort)dataLen, sessionHandle, status: 0, senderContext, options: 0);

        var o = EipConstants.HeaderSize;
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(o), 0); o += 4;                                  // interface handle
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), EipConstants.SendRRDataTimeout); o += 2;      // timeout
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), 2); o += 2;                                   // item count
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), 0x0000); o += 2;                              // null addr item: type
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), 0x0000); o += 2;                              // null addr item: length 0
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), EipConstants.UnconnectedDataItem); o += 2;    // data item: type
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), (ushort)cip.Length); o += 2;                  // data item: length
        cip.CopyTo(frame.AsSpan(o));
        return frame;
    }

    /// <summary>
    /// 从封装帧里取出 CIP 有效载荷。
    /// <c>connected=false</c>（默认，兼容既有 1 参调用）剥 24B 头 + 16B SendRRData 前缀；
    /// <c>connected=true</c> 剥 24B 头 + SendUnitData 的命令前缀(8B) + 地址项(8B) + 数据项头(4B) + 序号(2B)，共 22B。
    /// </summary>
    public static ReadOnlySpan<byte> CipPayloadOf(ReadOnlySpan<byte> frame, bool connected = false)
    {
        var header = ParseHeader(frame);
        var expectedCommand = connected ? EipConstants.CmdSendUnitData : EipConstants.CmdSendRRData;
        var op = connected ? "send_unit_data" : "send_rr_data";
        if (header.Command != expectedCommand)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, op,
                $"expected command 0x{expectedCommand:X4} but got 0x{header.Command:X4}");
        if (header.Status != 0)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, op,
                $"{op} failed with encapsulation status 0x{header.Status:X8}");
        var prefix = connected ? 22 : 16;
        if (frame.Length < EipConstants.HeaderSize + prefix)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, op,
                $"{op} frame is {frame.Length} bytes, shorter than the 24+{prefix}-byte prefix");
        return frame[(EipConstants.HeaderSize + prefix)..];
    }

    // ---- 连接传输（Wave1，冻结契约 §2）----

    /// <summary>
    /// 组 ForwardOpen / LargeForwardOpen 请求帧（SendRRData 承载）。
    /// CIP 载荷 = 服务码 + 32B 参数 + 1B 连接路径字长 + 字对齐的连接路径。
    /// 两种帧的参数块都是 32 字节：标准帧 Size 用 2B + VendorId(2B) + 产品/版本/保留；
    /// 大包帧 Size 用 4B + PIN(4B)。字节布局见 <see cref="BuildForwardOpenParameters"/>。
    /// </summary>
    public static byte[] BuildForwardOpen(uint sessionHandle, ulong senderContext, bool large, ForwardOpenParams p)
    {
        var parameters = BuildForwardOpenParameters(p, large);
        var path = PadPath(p.ConnectionPath.Span, out var pathWords);

        var cip = new byte[1 + parameters.Length + 1 + path.Length];
        var o = 0;
        cip[o++] = large ? EipConstants.CmdLargeForwardOpen : EipConstants.CmdForwardOpen;
        parameters.CopyTo(cip.AsSpan(o));
        o += parameters.Length;
        cip[o++] = pathWords;
        path.CopyTo(cip.AsSpan(o));
        return BuildSendRRData(cip, sessionHandle, senderContext);
    }

    /// <summary>
    /// 32 字节连接参数块。按 CIP ForwardOpen 口径排布冻结字段；冻结表里没有 RPI/产品码/序列号，
    /// 这些位置写 0，保证两种帧都恰好 32 字节且与冻结「32B 参数」一致。纯函数、小端。
    /// </summary>
    private static byte[] BuildForwardOpenParameters(ForwardOpenParams p, bool large)
    {
        var buf = new byte[32];
        void U8(int off, byte v) => buf[off] = v;
        void U16(int off, ushort v) => BinaryPrimitives.WriteUInt16LittleEndian(buf.AsSpan(off), v);
        void U32(int off, uint v) => BinaryPrimitives.WriteUInt32LittleEndian(buf.AsSpan(off), v);

        // 优先级占高 3 位、TimeTick 占低 5 位，合在 1 字节里。
        U8(0, (byte)(((p.Priority & 0x07) << 5) | (p.TimeTick & 0x1F)));
        U8(1, p.TimeoutMultiplier);
        U32(2, p.OToTConnectionId);
        U32(6, p.TToOConnectionId);

        if (!large)
        {
            if (p.OToTSize > ushort.MaxValue || p.TToOSize > ushort.MaxValue || p.VendorIdOrPin > ushort.MaxValue)
                throw DriverException.Address(
                    EipConstants.ProtocolName, "forward_open",
                    "ForwardOpen Size/VendorId must fit in 2 bytes; use LargeForwardOpen for larger values");
            U8(10, p.TimeoutExponent);        // O→T 连接超时乘数
            U32(11, 0);                       // O→T RPI（冻结参数表无此字段）
            U16(15, (ushort)p.OToTSize);      // 2 字节 Size
            U8(17, p.TimeoutExponent);        // T→O 连接超时乘数
            U32(18, 0);                       // T→O RPI
            U16(22, (ushort)p.TToOSize);
            U16(24, (ushort)p.VendorIdOrPin); // Vendor ID
            U16(26, 0);                       // Product Code
            U8(28, 0);                        // Major Revision
            U8(29, 0);                        // Minor Revision
            U16(30, 0);                       // 保留
        }
        else
        {
            if (p.OToTSize > EipConstants.MaxPacketBytes || p.TToOSize > EipConstants.MaxPacketBytes)
                throw DriverException.Address(
                    EipConstants.ProtocolName, "large_forward_open",
                    $"LargeForwardOpen Size exceeds the {EipConstants.MaxPacketBytes}-byte hard limit");
            U8(10, p.TimeoutExponent);
            U32(11, 0);                       // O→T RPI
            U32(15, p.OToTSize);              // 4 字节 Size
            U8(19, p.TimeoutExponent);
            U32(20, 0);                       // T→O RPI
            U32(24, p.TToOSize);
            U32(28, p.VendorIdOrPin);         // LargeForwardOpen 的 PIN
        }
        return buf;
    }

    /// <summary>连接路径补 0 对齐到字，并换算成 1 字节 Path Size（单位：16 位字）。</summary>
    private static byte[] PadPath(ReadOnlySpan<byte> path, out byte words)
    {
        var padded = new byte[(path.Length + 1) & ~1];
        path.CopyTo(padded);
        if (padded.Length / 2 > byte.MaxValue)
            throw DriverException.Address(
                EipConstants.ProtocolName, "forward_open",
                $"connection path is {padded.Length} bytes ({padded.Length / 2} words), exceeds the 255-word path-size field");
        words = (byte)(padded.Length / 2);
        return padded;
    }

    /// <summary>
    /// 拆 ForwardOpen 响应帧。由响应服务码区分标准(0xD4)/大包(0xDB)以决定 Size 是 2B 还是 4B；
    /// 非零 status 走 <see cref="CipStatus.ToException"/> 统一分类。
    /// </summary>
    public static ForwardOpenResult ParseForwardOpenResponse(ReadOnlySpan<byte> frame)
    {
        var reply = CipMessage.ParseReply(CipPayloadOf(frame));
        var large = reply.Service switch
        {
            0xD4 => false, // CmdForwardOpen | ReplyBit
            0xDB => true,  // CmdLargeForwardOpen | ReplyBit
            _ => throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "forward_open",
                $"expected a ForwardOpen reply (0xD4/0xDB) but got service 0x{reply.Service:X2}"),
        };
        if (!reply.IsOk)
            throw CipStatus.ToException(reply.Status, "forward_open");

        var d = reply.Data.Span;
        var need = large ? 18 : 14;
        if (d.Length < need)
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "forward_open",
                $"ForwardOpen reply carries {d.Length} bytes, expected at least {need}");

        var oToT = BinaryPrimitives.ReadUInt32LittleEndian(d[0..4]);
        var tToO = BinaryPrimitives.ReadUInt32LittleEndian(d[4..8]);
        uint oToTSize, tToOSize;
        int o;
        if (large)
        {
            oToTSize = BinaryPrimitives.ReadUInt32LittleEndian(d[8..12]);
            tToOSize = BinaryPrimitives.ReadUInt32LittleEndian(d[12..16]);
            o = 16;
        }
        else
        {
            oToTSize = BinaryPrimitives.ReadUInt16LittleEndian(d[8..10]);
            tToOSize = BinaryPrimitives.ReadUInt16LittleEndian(d[10..12]);
            o = 12;
        }
        var sequence = BinaryPrimitives.ReadUInt16LittleEndian(d[o..(o + 2)]);
        return new ForwardOpenResult(oToT, tToO, oToTSize, tToOSize, sequence);
    }

    /// <summary>
    /// 冻结 5 参签名（契约 §2）：CID 传 0，仅供帧结构验证，真机连接不可用。
    /// 驱动层必须调用带 <c>connectionId</c> 的重载，并填入 <see cref="ForwardOpenResult.OToTConnectionId"/>。
    /// </summary>
    public static byte[] BuildSendUnitData(
        uint sessionHandle, ulong senderContext, ushort sequence, ReadOnlySpan<byte> cip, bool large = false)
        => BuildSendUnitData(sessionHandle, senderContext, 0u, sequence, cip, large);

    /// <summary>
    /// 组 Connected SendUnitData 帧：地址项 0x00A1 + 4B ConnectionId，数据项 0x00B1 + 2B 序号 + CIP。
    /// <paramref name="connectionId"/> 取 ForwardOpen 响应的 O→T ConnectionId；CID 错会被真机拒绝连接。
    /// <paramref name="large"/> 为冻结签名保留（连接包大小在 ForwardOpen 阶段协商，本帧格式不变）。
    /// </summary>
    public static byte[] BuildSendUnitData(
        uint sessionHandle, ulong senderContext, uint connectionId,
        ushort sequence, ReadOnlySpan<byte> cip, bool large = false)
    {
        const int prefix = 8;          // interface handle 4 + timeout 2 + item count 2
        const int addressItem = 8;     // type 2 + length 2 + CID 4
        const int dataItemHeader = 4;  // type 2 + length 2
        var dataLen = prefix + addressItem + dataItemHeader + 2 + cip.Length;
        if (dataLen > ushort.MaxValue)
            throw DriverException.Address(
                EipConstants.ProtocolName, "send_unit_data",
                $"SendUnitData command data is {dataLen} bytes, exceeds the 16-bit length field");
        var frame = new byte[EipConstants.HeaderSize + dataLen];
        WriteHeader(
            frame.AsSpan(0, EipConstants.HeaderSize),
            EipConstants.CmdSendUnitData, (ushort)dataLen, sessionHandle, 0, senderContext, 0);

        var o = EipConstants.HeaderSize;
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(o), 0); o += 4; // interface handle
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), 0); o += 2; // timeout（连接传输不协商）
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), 2); o += 2; // item count

        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), EipConstants.ConnectedAddressItem); o += 2;
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), 4); o += 2;
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(o), connectionId); o += 4; // O→T CID

        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), EipConstants.ConnectedDataItem); o += 2;
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), (ushort)(2 + cip.Length)); o += 2;
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(o), sequence); o += 2;
        cip.CopyTo(frame.AsSpan(o));
        return frame;
    }

    /// <summary>
    /// 从 SendUnitData 帧的数据项回读 2B 序号。不是连接帧或字段不自洽一律返回 false（不抛异常），
    /// 供驱动在收包后比对序号、识别断线重连后的错位。
    /// </summary>
    public static bool TryGetUnitDataSequence(ReadOnlySpan<byte> frame, out ushort sequence)
    {
        sequence = 0;
        if (frame.Length < EipConstants.HeaderSize) return false;

        EipHeader header;
        try { header = ParseHeader(frame); }
        catch (DriverException) { return false; }
        if (header.Command != EipConstants.CmdSendUnitData || header.Status != 0) return false;

        var d = DataOf(frame);
        if (d.Length < 22) return false;                                                       // 8 前缀 + 8 地址项 + 4 数据项头 + 2 序号
        if (BinaryPrimitives.ReadUInt16LittleEndian(d[6..8]) != 2) return false;                // item count
        if (BinaryPrimitives.ReadUInt16LittleEndian(d[8..10]) != EipConstants.ConnectedAddressItem) return false;
        if (BinaryPrimitives.ReadUInt16LittleEndian(d[10..12]) != 4) return false;              // 地址项长度固定 4
        if (BinaryPrimitives.ReadUInt16LittleEndian(d[16..18]) != EipConstants.ConnectedDataItem) return false;
        var dataItemLen = BinaryPrimitives.ReadUInt16LittleEndian(d[18..20]);
        if (dataItemLen < 2 || d.Length < 20 + dataItemLen) return false;

        sequence = BinaryPrimitives.ReadUInt16LittleEndian(d[20..22]);
        return true;
    }
}