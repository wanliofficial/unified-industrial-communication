namespace Uic.Codec.Iec104;

/// <summary>
/// APDU 控制域（APCI，4 字节）的帧格式与编/解。
///
/// 由 CF1 判格式（7.2.2）：
/// - I 帧：CF1 **bit0=0**（bit1 是 N(S) 的最低位，不能一起当格式位判——否则奇序号
///   I 帧的 CF1 低两位是 10，会被误判成 U 帧）；
/// - S 帧：CF1 低两位=01，仅确认收到的 I 帧（只带 N(R)）；
/// - U 帧：CF1 低两位=11，STARTDT/STOPDT/TESTFR 的 act/con，只带一个功能码。
///
/// 序号编码（图 6）：N(S) 占 CF1/CF2（低 15 位，左移 1，最低位恒 0）；N(R) 占 CF3/CF4。
/// 15 位模 32768（0..32767），回绕后从 0 继续。编/解都在本类型内完成，驱动不碰字节。
/// </summary>
public static class Iec104Apci
{
    /// <summary>序号模数（15 位）：0..32767。</summary>
    public const int SequenceModulus = 32768;

    private const byte SFrameFirstByte = 0x01;
    private const byte FormatMaskLow = 0x03;

    /// <summary>APCI 控制域固定 4 字节。</summary>
    public const int Length = 4;

    /// <summary>APDU = 起始字节 + 长度 + APCI(4) + [ASDU]。</summary>
    public const int HeaderLength = 6;

    /// <summary>APCI 帧格式。</summary>
    public enum Format : byte
    {
        /// <summary>编号信息传输（带 ASDU）。</summary>
        I = 0,

        /// <summary>编号监督（仅确认）。</summary>
        S = 1,

        /// <summary>未编号控制（STARTDT/STOPDT/TESTFR）。</summary>
        U = 2,
    }

    /// <summary>解析结果：格式 + 序号 + U 帧功能码（仅 U 帧有值）。</summary>
    public readonly record struct ApciFrame(Format Format, int SendSequence, int ReceiveSequence, byte UFunction);

    /// <summary>编一个 I 帧控制域：N(S)/N(R) 各 15 位，左移 1 后按低/高字节写入。</summary>
    public static byte[] IFrame(int sendSequence, int receiveSequence)
    {
        var ns = (ushort)(NormalizeSequence(sendSequence) << 1);
        var nr = (ushort)(NormalizeSequence(receiveSequence) << 1);
        return new[]
        {
            (byte)(ns & 0xFF),
            (byte)(ns >> 8),
            (byte)(nr & 0xFF),
            (byte)(nr >> 8),
        };
    }

    /// <summary>编一个 S 帧控制域（CF1=01，CF2=00，N(R) 在 CF3/CF4）。</summary>
    public static byte[] SFrame(int receiveSequence)
    {
        var nr = (ushort)(NormalizeSequence(receiveSequence) << 1);
        return new byte[] { SFrameFirstByte, 0x00, (byte)(nr & 0xFF), (byte)(nr >> 8) };
    }

    /// <summary>编一个 U 帧控制域：CF1=功能码，其余三字节 0。</summary>
    public static byte[] UFrame(byte function)
    {
        if (!IsUFunction(function))
            throw new ArgumentException($"0x{function:X2} is not a valid U-frame function", nameof(function));
        return new byte[] { function, 0x00, 0x00, 0x00 };
    }

    /// <summary>解析 4 字节控制域：按 CF1 最低两位判 I/S/U 并解出序号或功能码。</summary>
    public static ApciFrame Parse(ReadOnlySpan<byte> control)
    {
        if (control.Length < Length)
            throw new FormatException("IEC 104 APCI control field is shorter than 4 bytes");

        var cf1 = control[0];
        var lowBits = (byte)(cf1 & FormatMaskLow);

        // I 帧只要求 CF1 bit0=0：bit1 属于 N(S)，奇序号 I 帧的 CF1 低两位是 0b10。
        if ((cf1 & 0x01) == 0x00)
        {
            // I 帧：N(S) = CF1..CF2 右移 1，N(R) = CF3..CF4 右移 1。
            var send = ((control[1] << 8) | cf1) >> 1;
            var receive = ((control[3] << 8) | control[2]) >> 1;
            return new ApciFrame(Format.I, send & 0x7FFF, receive & 0x7FFF, 0);
        }

        if (lowBits == 0x01)
        {
            var receive = ((control[3] << 8) | control[2]) >> 1;
            return new ApciFrame(Format.S, 0, receive & 0x7FFF, 0);
        }

        // U 帧：CF1 本身即功能码（最低两位 11）。
        if (!IsUFunction(cf1))
            throw new FormatException($"IEC 104 U-frame function 0x{cf1:X2} is not recognised");
        return new ApciFrame(Format.U, 0, 0, cf1);
    }

    /// <summary>15 位序号归一到 0..32767（发送前/接收后各归一次，回绕不越界）。</summary>
    public static int NormalizeSequence(int value) =>
        ((value % SequenceModulus) + SequenceModulus) % SequenceModulus;

    /// <summary>判断一个字节是否为合法 U 帧功能码（STARTDT/STOPDT/TESTFR 的 act/con）。</summary>
    public static bool IsUFunction(byte value) => value is
        Iec104Constants.StartDtAct or Iec104Constants.StartDtCon or
        Iec104Constants.StopDtAct or Iec104Constants.StopDtCon or
        Iec104Constants.TestFrAct or Iec104Constants.TestFrCon;
}
