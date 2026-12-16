using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// iQ-R 的 4E 二进制帧封拆。帧口径见 <see cref="Mc4eConstants"/>：
/// 请求 15 字节头（副头 6 + 路径 5 + 长度 2 + 定时器 2）+ 12 字节请求数据 + 写数据；
/// 响应 13 字节头（副头 6 + 路径 5 + 长度 2）+ 端码 2 + 数据。
///
/// 为什么它不能复用 3E 的 <see cref="McFrame"/>：3E 把 9 字节头、偏移 7 的长度字段、
/// 3 字节设备号写死在函数里；4E 的头是 13 字节、长度在偏移 11、设备号 4 字节、
/// 子命令值也不同。把两代塞进同一个封拆器，最后一定会在某条错误路径上把 3E 的偏移
/// 用到 4E 上。4E 的封拆只有几十行，独立写更安全，也让 3E 路径逐字节不变。
///
/// 复用 <see cref="McWords"/> 的部分：位打包（2 点/字节、首点高 4 位）与字打包
/// （每字线上小端）与 3E 完全一致，驱动侧解码路径因此一行不用改。
/// </summary>
public sealed class Mc4eCodec : IMcCodec
{
    public static Mc4eCodec Instance { get; } = new();

    private Mc4eCodec() { }

    public McEncoding Encoding => McEncoding.Binary;

    public string Protocol => McProtocols.MitsubishiMc4e;

    /// <summary>响应头 13 字节：副头 6 + 路径 5 + 长度 2（端码在偏移 13）。</summary>
    public int HeaderLength => Mc4eConstants.HeaderLength;

    public int MaxReadWords => Mc4eConstants.MaxReadWords;

    public int MaxReadBits => Mc4eConstants.MaxReadBits;

    public int MaxWriteWords => Mc4eConstants.MaxWriteWords;

    public int MaxWriteBits => Mc4eConstants.MaxWriteBits;

    /// <summary>4E 的在线表示就是字节；此值只用于长度校验。</summary>
    public int WireDataLength(int count, bool bits) => McWords.DataBytes(count, bits);

    // ── 组帧 ────────────────────────────────────────────────────────────

    public byte[] BuildRead(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits,
            bits ? MaxReadBits : MaxReadWords, protocol ?? Protocol, Mc4eConstants.MaxOffset);

