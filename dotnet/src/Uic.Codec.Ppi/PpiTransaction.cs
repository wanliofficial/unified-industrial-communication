using Uic.Driver;

namespace Uic.Codec.Ppi;

/// <summary>
/// PPI 两段式事务的字节序列编排（纯函数，供驱动调用、供用例断言）。
///
/// PPI 的读写要往复两次才完成一次数据交换（spec §1.2）：
/// <code>
/// 主站 ──作业帧 FC=6C/7C──▶ 从站
/// 主站 ◀── E5（已收到）──── 从站
/// 主站 ──确认帧 10..5C..16─▶ 从站
/// 主站 ◀── 数据帧 FC=08（读）/ E5（写）─ 从站
/// </code>
///
/// <para><see cref="ReadSteps"/> 返回主站要发的两帧 [作业, 确认]；
/// <see cref="WriteSteps"/> 同（写作业也是先 E5 再确认）。驱动按序发、按对端应答推进：
/// 收到 <c>E5</c>/<c>F9</c> 才发确认；收到数据帧（<c>68 …</c>）说明对端走的是「一阶段」从站，
/// 直接用它（<see cref="NeedsConfirm"/>）。</para>
/// </summary>
public static class PpiTransaction
{
    /// <summary>读事务的主站序列：先读作业，收到 E5 后再发确认。</summary>
    public static byte[][] ReadSteps(ReadOnlySpan<byte> s7Job, byte da = PpiConstants.DefaultStation, byte sa = PpiConstants.DefaultMaster)
        => [PpiFrame.EncodeRead(s7Job, da, sa), PpiFrame.EncodeConfirm(da, sa)];

    /// <summary>写事务的主站序列：先写作业，收到 E5 后再发确认（写确认后再回 E5）。</summary>
    public static byte[][] WriteSteps(ReadOnlySpan<byte> s7Job, byte da = PpiConstants.DefaultStation, byte sa = PpiConstants.DefaultMaster)
        => [PpiFrame.EncodeWrite(s7Job, da, sa), PpiFrame.EncodeConfirm(da, sa)];

    /// <summary>
    /// 判断对端首帧是否需要走「确认」阶段。PPI 标准从站先回 <c>E5</c>（需确认）；
    /// 个别配置 / 一阶段从站直接回数据帧（<c>68 …</c>），此时不需要确认，直接用。
    /// </summary>
    public static bool NeedsConfirm(ReadOnlySpan<byte> fromStation)
    {
        if (fromStation.IsEmpty) return true;
        return fromStation[0] != PpiConstants.Sd; // 68 开头 = 一阶段数据帧，免确认
    }
}
