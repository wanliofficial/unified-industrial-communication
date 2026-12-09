using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>
/// CIP general status → (是否成功, 错误分类, 是否临时, 可读描述)（§2.5）。
///
/// 分类只决定质量码；**原始 status 十六进制始终进 Description**，现场据此查手册补表。
/// 未知非零码保守归 Protocol——宁可让链路按故障处理，也不把「设备拒绝」伪装成「点表写错」。
/// </summary>
public readonly record struct CipStatusResult(bool Ok, ErrorKind Kind, bool Temporary, string Description);

public static class CipStatus
{
    public static CipStatusResult Classify(ushort status)
    {
        var result = status switch
        {
            0x00 => new CipStatusResult(true, ErrorKind.Protocol, false, "success"),
            0x01 => new CipStatusResult(false, ErrorKind.Protocol, false, "connection failure / session not found"),
            0x02 => new CipStatusResult(false, ErrorKind.Protocol, true, "resource insufficient / buffer too small"),
            0x03 => new CipStatusResult(false, ErrorKind.Address, false, "parameter error (bad tag or path)"),
            0x04 => new CipStatusResult(false, ErrorKind.Address, false, "path segment error"),
            0x05 => new CipStatusResult(false, ErrorKind.Address, false, "path destination unknown"),
            0x06 => new CipStatusResult(false, ErrorKind.Protocol, false, "partial transfer"),
            0x07 => new CipStatusResult(false, ErrorKind.Protocol, false, "connection lost"),
            0x08 => new CipStatusResult(false, ErrorKind.Unsupported, false, "service not supported"),
            0x09 => new CipStatusResult(false, ErrorKind.Address, false, "invalid attribute value"),
            0x0A => new CipStatusResult(false, ErrorKind.Address, false, "attribute not settable by this service"),
            0x0C => new CipStatusResult(false, ErrorKind.Protocol, false, "object state conflict"),
            0x1F => new CipStatusResult(false, ErrorKind.Unsupported, false, "permission denied"),
            _ => new CipStatusResult(false, ErrorKind.Protocol, false, "device-side error"),
        };

        return result with { Description = $"{result.Description} (status 0x{status:X2})" };
    }

    /// <summary>把一个非零 status 直接转成可抛出的 <see cref="DriverException"/>。</summary>
    public static DriverException ToException(ushort status, string op)
    {
        var c = Classify(status);
        return new DriverException(c.Kind, EipConstants.ProtocolName, op, c.Description, temporary: c.Temporary);
    }
}