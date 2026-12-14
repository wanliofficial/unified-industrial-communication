using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>1E 结束码分类结果。<see cref="Ok"/> 为真时 <see cref="Kind"/> 无意义。</summary>
public readonly record struct Mc1eEndResult(bool Ok, ErrorKind Kind, string Description);

/// <summary>
/// 1E 的结束码是 **1 字节**，且手册第 18 章不列码表——它只说「参考所用模块的手册」
/// （p.395）。所以这里的表**故意很小**：只收手册正文明确写出含义的两种情形。
///
/// <list type="bullet">
/// <item><c>00H</c> 正常；</item>
/// <item><c>5BH</c> + 异常码：手册 p.395 的例子是异常码 <c>10H</c> = PC 号错误，
/// 按配置错（<see cref="ErrorKind.Address"/>）处理，现场能直接去改 <c>pcNo</c>；</item>
/// <item>其余一律 <see cref="ErrorKind.Protocol"/>，**原始码保留**（两位十六进制）。</item>
/// </list>
///
/// 为什么不把 3E 的 <c>0xC050</c> 系列搬过来：那是 3E 的码空间，1E 的 <c>10H</c>
/// 与 <c>0x0010</c> 不是同一个东西，混表会让「设备拒绝」被解释成另一种故障。
/// </summary>
public static class Mc1eEndCode
{
    public static Mc1eEndResult Classify(byte code, byte? abnormal = null)
    {
        if (code == Mc1eConstants.EndCodeNormal)
            return new Mc1eEndResult(true, ErrorKind.Internal, "end code 0x00 (normal)");

        if (code == Mc1eConstants.EndCodeAbnormal && abnormal == Mc1eConstants.AbnormalPcNumber)
            return new Mc1eEndResult(false, ErrorKind.Address,
                "end code 0x5B, abnormal code 0x10 (PC number error)");

        var detail = abnormal is null
            ? "see the Ethernet module manual"
            : $"abnormal code 0x{abnormal:X2}, see the Ethernet module manual";

        var text = abnormal is null
            ? $"end code 0x{code:X2} ({detail})"
            : $"end code 0x{code:X2}, {detail}";

        return new Mc1eEndResult(false, ErrorKind.Protocol, text);
    }

    /// <summary>非零结束码直接变成对应分类的异常；读路径用它逐窗失败。</summary>
    public static void ThrowIfFailed(byte code, byte? abnormal, string op, string protocol)
    {
        var result = Classify(code, abnormal);
        if (result.Ok) return;

        throw new DriverException(result.Kind, protocol, op, result.Description);
    }
}
