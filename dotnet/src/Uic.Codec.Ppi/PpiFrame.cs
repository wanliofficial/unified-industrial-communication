using Uic.Driver;

namespace Uic.Codec.Ppi;

/// <summary>链路层解析产物。</summary>
public enum PpiFrameKind
{
    /// <summary>完整数据帧（<c>68 … 16</span>），带外层 FC 与剥出的内层 S7 作业。</summary>
    Data,

    /// <summary>主站确认短帧（<c>10 DA SA 5C FCS 16</c>）。</summary>
    Confirm,

    /// <summary>从站应答单字节（<c>E5</c> 或 <c>F9</c>）。</summary>
    Ack,
}

/// <summary>一次解析产物。只有 <see cref="PpiFrameKind.Data"/> 带内层 S7 作业。</summary>
public readonly record struct PpiFrameResult(
    PpiFrameKind Kind, byte Fc, byte Da, byte Sa, byte[] S7Job, string? Error = null)
{
    public static PpiFrameResult Fail(string message) => new(PpiFrameKind.Data, 0, 0, 0, Array.Empty<byte>(), message);
}

/// <summary>
/// PPI 链路帧的装配 / 拆解。
///
/// 只负责把一段 S7 作业包进 <c>68 LE LER 68 DA SA FC [s7job] FCS 16</c>（读/写），
/// 以及从字节流里认出数据帧 / 确认短帧 / <c>E5</c>/<c>F9</c> 单字节应答。
/// 内层 S7 作业的组装与拆解复用 <c>Uic.Codec.S7</c>（<see cref="S7Frame"/> /
/// <see cref="S7Read"/> / <see cref="S7Write"/>），这里不重造轮子。
///
/// FCS 口径见 <see cref="PpiFcs"/>：累加和 mod 256，覆盖 DA 到末数据字节。
/// </summary>
public static class PpiFrame
{
    /// <summary>把一段 S7 作业封成读帧（FC=0x6C）。</summary>
    public static byte[] EncodeRead(ReadOnlySpan<byte> s7Job, byte da = PpiConstants.DefaultStation, byte sa = PpiConstants.DefaultMaster)
        => Encode(s7Job, PpiConstants.FcRead, da, sa);

    /// <summary>把一段 S7 作业封成写帧（FC=0x7C）。</summary>
    public static byte[] EncodeWrite(ReadOnlySpan<byte> s7Job, byte da = PpiConstants.DefaultStation, byte sa = PpiConstants.DefaultMaster)
        => Encode(s7Job, PpiConstants.FcWrite, da, sa);

    /// <summary>
    /// 通用装配：<c>68 LE LER 68 DA SA FC [s7job] FCS 16</c>。
    /// LE = LER = DA..末数据字节数（= 1 + 1 + 1 + s7Job.Length = 整帧长 − 6）。
    /// </summary>
    public static byte[] Encode(ReadOnlySpan<byte> s7Job, byte fc, byte da = PpiConstants.DefaultStation, byte sa = PpiConstants.DefaultMaster)
    {
        // FCS 覆盖 DA SA FC + s7Job（DA 到末数据字节）。
        var covered = 3 + s7Job.Length;
        var frame = new byte[6 + covered]; // SD LE LER SD(4) + covered(DA..末数据字节) + FCS ED(2)
        frame[0] = PpiConstants.Sd;
        frame[1] = (byte)covered;              // LE
        frame[2] = (byte)covered;              // LER
        frame[3] = PpiConstants.Sd;
        frame[4] = da;
        frame[5] = sa;
        frame[6] = fc;
        s7Job.CopyTo(frame.AsSpan(7));

        frame[^2] = PpiFcs.SumCheck(frame.AsSpan(4, covered)); // FCS over DA..末数据字节
        frame[^1] = PpiConstants.Ed;
        return frame;
    }

