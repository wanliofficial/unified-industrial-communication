using System.Buffers.Binary;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// MC 线上数据的字节序与位打包。
///
/// 3E 二进制帧里 16 位寄存器**低字节在前**，而 <c>Uic.Driver/ValueCodec</c> 的
/// 四态字节序（ABCD/CDAB/…）是按「大端寄存器序列」定义的。若把线上字节原样交给
/// ValueCodec，16 位读数会整体字节交换，而 32 位读数又需要另一种顺序——
/// 同一个 byteOrder 设置不可能同时满足两种宽度。
///
/// 所以在这里先把每个 16 位寄存器的两个字节对调，得到大端寄存器序列；之后四态
/// 与数组语义与 Modbus 完全一致。这是 MC 的协议属性，不是第二份字节序实现。
/// </summary>
public static class McWords
{
    /// <summary>把每个 16 位寄存器的两个字节对调（自反操作）。尾部奇数字节保持不变。</summary>
    public static void SwapInPlace(Span<byte> raw)
    {
        for (var i = 0; i + 1 < raw.Length; i += 2)
            (raw[i], raw[i + 1]) = (raw[i + 1], raw[i]);
    }

    /// <summary>
    /// 一次读请求的响应数据字节数：位 2 点/字节、字 2 字节/点。
    /// 3E 与 1E 的位/字打包完全一致，所以这条公式两代共用（驱动按它算收帧长度）。
    /// </summary>
    public static int DataBytes(int count, bool bits) => bits ? (count + 1) / 2 : count * 2;

    /// <summary>取大端 16 位字（已 <see cref="SwapInPlace"/> 之后的缓冲）。</summary>
    public static ushort ReadWord(ReadOnlySpan<byte> two) => BinaryPrimitives.ReadUInt16BigEndian(two);

    /// <summary>按 MC 线上顺序（小端）写一个 16 位字，供从站组响应。</summary>
    public static void WriteWordLittleEndian(Span<byte> two, ushort value)
        => BinaryPrimitives.WriteUInt16LittleEndian(two, value);

    public static bool Bit(ushort word, int bit) => ((word >> bit) & 1) != 0;

    /// <summary>单个位的线上数据：位在字节的高 4 位（bit4）。</summary>
    public static byte PackSingleBit(bool on) => on ? (byte)0x10 : (byte)0x00;

    /// <summary>位单位回包里，字节内第 0 个点在高 4 位、第 1 个点在低 4 位。</summary>
    public static bool UnpackBit(byte packed, int indexInByte) => indexInByte == 0
        ? (packed & 0x10) != 0
        : (packed & 0x01) != 0;

    /// <summary>把一对位打包成一个字节；第二个点不存在时低 4 位补 0。</summary>
    public static byte PackPair(bool first, bool second)
        => (byte)((first ? 0x10 : 0x00) | (second ? 0x01 : 0x00));
}