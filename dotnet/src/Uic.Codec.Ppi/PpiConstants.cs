namespace Uic.Codec.Ppi;

/// <summary>
/// 西门子 S7-200 PPI（RS-485 编程口 / PPI 电缆）的链路层常量与上限。
///
/// 数值来源：libnodave（开源参考实现）的 <c>nodave.h</c> 与 <c>testPPI.c</c>，以及逐字节
/// 拆解的公开读写抓包示例。PPI 是西门子半专有协议（规范 order number 6ES7 298-8GA00-8XH0
/// 已停售、NDA 后绝版），帧布局 / FCS / 事务流程都以此为准，不靠「看起来合理」。
///
/// 与 MC 的 1C、AB 的 DF1 一样，这里是「一份事实」：帧层、驱动、从站与用例都从它取控制码
/// 与上限，不在各处各写一个 <c>0x6C</c>。
/// </summary>
public static class PpiConstants
{
    /// <summary>协议名（注册表、错误消息与单例键共用）。</summary>
    public const string ProtocolName = "siemens-ppi";

    // ── 链路层定界符 ──────────────────────────────────────────────────────

    /// <summary>变长帧（SD2）起始定界符。</summary>
    public const byte Sd = 0x68;

    /// <summary>短帧（SD1）起始定界符（确认 / 应答）。</summary>
    public const byte Sd1 = 0x10;

    /// <summary>结束定界符。</summary>
    public const byte Ed = 0x16;

    // ── 功能码（FC）────────────────────────────────────────────────────────

    /// <summary>读变量：外层 FC，内层是 S7 READ（func 0x04）。</summary>
    public const byte FcRead = 0x6C;

    /// <summary>写变量：外层 FC，内层是 S7 WRITE（func 0x05）。</summary>
    public const byte FcWrite = 0x7C;

    /// <summary>从站回的数据帧外层 FC（响应帧的 FC）。</summary>
    public const byte FcData = 0x08;

    /// <summary>主站对从站 <c>E5</c> 的「请执行」确认帧 FC。</summary>
    public const byte FcConfirm = 0x5C;

    // ── 从站应答单字节 ────────────────────────────────────────────────────

    /// <summary>从站「已收到命令」（PPI 两段式事务的第一步）。</summary>
    public const byte Ack = 0xE5;

    /// <summary>从站「已收到命令」（另一种应答，本版识别但主站不主动发）。</summary>
    public const byte AckAlt = 0xF9;

    // ── 站号 ──────────────────────────────────────────────────────────────

    /// <summary>PPI 地址上限（2..126 有效，0 为广播）。</summary>
    public const int MaxStation = 126;

    /// <summary>缺省从站（PLC）站号。</summary>
    public const int DefaultStation = 2;

    /// <summary>缺省主站（PC / PPI 电缆）站号。</summary>
    public const int DefaultMaster = 0;

    // ── 传输上限 ──────────────────────────────────────────────────────────

    /// <summary>单帧读上限（字节）。公开示例「最多 208 字节」，取保守值。</summary>
    public const int MaxReadBytes = 208;

    /// <summary>单帧写上限（字节）。</summary>
    public const int MaxWriteBytes = 208;

    // ── 重试 / 超时 ───────────────────────────────────────────────────────

    /// <summary>缺省重试次数。</summary>
    public const int DefaultRetries = 3;

    /// <summary>缺省单次事务超时（毫秒）。</summary>
    public const int DefaultTimeoutMs = 1000;

    // ── 区码 ──────────────────────────────────────────────────────────────

    // S7-200 的数据区码与 S7-300/400 一致（libnodave nodave.h）；V 内存 = area 0x84 + DB1。
    /// <summary>输入（I）→ area 0x81，DB0。</summary>
    public const byte AreaInput = 0x81;

    /// <summary>输出（Q）→ area 0x82，DB0。</summary>
    public const byte AreaOutput = 0x82;

    /// <summary>位存储区（M）→ area 0x83，DB0。</summary>
    public const byte AreaFlag = 0x83;

    /// <summary>数据块（DB）。S7-200 的 V 内存 = area 0x84 + DB1。</summary>
    public const byte AreaDataBlock = 0x84;

    /// <summary>模拟输入（AI）→ area 0x06，DB0，字读写（本版只字、不位）。</summary>
    public const byte AreaAnalogIn = 0x06;

    /// <summary>模拟输出（AQ）→ area 0x07，DB0，字读写（本版只字、不位）。</summary>
    public const byte AreaAnalogOut = 0x07;

    /// <summary>V 内存恒映射到 DB1（libnodave 口径）。</summary>
    public const int VMemoryDb = 1;
}
