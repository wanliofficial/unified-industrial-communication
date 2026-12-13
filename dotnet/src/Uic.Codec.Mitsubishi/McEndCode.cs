using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>端码分类结果。<see cref="Ok"/> 为真时 <see cref="Kind"/> 无意义。</summary>
public readonly record struct McEndResult(bool Ok, ErrorKind Kind, string Description);

/// <summary>
/// 端码 → 错误分类。分类只决定质量码与上层的重试/熔断口径；**原始端码始终进
/// 消息**，现场可据此向设备手册补表。
///
/// 未知码保守归 <see cref="ErrorKind.Protocol"/>：宁可把「设备拒绝」当链路故障，
/// 也不把它伪装成「点表写错」——后者会让运维去改一份本来就对的点表。
/// </summary>
public static class McEndCode
{
    public static McEndResult Classify(ushort code)
    {
        if (code == 0x0000)
            return new McEndResult(true, ErrorKind.Internal, "end code 0x0000 (normal)");

        var (kind, meaning) = code switch
        {
            0xC050 or 0xC051 or 0xC052 => (ErrorKind.Address, "number of points is out of range"),
            0xC056 => (ErrorKind.Address, "starting device number is out of range"),
            0xC05B or 0xC05C => (ErrorKind.Address, "device code is incorrect"),
            0xC059 => (ErrorKind.Unsupported, "command/subcommand is not supported"),
            0xC05F or 0xC060 or 0xC061 => (ErrorKind.Protocol, "request data length or content is incorrect"),
            _ => (ErrorKind.Protocol, "unrecognized end code"),
        };

        return new McEndResult(false, kind, $"end code 0x{code:X4} ({meaning})");
    }

    /// <summary>非零端码直接变成对应分类的异常；读路径用它逐窗失败。</summary>
    public static void ThrowIfFailed(ushort code, string op, string protocol = McFrame.Protocol)
    {
        var result = Classify(code);
        if (result.Ok) return;

        throw new DriverException(result.Kind, protocol, op, result.Description);
    }
}