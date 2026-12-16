using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// MC 的帧代际。同一族协议里，帧头与命令的「代」决定线上字节：
/// <see cref="Qna3E"/> 有 9 字节头与长度字段、软元件码 1 字节；
/// <see cref="A1E"/> 只有 4 字节站头、**没有长度字段**、软元件码 2 字节；
/// <see cref="Mc1C"/> 是串行模块的**计算机链接**帧：控制码（<c>ENQ/ACK/NAK/STX/ETX</c>）
/// 划界、ASCII 文本、和校验两位十六进制，既没有副头也没有长度字段；
/// <see cref="R4E"/> 是 iQ-R 的 4E 帧：副头带序号、设备号 4 字节、设备码 2 字节、
/// 子命令 <c>0002/0003</c>。
///
/// 它是**连接属性**（一个端口只说一代），不是点位属性，所以随方言进单例键。
/// </summary>
public enum McFrameKind
{
    /// <summary>QnA 兼容 3E（<c>mitsubishi-mc-3e</c> 等）。</summary>
    Qna3E = 0,

    /// <summary>A 兼容 1E（<c>mitsubishi-a1e</c>）。</summary>
    A1E = 1,

    /// <summary>计算机链接 1C（<c>mitsubishi-1c</c>，串行）。</summary>
    Mc1C = 2,

    /// <summary>iQ-R 的 4E 帧（<c>mitsubishi-mc-4e</c>）：副头带序号、设备号 4 字节、码 2 字节。</summary>
    R4E = 3,
}

/// <summary>3E 帧头里的站参数。默认「本机直连」：网络 0、PC 0xFF、I/O 0x03FF、站 0。</summary>
public readonly record struct McStation(
    byte Network,
    byte Pc,
    ushort IoModule,
    byte Station,
    ushort MonitorTimer)
{
    public static McStation Default => new(
        McConstants.DefaultNetwork,
        McConstants.DefaultPc,
        McConstants.DefaultIoModule,
        McConstants.DefaultStation,
        McConstants.DefaultMonitorTimer);
}

/// <summary>
/// 3E 二进制帧的封拆。请求 9 字节头 + 监视定时器 + 命令区；响应 9 字节头 + 端码 + 数据。
///
/// 长度字段的口径最容易写错：请求数据长度从**监视定时器**算起（含定时器 2 字节），
/// 响应数据长度从**端码**算起（含端码 2 字节）。两边都不是「整帧长度」，也都不是
/// 「命令区长度」。这里只实现一次，读/写共用。
/// </summary>
public static class McFrame
{
    /// <summary>组一个请求帧。<paramref name="commandAndData"/> 是命令区（命令起至帧尾）。</summary>
    public static byte[] BuildRequest(McStation station, ReadOnlySpan<byte> commandAndData)
    {
        var requestDataLength = 2 + commandAndData.Length; // 监视定时器 + 命令区
        var frame = new byte[McConstants.HeaderLength + requestDataLength];

        frame[0] = McConstants.RequestSubheader0;
        frame[1] = McConstants.RequestSubheader1;
        frame[2] = station.Network;
        frame[3] = station.Pc;
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(4, 2), station.IoModule);
        frame[6] = station.Station;
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(7, 2), (ushort)requestDataLength);
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(9, 2), station.MonitorTimer);
        commandAndData.CopyTo(frame.AsSpan(McConstants.HeaderLength + 2));

        return frame;
    }

    /// <summary>
    /// 校验响应头并给出「端码 + 数据」的字节数。驱动先读 9 字节头，再用它决定还要读多少。
    ///
    /// <paramref name="protocol"/> 是通道的协议名（三菱/基恩士/松下 + 编码）；缺省时退回
    /// 本族的通用名 <c>mc-3e</c>——纯函数单测不关心厂商，驱动侧则总是传具体名字。
    /// </summary>
    public static int ResponseDataLength(ReadOnlySpan<byte> header, string? protocol = null)
    {
        protocol ??= Protocol;

        if (header.Length < McConstants.HeaderLength)
            throw DriverException.ProtocolError(protocol, "read",
                $"response header is {header.Length} byte(s), expected {McConstants.HeaderLength}");

        if (header[0] != McConstants.ResponseSubheader0 || header[1] != McConstants.ResponseSubheader1)
            throw DriverException.ProtocolError(protocol, "read",
                $"unexpected response subheader 0x{header[0]:X2}{header[1]:X2}, expected 0xD000");

        var length = BinaryPrimitives.ReadUInt16LittleEndian(header.Slice(7, 2));

        // 端码 2 字节是下限；上限定在 16 KiB，避免一个坏长度字段让驱动去分配/等待海量字节。
        if (length < 2 || length > 0x4000)
            throw DriverException.ProtocolError(protocol, "read",
                $"implausible response data length {length}");

        return length;
    }

    /// <summary>解析完整响应帧，返回端码之后的读数据（写响应为空）。</summary>
    public static byte[] ParseResponse(ReadOnlySpan<byte> frame, out ushort endCode, string? protocol = null)
    {
        protocol ??= Protocol;

        var length = ResponseDataLength(frame, protocol);
        if (frame.Length != McConstants.HeaderLength + length)
            throw DriverException.ProtocolError(protocol, "read",
                $"frame is {frame.Length} byte(s), the header promised {McConstants.HeaderLength + length}");

        endCode = BinaryPrimitives.ReadUInt16LittleEndian(frame.Slice(McConstants.HeaderLength, 2));
        return frame[(McConstants.HeaderLength + 2)..].ToArray();
    }

    internal const string Protocol = "mc-3e";
}