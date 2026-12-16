using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// A 兼容 1E 二进制帧的封拆。帧口径见 <see cref="Mc1eConstants"/>：
/// 请求 4 字节站头 + 8 字节软元件区 + 写数据；响应 2 字节（副头 + 结束码）+ 数据。
///
/// 为什么它不能复用 3E 的 <see cref="McFrame"/>：3E 的头里有「请求数据长度」，
/// 收帧是「读 9 字节 → 按长度读剩余」；1E **一个长度字段都没有**，只能按请求推算。
/// 把两代硬塞进同一个封拆器，最后一定会在某条错误路径上把结束码当长度用。
///
/// 复用 <see cref="McWords"/> 的部分：位打包（2 点/字节、首点高 4 位）与字打包
/// （每字线上小端）与 3E 完全一致，驱动侧解码路径因此一行不用改。
/// </summary>
public sealed class Mc1eCodec : IMcCodec
{
    public static Mc1eCodec Instance { get; } = new();

    private Mc1eCodec() { }

    /// <summary>1E 二进制。ASCII 形态由 <see cref="Mc1eAsciiCodec"/> 提供（同一代帧的文本形态）。</summary>
    public McEncoding Encoding => McEncoding.Binary;

    public string Protocol => McProtocols.MitsubishiA1e;

    /// <summary>响应头只有 2 字节：副头 + 结束码。</summary>
    public int HeaderLength => Mc1eConstants.ResponseHeaderLength;

    public int MaxReadWords => Mc1eConstants.MaxPoints;

    public int MaxReadBits => Mc1eConstants.MaxPoints;

    public int MaxWriteWords => Mc1eConstants.MaxPoints;

    public int MaxWriteBits => Mc1eConstants.MaxPoints;

    /// <summary>1E 的在线表示就是字节（只有二进制）；此值只用于长度校验。</summary>
    public int WireDataLength(int count, bool bits) => McWords.DataBytes(count, bits);

    // ── 组帧 ────────────────────────────────────────────────────────────

    public byte[] BuildRead(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits, Mc1eConstants.MaxPoints, protocol ?? Protocol);