    /// <summary>主站确认短帧 <c>10 DA SA 5C FCS 16</c>（FCS = DA+SA+5C mod 256）。</summary>
    public static byte[] EncodeConfirm(byte da = PpiConstants.DefaultStation, byte sa = PpiConstants.DefaultMaster)
    {
        // FCS = DA + SA + FC(5C) mod 256。
        var fcs = (byte)((da + sa + PpiConstants.FcConfirm) & 0xFF);
        return [PpiConstants.Sd1, da, sa, PpiConstants.FcConfirm, fcs, PpiConstants.Ed];
    }

    /// <summary>
    /// 从一段字节里解出一帧。识别数据帧（剥出内层 S7 作业）、确认短帧、<c>E5</c>/<c>F9</c>。
    /// 坏帧（LE 自洽 / FCS / ED）抛 <see cref="DriverException.ProtocolError"/>，不静默返回空。
    /// 调用方按字节流边界喂入（先凑齐整帧再调用），本方法不做半截状态机——帧边界的知识
    /// 在驱动 / 从站各自管理，codec 只做「这一整帧对不对、里面是什么」。
    /// </summary>
    public static PpiFrameResult Decode(ReadOnlySpan<byte> frame)
    {
        if (frame.Length == 0)
            return PpiFrameResult.Fail("empty frame");

        // 从站应答单字节：E5 / F9（无 ED）。
        if (frame.Length == 1 && (frame[0] == PpiConstants.Ack || frame[0] == PpiConstants.AckAlt))
            return new PpiFrameResult(PpiFrameKind.Ack, frame[0], 0, 0, Array.Empty<byte>());

        if (frame[0] == PpiConstants.Sd1)
        {
            // 短帧：10 DA SA FC FCS ED（6 字节）。
            if (frame.Length != 6)
                return PpiFrameResult.Fail($"short frame must be 6 bytes, got {frame.Length}");
            if (frame[5] != PpiConstants.Ed)
                return PpiFrameResult.Fail($"short frame ED 0x{frame[5]:x2} != 0x16");
            if (PpiFcs.SumCheck(frame.Slice(1, 3)) != frame[4])
                return PpiFrameResult.Fail("short frame FCS mismatch");
            return new PpiFrameResult(PpiFrameKind.Confirm, frame[3], frame[1], frame[2], Array.Empty<byte>());
        }

        if (frame[0] != PpiConstants.Sd)
            return PpiFrameResult.Fail($"unexpected start delimiter 0x{frame[0]:x2} (expected 0x68)");

        // 数据帧：68 LE LER 68 DA SA FC [s7job] FCS 16
        if (frame.Length < 8)
            return PpiFrameResult.Fail($"data frame too short ({frame.Length})");
        if (frame[3] != PpiConstants.Sd)
            return PpiFrameResult.Fail($"second SD 0x{frame[3]:x2} != 0x68");

        var le = frame[1];
        var ler = frame[2];
        if (le != ler)
            return PpiFrameResult.Fail($"LE 0x{le:x2} != LER 0x{ler:x2}");

        // LE = DA..末数据字节数。整帧 = 6(SD LE LER SD 后的 DA SA FC 已在 covered) + 2(FCS ED)。
        // covered = LE，总长 = 4(SD LE LER SD) + LE + 2(FCS ED)。
        var expected = 4 + le + 2;
        if (frame.Length != expected)
            return PpiFrameResult.Fail($"frame length {frame.Length} != LE-implied {expected}");

        if (frame[^1] != PpiConstants.Ed)
            return PpiFrameResult.Fail($"ED 0x{frame[^1]:x2} != 0x16");

        // FCS 覆盖 DA..末数据字节 = frame[4 .. ^2]，长度 = LE − 1（DA SA FC 3 字节 + s7job）。
        var coveredLen = le - 3;
        if (PpiFcs.SumCheck(frame.Slice(4, 3 + coveredLen)) != frame[^2])
            return PpiFrameResult.Fail("data frame FCS mismatch");

        var da2 = frame[4];
        var sa2 = frame[5];
        var fc = frame[6];
        var s7Job = frame.Slice(7, coveredLen).ToArray();
        return new PpiFrameResult(PpiFrameKind.Data, fc, da2, sa2, s7Job);
    }
}
