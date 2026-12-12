using Uic.Driver;

namespace Uic.Codec.Iec104;

/// <summary>
/// APDU 分帧：<c>0x68 | length | APCI(4) | [ASDU]</c>，直接承载于 TCP 字节流。
///
/// IEC 60870-5-104 不像 S7comm 那样套 TPKT/COTP：一帧由「起始字节 0x68 + 1 字节长度」
/// 自定界，没有连接请求/确认握手，TCP 建链后直接发 STARTDT。长度字段 = APCI(4) + ASDU 长度，
/// 取值 4..253；整包 = 2 + 长度，最多 255 字节。
///
/// 长度是**单字节**（这点和 ASDU 内部的 2 字节 CA、3 字节 IOA 不同，也和大端/小端都无关），
/// 因此只做范围校验、不做字节序换算。读帧时先读 2 字节头拿长度，再读剩余 2+长度−2 字节。
/// </summary>
public static class Iec104Apdu
{
    private const string Protocol = "iec104";

    /// <summary>起始字节 + 长度字段。</summary>
    public const int PreambleLength = 2;

    /// <summary>按 APDU 格式拼一帧：<c>68 len control(4) asdu</c>。</summary>
    public static byte[] Build(ReadOnlySpan<byte> control, ReadOnlySpan<byte> asdu = default)
    {
        if (control.Length != Iec104Apci.Length)
            throw new ArgumentException(
                $"IEC 104 APCI control field must be {Iec104Apci.Length} bytes, got {control.Length}",
                nameof(control));

        var length = Iec104Apci.Length + asdu.Length;
        if (length < Iec104Constants.MinApduLength || length > Iec104Constants.MaxApduLength)
            throw new ArgumentException(
                $"IEC 104 APDU length field {length} is outside " +
                $"{Iec104Constants.MinApduLength}..{Iec104Constants.MaxApduLength}",
                nameof(asdu));

        var frame = new byte[PreambleLength + length];
        frame[0] = Iec104Constants.StartByte;
        frame[1] = (byte)length;
        control.CopyTo(frame.AsSpan(PreambleLength));
        asdu.CopyTo(frame.AsSpan(PreambleLength + Iec104Apci.Length));
        return frame;
    }

    /// <summary>
    /// 校验帧头并返回「整包长度」（含起始字节与长度字段），供读帧循环按此长度收满。
    ///
    /// 只读前 2 字节即可判定：起始字节必须是 0x68，长度字段必须落在 4..253，
    /// 且缓冲区已含整包。返回值 = 2 + length。
    /// </summary>
    public static int ParseLength(ReadOnlySpan<byte> buffer)
    {
        if (buffer.Length < PreambleLength)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 APDU is {buffer.Length} bytes; the start+length preamble needs {PreambleLength}");

        if (buffer[0] != Iec104Constants.StartByte)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 APDU must start with 0x{Iec104Constants.StartByte:X2}, got 0x{buffer[0]:X2}");

        var length = buffer[1];
        if (length < Iec104Constants.MinApduLength || length > Iec104Constants.MaxApduLength)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 APDU length field {length} is outside " +
                $"{Iec104Constants.MinApduLength}..{Iec104Constants.MaxApduLength}");

        var total = PreambleLength + length;
        if (buffer.Length < total)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 APDU header says {total} bytes but only {buffer.Length} are buffered");

        return total;
    }

    /// <summary>拆开一帧为控制域与 ASDU（不含起止字节与长度字段）。</summary>
    public static (ReadOnlyMemory<byte> Control, ReadOnlyMemory<byte> Asdu) Split(ReadOnlyMemory<byte> frame)
    {
        var total = ParseLength(frame.Span);
        if (frame.Length != total)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 APDU buffer is {frame.Length} bytes but header says {total}");

        var start = PreambleLength;
        return (
            frame.Slice(start, Iec104Apci.Length),
            frame.Slice(start + Iec104Apci.Length, total - start - Iec104Apci.Length));
    }
}