        var body = new byte[Mc4eConstants.CommandLength + Mc4eConstants.DeviceAreaLength];
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(0, 2), Mc4eConstants.CommandBatchRead);
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(2, 2),
            bits ? Mc4eConstants.SubcommandBit : Mc4eConstants.SubcommandWord);
        McGuards.WriteDevice4(body.AsSpan(4, 4), offset);
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(8, 2), device.Code);
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(10, 2), (ushort)count);

        return BuildFrame(station, body);
    }

    public byte[] BuildWrite(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        ReadOnlySpan<byte> data, string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits,
            bits ? MaxWriteBits : MaxWriteWords, protocol ?? Protocol, Mc4eConstants.MaxOffset);

        var expected = McWords.DataBytes(count, bits);
        if (data.Length != expected)
            throw new DriverException(ErrorKind.Internal, protocol ?? Protocol, "encode",
                $"{device.Name}: write payload is {data.Length} byte(s), {count} point(s) need {expected}");

        var body = new byte[Mc4eConstants.CommandLength + Mc4eConstants.DeviceAreaLength + data.Length];
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(0, 2), Mc4eConstants.CommandBatchWrite);
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(2, 2),
            bits ? Mc4eConstants.SubcommandBit : Mc4eConstants.SubcommandWord);
        McGuards.WriteDevice4(body.AsSpan(4, 4), offset);
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(8, 2), device.Code);
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(10, 2), (ushort)count);
        data.CopyTo(body.AsSpan(12));

        return BuildFrame(station, body);
    }

    /// <summary>
    /// 套 4E 头：<c>54 00 | 序号 2 | 00 00 | 网络 | PC | I/O 2 | 站 | 长度 2 | 定时器 2</c>。
    /// 长度从**监视定时器**算起（含定时器 2 字节），与 3E 同口径（p.43）。
    /// </summary>
    private static byte[] BuildFrame(McStation station, ReadOnlySpan<byte> requestData)
    {
        var requestDataLength = 2 + requestData.Length; // 监视定时器 + 请求数据
        var frame = new byte[Mc4eConstants.HeaderLength + requestDataLength];

        frame[0] = Mc4eConstants.RequestSubheader0;
        frame[1] = Mc4eConstants.RequestSubheader1;
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(2, 2), Mc4eConstants.SerialNumber);
        // frame[4..6] 保留，恒 0。
        frame[6] = station.Network;
        frame[7] = station.Pc;
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(8, 2), station.IoModule);
        frame[10] = station.Station;
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(11, 2), (ushort)requestDataLength);
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(13, 2), station.MonitorTimer);
        requestData.CopyTo(frame.AsSpan(Mc4eConstants.RequestDataOffset));

        return frame;
    }

    // ── 收帧 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 4E 头里有长度字段：原样返回（含端码 2 字节），<paramref name="expectedDataBytes"/>
    /// 留给解析阶段比对。副头必须是 <c>D4 00</c>——3E 的 <c>D0 00</c> 走到这里说明端口
    /// 说的是另一代帧，继续读数据只会读进下一次响应里。
    /// </summary>
    public int ResponseBodyLength(
        ReadOnlySpan<byte> header, int expectedDataBytes, string? protocol = null)
    {
        protocol ??= Protocol;

        if (header.Length < Mc4eConstants.HeaderLength)
            throw DriverException.ProtocolError(protocol, "read",
                $"response header is {header.Length} byte(s), expected {Mc4eConstants.HeaderLength}");

        if (header[0] != Mc4eConstants.ResponseSubheader0 || header[1] != Mc4eConstants.ResponseSubheader1)
            throw DriverException.ProtocolError(protocol, "read",
                $"unexpected response subheader 0x{header[0]:X2}{header[1]:X2}, expected 0xD400 " +
                "(is the port really a 4E/iQ-R port?)");

        var length = BinaryPrimitives.ReadUInt16LittleEndian(header.Slice(Mc4eConstants.LengthFieldOffset, 2));

        // 端码 2 字节是下限；上限定在 16 KiB，避免一个坏长度字段让驱动去分配/等待海量字节。
        if (length < 2 || length > 0x4000)
            throw DriverException.ProtocolError(protocol, "read",
                $"implausible response data length {length}");

        return length;
    }

    public byte[] ParseRead(ReadOnlySpan<byte> frame, int count, bool bits, string? protocol = null)
    {
        protocol ??= Protocol;

        var (endCode, data) = Parse(frame, "read", protocol);
        McEndCode.ThrowIfFailed(endCode, "read", protocol);
        McGuards.GuardLength("read", data.Length, McWords.DataBytes(count, bits), protocol);
        return data;
    }

    public McEndResult ParseWrite(ReadOnlySpan<byte> frame, string? protocol = null)
    {
        protocol ??= Protocol;

        var (endCode, data) = Parse(frame, "write", protocol);

        // 写响应带数据说明对端把读响应错配过来了；当成协议错，不猜。
        McGuards.GuardLength("write", data.Length, 0, protocol);

        return McEndCode.Classify(endCode);
    }

    /// <summary>拆 <c>头 13 | 端码 2 | 数据</c>，并校验整帧长度与头里的长度字段一致。</summary>
    private (ushort EndCode, byte[] Data) Parse(ReadOnlySpan<byte> frame, string op, string protocol)
    {
        var length = ResponseBodyLength(frame, 0, protocol);
        if (frame.Length != Mc4eConstants.HeaderLength + length)
            throw DriverException.ProtocolError(protocol, op,
                $"frame is {frame.Length} byte(s), the header promised {Mc4eConstants.HeaderLength + length}");

        var endCode = BinaryPrimitives.ReadUInt16LittleEndian(frame.Slice(Mc4eConstants.HeaderLength, 2));
        return (endCode, frame[(Mc4eConstants.HeaderLength + 2)..].ToArray());
    }
}
