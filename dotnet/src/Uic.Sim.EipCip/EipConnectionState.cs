namespace Uic.Sim.EipCip;

/// <summary>
/// 一个连接的从站侧状态：协商出的连接 ID 与序号。ForwardOpen 由从站固定回
/// 成功响应 + 递增的 CID；驱动按响应里的起始序号递增发 SendUnitData，从站照单回显。
/// 断线重连时序号回到起始值，驱动据此识别错位（见 Task 7 回环用例）。
/// </summary>
public sealed class EipConnectionState
{
    public uint ConnectionId { get; set; }
    public int PacketSize { get; set; }
    public ushort Sequence { get; set; }
    public DateTimeOffset LastActivity { get; set; } = DateTimeOffset.UtcNow;

    /// <summary>记录最近一次 SendUnitData 的序号（错位帧检测用）。</summary>
    public ushort LastUnitDataSequence { get; set; }

    /// <summary>驱动断线重连后期望从站回到的起始序号（故障注入用）。</summary>
    public ushort ResyncSequence { get; set; }

    /// <summary>
    /// 故障注入：为 true 时从站拒绝 LargeForwardOpen（回 0x08 service not supported），
    /// 驱动必须回退标准 ForwardOpen（500B）。模拟只认标准连接的固件。
    /// </summary>
    public bool RejectLargeForwardOpen { get; set; }
}
