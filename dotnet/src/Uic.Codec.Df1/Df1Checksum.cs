namespace Uic.Codec.Df1;

/// <summary>
/// 两种链路层校验。都只算「应用层字节」，不含 <c>DLE</c>/<c>STX</c>/<c>ETX</c>：
/// BCC 的范围是 `DLE STX` 与 `DLE ETX` 之间的全部字节（p.5-4），
/// CRC 的范围是同一段字节 + <c>ETX</c>（p.5-6）。
///
/// 两者在手册里都有可复算的向量，用例逐字节钉住（BCC p.5-5、CRC p.5-7 的
/// 「Use this frame to validate the CRC」）。
/// </summary>
public static class Df1Checksum
{
    /// <summary>
    /// BCC：模 256 求和后取二进制补码（p.5-4）。
    /// 和正好是 0 时结果是 0（<c>0x100 - 0</c> 截成 1 字节），不是 0x100。
    /// </summary>
    public static byte Bcc(ReadOnlySpan<byte> payload)
    {
        var sum = 0;
        foreach (var b in payload) sum += b;

        return (byte)(0x100 - (sum & 0xFF));
    }

    /// <summary>
    /// CRC-16：多项式 `X^16 + X^15 + X^2 + X^0`（反向式 <c>0xA001</c>），初值 0，
    /// 每字节先与低 8 位异或再右移 8 次（p.5-6）。
    /// </summary>
    public static ushort Crc16(ReadOnlySpan<byte> bytes)
    {
        var crc = 0;

        foreach (var b in bytes)
        {
            crc ^= b;

            for (var bit = 0; bit < 8; bit++)
                crc = (crc & 1) != 0 ? (crc >> 1) ^ 0xA001 : crc >> 1;
        }

        return (ushort)crc;
    }

    /// <summary>
    /// 一帧的 CRC：报文 + <c>ETX</c>（p.5-6「using the value of the link-layer data
    /// bytes and the ETX byte」）。<c>DLE</c> 不计入。
    /// </summary>
    public static ushort FrameCrc(ReadOnlySpan<byte> payload)
    {
        // 报文最多 255 字节（Size 是单字节），栈上放得下，不必进堆。
        Span<byte> scratch = stackalloc byte[payload.Length + 1];
        payload.CopyTo(scratch);
        scratch[payload.Length] = Df1Constants.Etx;

        return Crc16(scratch);
    }

    /// <summary>按校验方式算一帧的校验字节（BCC 1 字节 / CRC 2 字节、低字节先）。</summary>
    public static byte[] Compute(ReadOnlySpan<byte> payload, Df1ChecksumKind kind)
    {
        if (kind == Df1ChecksumKind.Bcc) return new[] { Bcc(payload) };

        var crc = FrameCrc(payload);
        return new[] { (byte)(crc & 0xFF), (byte)(crc >> 8) };
    }

    /// <summary>
    /// 校验回包。长度必须与校验方式一致：BCC 1 字节、CRC 2 字节。
    /// 长度不符按 <c>false</c> 返回，由调用方落 Protocol 错（不猜「多出来的是什么」）。
    /// </summary>
    public static bool Verify(ReadOnlySpan<byte> payload, ReadOnlySpan<byte> check, Df1ChecksumKind kind)
    {
        var expected = Compute(payload, kind);
        return check.Length == expected.Length && check.SequenceEqual(expected);
    }
}
