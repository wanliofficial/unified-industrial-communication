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
}