namespace Uic.Codec.Iec104;

/// <summary>
/// IEC 60870-5-104 的固定字段与容量上限。
///
/// 这里只放「协议本身规定」的数：APDU 长度边界、k/w 窗口默认值、U 帧功能码、
/// 常用 TypeID/COT 常量。地址字段尺寸（CA 2 字节 / IOA 3 字节）与 Mode 1（小端在前）
/// 不在这里重复，它们体现在 <see cref="Iec104Asdu"/> 的编解码里。
///
/// 默认端口 2404 是 IEC 60870-5-104 的 IANA 注册端口；现场常见 2404。
///
/// **分帧要点**：IEC 104 的 APDU 直接承载于 TCP 字节流，由「起始字节 0x68 + 1 字节长度」
/// 自定界，**没有 TPKT，也没有 COTP**（TPKT/COTP 是 S7comm 的 ISO-on-TCP 封装，不是 104）。
/// </summary>
public static class Iec104Constants
{
    /// <summary>IEC 60870-5-104 默认 TCP 端口（IANA 注册）。</summary>
    public const int DefaultPort = 2404;

    /// <summary>APCI 起始字节。</summary>
    public const byte StartByte = 0x68;

    /// <summary>APDU 长度字段最小值（只有 APCI 4 字节控制域，无 ASDU）。</summary>
    public const int MinApduLength = 4;

    /// <summary>APDU 长度字段最大值（APCI 4 + ASDU 最多 249）。</summary>
    public const int MaxApduLength = 253;

    /// <summary>ASDU 长度上限（APDU 上限 253 − APCI 4）。</summary>
    public const int MaxAsduLength = MaxApduLength - 4;

    /// <summary>k：发送方允许的未确认 I 帧上限（7.6 默认值）。</summary>
    public const int DefaultK = 12;

    /// <summary>w：接收方须在收到 w 个未确认 I 帧后回确认（7.6 默认值）。</summary>
    public const int DefaultW = 8;

    // ── U 帧功能码（CF1，第 1 控制字节） ──────────────────────────────────

    /// <summary>STARTDT act（启动数据传输，激活）。</summary>
    public const byte StartDtAct = 0x07;

    /// <summary>STARTDT con（启动数据传输，确认）。</summary>
    public const byte StartDtCon = 0x0B;

    /// <summary>STOPDT act（停止数据传输，激活）。</summary>
    public const byte StopDtAct = 0x13;

    /// <summary>STOPDT con（停止数据传输，确认）。</summary>
    public const byte StopDtCon = 0x23;

    /// <summary>TESTFR act（测试帧，激活）。</summary>
    public const byte TestFrAct = 0x43;

    /// <summary>TESTFR con（测试帧，确认）。</summary>
    public const byte TestFrCon = 0x83;

    // ── Type identification（TypeID） ─────────────────────────────────────

    /// <summary>M_SP_NA_1 单点信息（无时标）。</summary>
    public const byte TypeSinglePoint = 1;

    /// <summary>M_ME_NA_1 归一化测量值（无时标）。</summary>
    public const byte TypeMeasuredNormalized = 9;

    /// <summary>M_ME_NC_1 短浮点测量值（无时标）。</summary>
    public const byte TypeMeasuredFloat = 13;

    /// <summary>C_SC_NA_1 单点命令。</summary>
    public const byte TypeSingleCommand = 45;

    /// <summary>C_SE_NC_1 短浮点设定命令。</summary>
    public const byte TypeSetpointFloat = 50;

    /// <summary>C_IC_NA_1 总召唤命令。</summary>
    public const byte TypeInterrogation = 100;

    /// <summary>C_CS_NA_1 时钟同步命令。</summary>
    public const byte TypeClockSync = 103;

    // ── Cause of transmission（COT） ──────────────────────────────────────

    /// <summary>突发（spontaneous）。</summary>
    public const byte CotSpontaneous = 3;

    /// <summary>请求/被请求（requested）。</summary>
    public const byte CotRequested = 5;

    /// <summary>激活（activation）。</summary>
    public const byte CotActivation = 6;

    /// <summary>激活确认（activation confirmation）。</summary>
    public const byte CotActivationCon = 7;

    /// <summary>去激活（deactivation）。</summary>
    public const byte CotDeactivation = 8;

    /// <summary>去激活确认（deactivation confirmation）。</summary>
    public const byte CotDeactivationCon = 9;

    /// <summary>激活终止（activation termination）。</summary>
    public const byte CotActivationTerm = 10;

    /// <summary>站总召唤（interrogated by station，inrogen）。</summary>
    public const byte CotInterrogatedByStation = 20;

    /// <summary>COT：类型标识未知（错误原因）。</summary>
    public const byte CotUnknownTypeId = 44;

    /// <summary>COT：传输原因未知（错误原因）。</summary>
    public const byte CotUnknownCause = 45;

    /// <summary>COT：ASDU 公共地址未知（错误原因）。</summary>
    public const byte CotUnknownAsduAddress = 46;

    /// <summary>COT：信息对象地址未知（错误原因）。</summary>
    public const byte CotUnknownObjectAddress = 47;

    // ── 质量码位（SIQ / QDS） ─────────────────────────────────────────────

    /// <summary>SIQ/QDS 的 IV（无效）位：byte bit7。</summary>
    public const byte QualityInvalid = 0x80;

    /// <summary>SIQ/QDS 的 NT（非当前）位：byte bit6。</summary>
    public const byte QualityNotTopical = 0x40;

    /// <summary>SIQ/QDS 的 SB（替代值）位：byte bit5。</summary>
    public const byte QualitySubstituted = 0x20;

    /// <summary>SIQ/QDS 的 BL（阻塞）位：byte bit4。</summary>
    public const byte QualityBlocked = 0x10;

    /// <summary>单点 SIQ 的 SPI（单点值）位：byte bit0。</summary>
    public const byte SinglePointValue = 0x01;

    // ── 命令限定词 ────────────────────────────────────────────────────────

    /// <summary>单点命令 SCO 的 SCS（单点命令值）位：bit0（0 分/1 合）。</summary>
    public const byte SingleCommandOn = 0x01;

    /// <summary>总召唤 QOI=20（站召唤，station interrogation）。</summary>
    public const byte InterrogationStation = 20;

    /// <summary>公共地址上限（0xFFFF 保留为全局/广播）。</summary>
    public const int MaxCommonAddress = 0xFFFE;

    /// <summary>信息对象地址上限（3 字节）。</summary>
    public const int MaxObjectAddress = 0xFFFFFF;
}
