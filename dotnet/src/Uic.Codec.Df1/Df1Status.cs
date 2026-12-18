using Uic.Driver;

namespace Uic.Codec.Df1;

/// <summary>
/// <c>STS</c> / <c>EXT STS</c> → 错误分类（p.8-2..8-4）。
///
/// 分类只决定质量码与上层重试口径；**原始码始终进消息**，现场据此对表。
/// 未知码保守归 <see cref="ErrorKind.Protocol"/>：把「设备拒绝」误判成「点表写错」
/// 会让运维去改一份本来就对的点表。
/// </summary>
public static class Df1Status
{
    /// <summary><c>STS=0</c> 正常；其余按半字节分类。</summary>
    public static bool IsOk(Df1Packet packet) => packet.Status == Df1Constants.StatusOk;

    /// <summary>把非零状态码变成对应分类的异常。成功时什么都不做。</summary>
    public static void ThrowIfFailed(Df1Packet packet, string protocol, string op)
    {
        if (IsOk(packet)) return;

        var (kind, meaning) = Classify(packet.Status, packet.ExtendedStatus);

        throw new DriverException(kind, protocol, op,
            packet.ExtendedStatus is { } ext
                ? $"STS 0x{packet.Status:X2} EXT STS 0x{ext:X2} ({meaning})"
                : $"STS 0x{packet.Status:X2} ({meaning})");
    }

    /// <summary>
    /// 分类。高半字节是远端错、低半字节是本地错（p.8-2/8-3）；两者同时出现时
    /// **远端错优先**——本地半字节这时通常只是「转发了远端错误」。
    /// <c>STS = F0</c> 时看 <paramref name="extended"/>。
    /// </summary>
    public static (ErrorKind Kind, string Meaning) Classify(byte status, byte? extended)
    {
        var remote = status & 0xF0;
        var local = status & 0x0F;

        if (status == Df1Constants.StatusExtended)
            return (RemoteExtended(extended), $"remote error, EXT STS 0x{extended ?? 0:X2}");

        if (remote != 0)
        {
            return remote switch
            {
                0x10 => (ErrorKind.Protocol, "illegal command or format"),
                0x20 => (ErrorKind.Protocol, "host has a problem and will not communicate"),
                0x30 => (ErrorKind.Connection, "remote node host is missing, disconnected, or shut down"),
                0x40 => (ErrorKind.Protocol, "host could not complete function due to hardware fault"),
                0x50 => (ErrorKind.Address, "addressing problem or memory protect rungs"),
                0x60 => (ErrorKind.Permission, "function not allowed due to command protection selection"),
                0x70 => (ErrorKind.Protocol, "processor is in Program mode"),
                0x80 => (ErrorKind.Protocol, "compatibility mode file missing or communication zone problem"),
                0x90 => (ErrorKind.Protocol, "remote node cannot buffer command"),
                0xA0 or 0xC0 => (ErrorKind.Protocol, "wait ACK (1775-KA buffer full)"),
                0xB0 => (ErrorKind.Permission, "remote node problem due to download"),
                // D0/E0 手册标 Not used；F0 已在上面单独处理。
                _ => (ErrorKind.Protocol, "unrecognized remote status"),
            };
        }

        if (local != 0)
        {
            return local switch
            {
                0x01 => (ErrorKind.Protocol, "DST node is out of buffer space"),
                0x02 => (ErrorKind.Timeout, "cannot guarantee delivery: the remote node did not ACK"),
                0x03 => (ErrorKind.Protocol, "duplicate token holder detected"),
                0x04 => (ErrorKind.Connection, "local port is disconnected"),
                0x05 => (ErrorKind.Timeout, "application layer timed out waiting for a response"),
                0x06 => (ErrorKind.Protocol, "duplicate node detected"),
                0x07 => (ErrorKind.Connection, "station is offline"),
                0x08 => (ErrorKind.Protocol, "hardware fault"),
                // 09..0F 手册标 Not used，落到下面的兜底。
                _ => (ErrorKind.Protocol, "unrecognized local status"),
            };
        }

        return (ErrorKind.Protocol, "unrecognized status");
    }

    /// <summary>
    /// <c>CMD 0F</c> 的 <c>EXT STS</c> 表（p.8-4）。只区分「点表/地址问题」「权限」
    /// 「链路」「临时故障」四类；其余按协议错——手册把很多码标成「情况已变」「未知原因」，
    /// 那些不是点表能修的。
    /// </summary>
    private static ErrorKind RemoteExtended(byte? extended) => extended switch
    {
        0x01 or 0x02 or 0x03 => ErrorKind.Address,   // 字段值非法 / 地址层级过少 / 过多
        0x04 or 0x05 => ErrorKind.Address,           // 符号不存在 / 符号格式错
        0x06 or 0x07 => ErrorKind.Address,           // 地址不可用 / 文件大小错
        0x09 or 0x0A => ErrorKind.Address,           // 数据过大 / 事务大小 + 字地址过大
        0x0B or 0x10 => ErrorKind.Permission,        // 特权不足 / 无访问
        0x11 or 0x12 or 0x13 => ErrorKind.Address,   // 数据类型非法 / 参数非法 / 引用已删除区域
        0x17 or 0x19 => ErrorKind.Address,           // 类型不匹配 / 标签重复
        0x1A or 0x1B => ErrorKind.Permission,        // 文件被别的节点占用 / 别的节点是程序所有者
        0x1E => ErrorKind.Permission,                // 数据表元素保护
        0x16 or 0x22 => ErrorKind.Connection,        // 到 1771 机架适配器不通 / 远程机架故障
        0x23 => ErrorKind.Timeout,                   // 超时
        _ => ErrorKind.Protocol,
    };
}
