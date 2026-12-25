namespace Uic.Codec.Df1;

/// <summary>
/// DF1 全双工的常量与上限。数值全部来自《DF1 Protocol and Command Set Reference
/// Manual》Publication 1770-6.5.16（1996-10），页码见各处注释。
///
/// 与 MC 的 1C 一样，这里是「一份事实」：帧层、驱动、从站与用例都从它取控制码与
/// 上限，不在各处各写一个 <c>0x10</c>。
/// </summary>
public static class Df1Constants
{
    /// <summary>协议名（注册表、错误消息与单例键共用）。</summary>
    public const string ProtocolName = "ab-df1";

    // ── 链路层控制码（p.2-7 Table 2.D）────────────────────────────────

    /// <summary>转义字节。数据里出现它必须发两遍（p.5-4）。</summary>
    public const byte Dle = 0x10;

    /// <summary>帧起（`DLE STX`）。</summary>
    public const byte Stx = 0x02;

    /// <summary>帧止（`DLE ETX`）。</summary>
    public const byte Etx = 0x03;

    /// <summary>链路层确认（`DLE ACK`）。</summary>
    public const byte Ack = 0x06;

    /// <summary>链路层否认（`DLE NAK`）。</summary>
    public const byte Nak = 0x0F;

    /// <summary>「请重发上一次响应」（`DLE ENQ`，p.4-5）。</summary>
    public const byte Enq = 0x05;

    /// <summary>半双工轮询的空应答（`DLE EOT`）。本版只识别，不处理。</summary>
    public const byte Eot = 0x04;

    // ── 应用层（p.6-3）──────────────────────────────────────────────────

    /// <summary>受保护命令组（本版只实现 <c>0F</c> 组）。</summary>
    public const byte CommandProtected = 0x0F;

    /// <summary>回包标志位：命令码 + <c>0x40</c>（p.6-5）。</summary>
    public const byte ReplyBit = 0x40;

    /// <summary>protected typed logical read with three address fields（p.7-17）。</summary>
    public const byte FunctionRead = 0xA2;

    /// <summary>protected typed logical write with three address fields（p.7-18）。</summary>
    public const byte FunctionWrite = 0xAA;

    /// <summary>命令报文里的 STS 恒为 0（p.6-6）。</summary>
    public const byte StatusOk = 0x00;

    /// <summary>STS 等于它时后面跟一个 EXT STS 字节（p.6-6）。</summary>
    public const byte StatusExtended = 0xF0;

    /// <summary>节点号上限：DF1 是 0–376 八进制 = 0–254（p.6-4）。</summary>
    public const int MaxStation = 254;

    /// <summary>
    /// 缺省目标节点号。SLC 5/03、5/04 的 DF1 通道出厂节点号是 1；<c>0</c> 留给
    /// 「由接口模块回填本节点号」（p.6-4），不能当缺省。
    /// </summary>
    public const byte DefaultStation = 1;

    // ── 上限与缺省（p.7-17 / p.7-18）───────────────────────────────────

    /// <summary>单帧读上限：SLC 5/03、5/04（DF1，无 IP）236 字节。</summary>
    public const int DefaultReadBytes = 236;

    /// <summary>单帧写上限：同上 234 字节。</summary>
    public const int DefaultWriteBytes = 234;

    /// <summary><c>Size</c> 是单字节，所以数据区永远不超过 255。</summary>
    public const int MaxPayload = 255;

    /// <summary>手册缺省的重发次数（3 次 NAK、3 次 ENQ，p.4-6）。</summary>
    public const int DefaultRetries = 3;

    /// <summary>单步超时缺省 1000 ms（手册写「约 1 s」，p.14-5）。</summary>
    public const int DefaultTimeoutMs = 1000;

    /// <summary>探活地址缺省：SLC/MicroLogix 的缺省整数文件 <c>N7:0</c>。</summary>
    public const string DefaultProbeAddress = "N7:0";

    /// <summary>地址字段 ≥255 时先写这个哨兵，再跟 2 字节低字节先（p.7-17）。</summary>
    public const byte ExpandedIndex = 0xFF;
}

/// <summary>
/// 链路层校验方式。它是**模块侧设置**（SLC 通道 0 的「校验」选项），主站必须跟随：
/// 用 BCC 的端口收到 CRC 帧会一直 NAK。放进单例键，两种校验的通道不共用会话。
/// </summary>
public enum Df1ChecksumKind
{
    /// <summary>模 256 补码和校验，1 字节（p.5-4）。</summary>
    Bcc,

    /// <summary>CRC-16（<c>0xA001</c>，初值 0），2 字节、低字节先（p.5-6）。</summary>
    Crc,
}
