using Uic.Driver;

namespace Uic.Codec.Fins;

/// <summary>
/// W342 MRES/SRES 结束码到驱动错误分类的集中映射。
///
/// 只把「地址/范围错了」和「数据被保护」单独分类，其余一律 <see cref="ErrorKind.Protocol"/>：
/// 结束码表很长，逐条编造语义会把「PLC 说命令不支持」伪装成地址错误。
/// 原始码由 <see cref="Describe"/> 带进错误消息，日志和抓包能对回同一份手册。
/// </summary>
public static class FinsEndCode
{
    public static ErrorKind Classify(ushort endCode) => endCode switch
    {
        0x1101 or 0x1102 or 0x1103 or 0x1104 => ErrorKind.Address,
        0x2002 => ErrorKind.Permission,
        _ => ErrorKind.Protocol,
    };

    public static string Describe(ushort endCode) => endCode switch
    {
        0x0000 => "FINS end code 0x0000: normal completion",
        0x0401 => "FINS end code 0x0401: undefined command",
        0x0402 => "FINS end code 0x0402: wrong unit model or version",
        0x1001 => "FINS end code 0x1001: command is longer than the maximum length",
        0x1002 => "FINS end code 0x1002: command is shorter than the minimum length",
        0x1003 => "FINS end code 0x1003: item count differs from the actual data",
        0x1004 => "FINS end code 0x1004: incorrect command format",
        0x1005 => "FINS end code 0x1005: incorrect header",
        0x1101 => "FINS end code 0x1101: memory area code invalid or unavailable",
        0x1102 => "FINS end code 0x1102: access size is wrong",
        0x1103 => "FINS end code 0x1103: first address is outside the area",
        0x1104 => "FINS end code 0x1104: word/bit range exceeds the area",
        0x2002 => "FINS end code 0x2002: data is protected",
        _ => $"FINS end code 0x{endCode:X4}",
    };
}
