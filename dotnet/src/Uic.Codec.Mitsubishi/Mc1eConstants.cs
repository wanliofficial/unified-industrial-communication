using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// A 兼容 1E 帧的常量。全部出自三菱《MELSEC Communication Protocol Reference Manual》
/// SH-080008-AB 第 18 章（p.391–431）与附录 5 的 1E 表（p.470）。
///
/// 与 3E 最本质的差别**不是**副头字节，而是「没有长度字段」：请求是
/// <c>副头 1 + PC 号 1 + 监视定时器 2 + 软元件区 8 + 写数据</c>，
/// 响应是 <c>副头 1 + 结束码 1 + 数据</c>。整帧长度只能由请求推算，
/// 所以收帧必须先读 2 字节再按 <see cref="Mc1eCodec.ResponseBodyLength"/> 算剩余。
/// </summary>
public static class Mc1eConstants
{
    // 请求副头（p.392）。
    public const byte CommandReadBits = 0x00;
    public const byte CommandReadWords = 0x01;
    public const byte CommandWriteBits = 0x02;
    public const byte CommandWriteWords = 0x03;

    /// <summary>响应副头 = 请求副头 + 0x80（p.392 表）。</summary>
    public const byte ResponseOffset = 0x80;

    /// <summary>软元件区末尾的固定值，恒 0（p.403/405）。</summary>
    public const byte FixedValue = 0x00;

    /// <summary>站头：副头 1 + PC 号 1 + ACPU 监视定时器 2。</summary>
    public const int StationHeaderLength = 4;

    /// <summary>软元件区：起始软元件号 4 + 软元件代码 2 + 点数 1 + 固定值 1。</summary>
    public const int DeviceAreaLength = 8;

    /// <summary>响应头：副头 1 + 结束码 1。**没有长度字段**。</summary>
    public const int ResponseHeaderLength = 2;

    /// <summary>
    /// 每帧点数上限。点数字段只占 1 字节（p.402），所以位/字的读/写都是 256：
    /// 字读 256 点、字写 256 点、位读 256 点、位写 256 点（附录 5，p.470）。
    /// </summary>
    public const int MaxPoints = 256;

    /// <summary>点数字段写 <c>00H</c> 表示 256（p.402）——1E 里唯一一个「0 不是 0」的字段。</summary>
    public static byte EncodePoints(int count) => (byte)(count == MaxPoints ? 0 : count);

    public static int DecodePoints(byte encoded) => encoded == 0 ? MaxPoints : encoded;

    /// <summary>结束码 <c>5BH</c> 后面还跟 1 字节异常码（p.395）。</summary>
    public const byte EndCodeAbnormal = 0x5B;

    public const byte EndCodeNormal = 0x00;

    /// <summary>异常码 <c>10H</c>：PC 号错误（p.395 的例子）。</summary>
    public const byte AbnormalPcNumber = 0x10;
}
