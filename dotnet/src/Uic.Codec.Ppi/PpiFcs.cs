using Uic.Driver;

namespace Uic.Codec.Ppi;

/// <summary>
/// PPI 链路层的校验和（FCS）与长度口径。
///
/// <para><b>FCS</b> = 从 <c>DA</c>（含）到末数据字节（含，即 S7 作业最后一字节）的算术累加和
/// <b>mod 256</b>。<b>不是</b>异或，<b>不</b>含 <c>SD/LE/LER/第二个 SD</c>，也<b>不</b>含 FCS 自身。
/// 这一条是 PPI 最容易写错的地方：写成异或或从帧首开始累加，都会让 PLC 判成校验错、不回数据帧，
/// 现象是「发了就 timeout」。</para>
///
/// <para><b>LE = LER</b> = 上述同一段（DA 到末数据字节）的字节数 = 整帧长 − 6。</para>
///
/// 手算验证（读 VB100，DA=02 SA=00 FC=6C，S7 载荷 24 字节）：
/// <code>
/// 求和 = 02+00+6C + (32+01+00+00+00+00+00+0E+00+00+04+01+12+0A+10+02+00+01+00+01+84+00+03+20)
///      = 0x6E + 0x1D = 0x8B
/// </code>
/// 公开示例该帧 FCS = <c>8B</c> ✓（<c>68 1B 1B 68 02 00 6C … 03 20 8B 16</c>）。
/// </code>
/// </summary>
public static class PpiFcs
{
    /// <summary>累加和 mod 256（FCS）。覆盖 DA 到末数据字节。</summary>
    public static byte SumCheck(ReadOnlySpan<byte> daThroughData)
    {
        var sum = 0;
        foreach (var b in daThroughData)
            sum += b;
        return (byte)(sum & 0xFF);
    }
}
