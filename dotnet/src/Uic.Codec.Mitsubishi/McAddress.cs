namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 一个软元件的寻址属性：名字、字节代码、是位设备还是字设备。
///
/// 位/字的区别决定走位子命令还是字子命令：位设备（M/X/Y/B…）一次一个 bit，
/// 回包按 2 bit/字节打包；字设备（D/W/ZR…）一次一个或多个 16 位字。
/// 表本身在 <see cref="McProfiles"/> 里按厂商分开；这里只保留设备描述与三菱
/// 默认表的兼容入口，既有调用点（codec 与 ASCII 用例）不需要跟着改。
///
/// <see cref="Code"/> 是 <c>ushort</c> 而不是 <c>byte</c>：3E 的软元件码是 1 字节，
/// 1E 的软元件码是**2 字节 ASCII**（<c>D</c> = <c>4420H</c>，线上 <c>20 44</c>）。
/// 3E 组帧处显式窄化并拒绝 <c>&gt; 0xFF</c> 的码，避免把 1E 的表误接进 3E 帧。
/// </summary>
public readonly record struct McDeviceInfo(string Name, ushort Code, bool IsBit)
{
    public override string ToString() => $"{Name}=0x{Code:X4}";
}

/// <summary>
/// 三菱 Q/L 默认软元件表的兼容入口。真正的表在 <see cref="McProfiles.Melsec"/>；
/// 新代码应按 profile 解析（基恩士/松下的名字与三菱不同）。
/// </summary>
public static class McAddress
{
    /// <summary>三菱默认表支持的软元件名（诊断与错误信息用），按名字排序。</summary>
    public static IReadOnlyList<string> SupportedDeviceNames => McProfiles.Melsec.SupportedDeviceNames;

    /// <summary>按三菱默认表解析软元件名（大小写不敏感）。未知名返回 false。</summary>
    public static bool TryResolve(string? area, out McDeviceInfo device)
        => McProfiles.Melsec.TryResolve(area, out device);
}