        return Build(
            station,
            bits ? Mc1eConstants.CommandReadBits : Mc1eConstants.CommandReadWords,
            device, offset, count, ReadOnlySpan<byte>.Empty);
    }

    public byte[] BuildWrite(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        ReadOnlySpan<byte> data, string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits, Mc1eConstants.MaxPoints, protocol ?? Protocol);

        var expected = DataBytes(count, bits);
        if (data.Length != expected)
            throw new DriverException(ErrorKind.Internal, protocol ?? Protocol, "encode",
                $"{device.Name}: write payload is {data.Length} byte(s), {count} point(s) need {expected}");

        return Build(
            station,
            bits ? Mc1eConstants.CommandWriteBits : Mc1eConstants.CommandWriteWords,
            device, offset, count, data);
    }

    private byte[] Build(
        McStation station, byte command, McDeviceInfo device, int offset, int count,
        ReadOnlySpan<byte> data)
    {
        var frame = new byte[Mc1eConstants.StationHeaderLength + Mc1eConstants.DeviceAreaLength + data.Length];

        frame[0] = command;
        frame[1] = station.Pc;
        BinaryPrimitives.WriteUInt16LittleEndian(
            frame.AsSpan(2, 2), station.MonitorTimer);

        // 起始软元件号 4 字节小端；不是字节偏移（p.397）。
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(4, 4), (uint)offset);

        // 软元件代码 2 字节小端：D = 4420H → 20 44。
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(8, 2), device.Code);

        frame[10] = Mc1eConstants.EncodePoints(count);
        frame[11] = Mc1eConstants.FixedValue;
        data.CopyTo(frame.AsSpan(12));

        return frame;
    }

    // ── 收帧 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 1E 的收帧计划。**结束码决定一切**：
    /// 非零时设备一个数据字节都不发（<c>5BH</c> 例外，后面跟 1 字节异常码），
    /// 为零时才按请求点数读。若照 3E 的思路去读「长度字段」，这里会把结束码当长度低字节。
    /// </summary>
    public int ResponseBodyLength(
        ReadOnlySpan<byte> header, int expectedDataBytes, string? protocol = null)
    {
        protocol ??= Protocol;

        if (header.Length < HeaderLength)
            throw DriverException.ProtocolError(protocol, "read",
                $"response header is {header.Length} byte(s), expected {HeaderLength}");

        // 副头只可能是 80H–83H（读/写 × 位/字）。先挡一道：3E 的 D0H 或任意杂字节
        // 走到这里说明端口说的是另一代帧，继续读数据只会读进下一次响应里。
        if (header[0] < Mc1eConstants.ResponseOffset || header[0] > Mc1eConstants.ResponseOffset + 3)
            throw DriverException.ProtocolError(protocol, "read",
                $"unexpected response subheader 0x{header[0]:X2}, expected 0x80..0x83 " +
                "(is the port really A-compatible 1E?)");

        var endCode = header[1];
        if (endCode == Mc1eConstants.EndCodeNormal)
            return expectedDataBytes;

        return endCode == Mc1eConstants.EndCodeAbnormal ? 1 : 0;
    }

    public byte[] ParseRead(ReadOnlySpan<byte> frame, int count, bool bits, string? protocol = null)
    {
        protocol ??= Protocol;

        var expectedSubheader = (byte)(
            (bits ? Mc1eConstants.CommandReadBits : Mc1eConstants.CommandReadWords) + Mc1eConstants.ResponseOffset);

        var parsed = Parse(frame, expectedSubheader, "read", protocol);
        Mc1eEndCode.ThrowIfFailed(parsed.EndCode, parsed.Abnormal, "read", protocol);

        McGuards.GuardLength("read", parsed.Data.Length, DataBytes(count, bits), protocol);
        return parsed.Data;
    }

    public McEndResult ParseWrite(ReadOnlySpan<byte> frame, string? protocol = null)
    {
        protocol ??= Protocol;

        var parsed = Parse(frame, expectedSubheader: null, "write", protocol);

        // 位写回 82H、字写回 83H；接口这一层没有「写的是位还是字」的入参，
        // 所以只要求落在写命令的两支里——读响应被错配过来时仍然会当场失败。
        var subheader = parsed.Subheader;
        if (subheader != Mc1eConstants.CommandWriteBits + Mc1eConstants.ResponseOffset &&
            subheader != Mc1eConstants.CommandWriteWords + Mc1eConstants.ResponseOffset)
            throw DriverException.ProtocolError(protocol, "write",
                $"unexpected response subheader 0x{subheader:X2}, expected 0x82 or 0x83");

        // 写响应不带数据：带了说明对端把读响应错配过来了，当协议错，不猜。
        McGuards.GuardLength("write", parsed.Data.Length, 0, protocol);

        var result = Mc1eEndCode.Classify(parsed.EndCode, parsed.Abnormal);
        return new McEndResult(result.Ok, result.Kind, result.Description);
    }

    /// <summary>一次读请求的响应数据字节数：字 2 字节/点，位 2 点/字节（与 3E 相同）。</summary>
    public static int DataBytes(int count, bool bits) => McWords.DataBytes(count, bits);

    private readonly record struct Parsed(byte Subheader, byte EndCode, byte? Abnormal, byte[] Data);

    /// <summary>
    /// 拆 <c>副头 | 结束码 [| 异常码] | 数据</c>。
    /// <paramref name="expectedSubheader"/> 为 <c>null</c> 时由调用方自己判副头（写命令有两支）。
    /// </summary>
    private static Parsed Parse(
        ReadOnlySpan<byte> frame, byte? expectedSubheader, string op, string protocol)
    {
        if (frame.Length < Mc1eConstants.ResponseHeaderLength)
            throw DriverException.ProtocolError(protocol, op,
                $"response is {frame.Length} byte(s), expected at least {Mc1eConstants.ResponseHeaderLength}");

        var subheader = frame[0];
        if (expectedSubheader is { } expected && subheader != expected)
            throw DriverException.ProtocolError(protocol, op,
                $"unexpected response subheader 0x{subheader:X2}, expected 0x{expected:X2}");

        var endCode = frame[1];
        var offset = Mc1eConstants.ResponseHeaderLength;

        // 结束码非零时设备不发数据；5BH 例外，后面紧跟 1 字节异常码。
        byte? abnormal = null;
        if (endCode != Mc1eConstants.EndCodeNormal)
        {
            if (endCode == Mc1eConstants.EndCodeAbnormal && frame.Length > offset)
                abnormal = frame[offset++];

            return new Parsed(subheader, endCode, abnormal, frame[offset..].ToArray());
        }

        return new Parsed(subheader, endCode, null, frame[offset..].ToArray());
    }
}
