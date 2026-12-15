using System.Globalization;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 计算机链接 1C 帧的常量。全部出自三菱《MELSEC Communication Protocol
/// Reference Manual》SH-080008-AB 第 17 章（p.344–369）与附录 5 的 1C 表（p.469）。
///
/// 与 3E/1E 最本质的差别是**没有长度字段、没有副头**：一帧的边界由控制码
/// （<c>ENQ/ACK/NAK/STX/ETX</c>）与和校验给出，数据区是 ASCII 十六进制文本。
/// 回包剩余长度只能按「控制码 + 请求点数」推算——所以 <see cref="Mc1cCodec.HeaderLength"/>
/// 取 1（控制码），而不是像 3E 那样读 9 字节头。
///
/// 消息封装格式见 <see cref="Mc1cFormat"/>：格式 1 与格式 4 的报文体相同，只差尾部
/// <c>CR LF</c>（p.32）。
/// </summary>
public static class Mc1cConstants
{
    // ── 控制码（p.29 / p.344）────────────────────────────────────────────

    /// <summary>请求起始。</summary>
    public const byte Enq = 0x05;

    /// <summary>正常完成且带数据（读响应）。</summary>
    public const byte Stx = 0x02;

    /// <summary>数据区结束。</summary>
    public const byte Etx = 0x03;

    /// <summary>正常完成且无数据（写响应）。</summary>
    public const byte Ack = 0x06;

    /// <summary>异常完成，后跟 2 字符错误码。</summary>
    public const byte Nak = 0x15;

    /// <summary>回车（格式 4 的报文尾）。</summary>
    public const byte Cr = 0x0D;

    /// <summary>换行（格式 4 的报文尾）。</summary>
    public const byte Lf = 0x0A;

    /// <summary>
    /// 报文尾部长度（字节）：格式 1 为 0，格式 4 为 2（<c>CR LF</c>）。
    /// 收帧时所有「从尾部倒数」的索引都要按它偏移。
    /// </summary>
    public static int TrailerLength(Mc1cFormat format) => format switch
    {
        Mc1cFormat.Format1 => 0,
        Mc1cFormat.Format4 => 2,
        _ => throw new ArgumentOutOfRangeException(nameof(format), format, "unsupported 1C frame format"),
    };

    // ── 命令（p.349；这里是 ACPU 通用命令，AnA/AnU 的 JR/QR/JW/QW 不做）──

    public const string CommandReadBits = "BR";
    public const string CommandReadWords = "WR";
    public const string CommandWriteBits = "BW";
    public const string CommandWriteWords = "WW";

    public static bool IsCommand(string command) => command is
        CommandReadBits or CommandReadWords or CommandWriteBits or CommandWriteWords;

    public static bool IsBitCommand(string command) => command is CommandReadBits or CommandWriteBits;

    public static bool IsWriteCommand(string command) => command is CommandWriteBits or CommandWriteWords;

    // ── 每帧上限（附录 5，p.469）────────────────────────────────────────

    /// <summary>位读 256 点。</summary>
    public const int MaxReadBits = 256;

    /// <summary>位写 160 点。</summary>
    public const int MaxWriteBits = 160;

    /// <summary>字读 64 字。</summary>
    public const int MaxReadWords = 64;

    /// <summary>字写 64 字。</summary>
    public const int MaxWriteWords = 64;

    public static int MaxPoints(bool bits, bool write) => (bits, write) switch
    {
        (true, false) => MaxReadBits,
        (true, true) => MaxWriteBits,
        (false, false) => MaxReadWords,
        _ => MaxWriteWords,
    };

    // ── 字段长度（字符）──────────────────────────────────────────────────

    /// <summary>站号 2 字符（<c>00</c>–<c>1F</c>）。</summary>
    public const int StationLength = 2;

    /// <summary>PC 号 2 字符（<c>FF</c> 本站）。</summary>
    public const int PcLength = 2;

    /// <summary>命令 2 字符。</summary>
    public const int CommandLength = 2;

    /// <summary>消息等待 1 字符（10 ms 单位，0–F）。</summary>
    public const int MessageWaitLength = 1;

    /// <summary>点数 2 字符（<c>00</c> = 256）。</summary>
    public const int PointCountLength = 2;

    /// <summary>和校验 2 字符（两位十六进制）。</summary>
    public const int SumLength = 2;

    /// <summary>软元件编号位数：定时器/计数器 3 位，其余 4 位（p.351）。</summary>
    public const int DeviceNumberLength = 4;

    /// <summary>定时器/计数器的编号位数（<c>TS/TC/CS/CC/TN/CN</c>）。</summary>
    public const int TimerCounterNumberLength = 3;

    /// <summary>消息等待上限（15 × 10 ms = 150 ms，p.345）。</summary>
    public const int MaxMessageWait = 15;

    // ── 点数与和校验的表示 ───────────────────────────────────────────────

    /// <summary>
    /// 点数 → 2 字符十六进制。<c>256</c> 写成 <c>00</c>（p.353 唯一一个「0 不是 0」的字段）。
    /// </summary>
    public static string EncodePointCount(int count) => (count == 256 ? 0 : count)
        .ToString("X2", CultureInfo.InvariantCulture);

    /// <summary>2 字符十六进制 → 点数（<c>00</c> = 256）。</summary>
    public static int DecodePointCount(ReadOnlySpan<char> text)
    {
        if (!int.TryParse(text, NumberStyles.AllowHexSpecifier, CultureInfo.InvariantCulture, out var value))
            throw new FormatException($"'{text.ToString()}' is not a hexadecimal point count");

        return value == 0 ? 256 : value;
    }

    /// <summary>
    /// 和校验：和校验范围内各**字节**之和的低 8 位，写成两位**大写**十六进制。
    /// 范围是「站号起至最后一个请求数据字符」，<c>ENQ</c> 与和校验自身都不计入（p.29 的例子）。
    /// </summary>
    public static string Sum(ReadOnlySpan<byte> body)
    {
        var sum = 0;
        foreach (var b in body) sum += b;

        return (sum & 0xFF).ToString("X2", CultureInfo.InvariantCulture);
    }
}

/// <summary>
/// 1C 帧的消息封装格式。格式 1 与格式 4 的**报文体完全相同**，只差报文尾部是否
/// 追加 <c>CR LF</c>（p.32）：格式 4 = 格式 1 + <c>0DH 0AH</c>。格式是**模块侧设置**
/// （Engineering 工具里选），主站必须跟随，不能从回包里猜。
///
/// 只做 1 与 4：格式 2（<c>Block No.</c> 分片）、格式 3（<c>STX</c> 驱动请求）、
/// 格式 5（二进制 <c>DLE/STX…DLE/ETX</c>）是另外的封装，不在本枚举里。
/// </summary>
public enum Mc1cFormat
{
    /// <summary>格式 1：报文体直接以和校验收尾，无 <c>CR LF</c>。</summary>
    Format1 = 1,

    /// <summary>格式 4：报文体 + 和校验之后追加 <c>CR LF</c>（p.32）。</summary>
    Format4 = 4,
}
