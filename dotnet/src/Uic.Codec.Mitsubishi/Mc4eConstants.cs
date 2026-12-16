namespace Uic.Codec.Mitsubishi;

/// <summary>
/// iQ-R 的 4E 帧常量。全部出自三菱《MELSEC Communication Protocol Reference Manual》
/// SH-080008-AB 第 5 章（p.39–44）与第 8 章（p.65–96）。
///
/// 4E 与 3E 的差别只有三处（手册 p.40 明写「4E frame: A message format that a
/// "Serial No." is added to 3E frame」）：
/// <list type="number">
/// <item>副头多 4 字节：序号 2（小端）+ 保留 2；</item>
/// <item>软元件区 6 → 8 字节：设备号 3 → 4、设备码 1 → 2；</item>
/// <item>子命令 <c>0000/0001</c> → <c>0002/0003</c>（iQ-R 方言）。</item>
/// </list>
/// 访问路径、长度字段口径、监视定时器、端码、数据表示与 3E 完全一致。
/// </summary>
public static class Mc4eConstants
{
    // 副头：请求 5400H，响应 D400H（p.42）。
    public const byte RequestSubheader0 = 0x54;
    public const byte RequestSubheader1 = 0x00;
    public const byte ResponseSubheader0 = 0xD4;
    public const byte ResponseSubheader1 = 0x00;

    /// <summary>
    /// 请求序号。手册 p.42：序号是「外部设备侧为识别报文而加的任意值」，响应原样回显。
    /// 本驱动严格一问一答、不并发，所以固定一个值即可；序号进不了单例键（codec 无状态）。
    /// </summary>
    public const ushort SerialNumber = 0x0001;

    // 命令：0401 批量读，1401 批量写（p.86/92）。
    public const ushort CommandBatchRead = 0x0401;
    public const ushort CommandBatchWrite = 0x1401;

    // 子命令：iQ-R 是 0002 字单位、0003 位单位（p.86/90）；Q/L 的 0000/0001 不适用。
    public const ushort SubcommandWord = 0x0002;
    public const ushort SubcommandBit = 0x0003;

    /// <summary>副头 6 字节：<c>54 00</c> + 序号 2 + 保留 2。</summary>
    public const int SubheaderLength = 6;

    /// <summary>访问路径 5 字节：网络号 1 + PC 号 1 + I/O 号 2 + 站号 1（p.45）。</summary>
    public const int RouteLength = 5;

    /// <summary>长度字段偏移：副头 6 + 路径 5 = 11。</summary>
    public const int LengthFieldOffset = 11;

    /// <summary>头固定部分 13 字节：副头 6 + 路径 5 + 数据长度 2（到长度字段为止）。</summary>
    public const int HeaderLength = 13;

    /// <summary>请求数据起点：头 13 + 监视定时器 2 = 15。</summary>
    public const int RequestDataOffset = 15;

    /// <summary>命令区 4 字节：命令 2 + 子命令 2。</summary>
    public const int CommandLength = 4;

    /// <summary>软元件区 8 字节：设备号 4 + 设备码 2 + 点数 2（p.65）。</summary>
    public const int DeviceAreaLength = 8;

    /// <summary>
    /// 设备号字段是 4 字节（0..0xFFFFFFFF），但 <c>PointAddress.Offset</c> 是 <c>int</c>，
    /// 所以实际可表达的上限是 <see cref="int.MaxValue"/>。
    /// </summary>
    public const int MaxOffset = int.MaxValue;

    // 批量上限：iQ-R + E71 二进制列（p.87/91/93/96）。3E 的 480/3584 是 Q/L 的保守子集。
    public const int MaxReadWords = 960;
    public const int MaxReadBits = 7168;
    public const int MaxWriteWords = 960;
    public const int MaxWriteBits = 7168;
}
