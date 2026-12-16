using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 组帧前的公共校验与地址编码。读写都要用，放在一处避免「读拦了、写忘了」。
///
/// 这里拦的是**点位配置错**（软元件名、偏移、点数、位/字错配），统一报
/// <see cref="ErrorKind.Address"/>：上层据此落 <c>address_error</c>，与链路故障分开。
/// </summary>
internal static class McGuards
{
    /// <summary>
    /// 校验一窗的取值范围。<paramref name="protocol"/> 让二进制与 ASCII 的错误消息
    /// 各自点名言中的编码——现场同时配两条通道时，这条信息决定了该去查哪条。
    /// </summary>
    public static void GuardRange(
        McDeviceInfo device, int offset, int count, bool bits, int maxUnits,
        string? protocol = null, int maxOffset = 0xFFFFFF)
    {
        protocol ??= McFrame.Protocol;

        if (bits != device.IsBit)
            throw DriverException.Address(protocol, "encode",
                $"{device.Name} is a {(device.IsBit ? "bit" : "word")} device; " +
                $"{(bits ? "bit" : "word")}-unit access was requested");

        if (offset < 0 || offset > maxOffset)
            throw DriverException.Address(protocol, "encode",
                $"{device.Name}: offset {offset} is outside 0..0x{maxOffset:X}");

        if (count < 1 || count > 0xFFFF)
            throw DriverException.Address(protocol, "encode",
                $"{device.Name}: point count {count} is outside 1..65535");

        if (count > maxUnits)
            throw DriverException.Address(protocol, "encode",
                $"{device.Name}: {count} point(s) exceed the {maxUnits}-unit request limit; " +
                "shorten the point length or split the array");
    }

    /// <summary>
    /// 3E 帧的软元件代码只有 1 字节；1E 的码是 2 字节 ASCII（<c>D</c> = <c>4420H</c>）。
    /// 走到 3E 组帧说明调用方把 1E 的表接错了帧代际——静默窄化会把 <c>D</c> 写成 <c>0x20</c>，
    /// 设备端只报「软元件代码错误」，现场根本查不到是配置层配错了帧。
    /// </summary>
    public static void Guard3eDevice(McDeviceInfo device, string? protocol = null)
    {
        if (device.Code <= 0xFF) return;

        throw DriverException.Address(protocol ?? McFrame.Protocol, "encode",
            $"{device.Name}: 2-byte device code 0x{device.Code:X4} cannot be used in a 3E frame " +
            "(it belongs to the A-compatible 1E frame)");
    }

    public static void WriteDevice(Span<byte> three, int offset)
    {
        three[0] = (byte)(offset & 0xFF);
        three[1] = (byte)((offset >> 8) & 0xFF);
        three[2] = (byte)((offset >> 16) & 0xFF);
    }

    /// <summary>4E 帧的设备号是 4 字节小端（iQ-R 方言，手册 p.66）。</summary>
    public static void WriteDevice4(Span<byte> four, int offset)
    {
        four[0] = (byte)(offset & 0xFF);
        four[1] = (byte)((offset >> 8) & 0xFF);
        four[2] = (byte)((offset >> 16) & 0xFF);
        four[3] = (byte)((offset >> 24) & 0xFF);
    }

    /// <summary>响应数据长度与请求点数不符：这是协议层错误，不是点表问题。</summary>
    public static void GuardLength(string op, int actual, int expected, string? protocol = null)
    {
        if (actual == expected) return;

        throw DriverException.ProtocolError(protocol ?? McFrame.Protocol, op,
            $"response carries {actual} data byte(s), the request promised {expected}");
    }
}