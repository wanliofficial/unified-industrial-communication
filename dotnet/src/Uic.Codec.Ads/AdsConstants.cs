namespace Uic.Codec.Ads;

/// <summary>
/// ADS/AMS 的固定字段与容量上限。
///
/// 这里只放「协议本身规定」的数：命令字、StateFlags、索引组、报文长度与默认端口。
/// 符号名寻址语义集中放在 <see cref="AdsSymbolAddress"/>，错误码语义集中放在
/// <see cref="AdsErrorCode"/>，避免「常量类一半是协议、一半是业务映射」的双重事实来源。
/// </summary>
public static class AdsConstants
{
    /// <summary>AMS CommandId：Read Device Info。</summary>
    public const ushort CmdReadDeviceInfo = 0x0001;

    /// <summary>AMS CommandId：Read。</summary>
    public const ushort CmdRead = 0x0002;

    /// <summary>AMS CommandId：Write。</summary>
    public const ushort CmdWrite = 0x0003;

    /// <summary>AMS CommandId：Read State。</summary>
    public const ushort CmdReadState = 0x0004;

    /// <summary>AMS CommandId：Write Control（本期不使用，仅登记以免误用）。</summary>
    public const ushort CmdWriteControl = 0x0005;

    /// <summary>AMS CommandId：Add Device Notification（订阅，本期不支持）。</summary>
    public const ushort CmdAddNotification = 0x0006;

    /// <summary>AMS CommandId：Del Device Notification（订阅，本期不支持）。</summary>
    public const ushort CmdDelNotification = 0x0007;

    /// <summary>AMS CommandId：Device Notification（订阅，本期不使用）。</summary>
    public const ushort CmdDeviceNotification = 0x0008;

    /// <summary>AMS CommandId：Read Write。</summary>
    public const ushort CmdReadWrite = 0x0009;

    /// <summary>StateFlags 请求位：ADS command。</summary>
    public const ushort StateFlagsRequest = 0x0004;

    /// <summary>StateFlags 响应位：ADS command + response bit。</summary>
    public const ushort StateFlagsResponse = 0x0005;

    /// <summary>StateFlags 的 response bit（bit0）。</summary>
    public const ushort ResponseBit = 0x0001;

    /// <summary>索引组：GET_SYMHANDLE_BYNAME（写符号名，读 4B 句柄）。</summary>
    public const uint IdxGroupGetSymHandleByName = 0xF003;

    /// <summary>索引组：READ/WRITE_SYMVAL_BYHANDLE（IndexOffset = 句柄）。</summary>
    public const uint IdxGroupReadWirSymValByHandle = 0xF005;

    /// <summary>索引组：RELEASE_SYMHANDLE（写 4B 句柄）。</summary>
    public const uint IdxGroupReleaseSymHandle = 0xF006;

    /// <summary>索引组：SYM_INFO_BY_NAME_EX（符号元信息，浏览用，本期占位）。</summary>
    public const uint IdxGroupSymInfoByNameEx = 0xF009;

    /// <summary>AMS 头固定长度。</summary>
    public const int AmsHeaderLength = 32;

    /// <summary>AMS/TCP 外层头长度：reserved(2) + length(4)。</summary>
    public const int AmsTcpHeaderLength = 6;

    /// <summary>AMS/TCP 默认端口。</summary>
    public const int DefaultPort = 48898;

    /// <summary>AMS 多字节字段长度（单个字段，如 Port/CommandId/DataLength/InvokeId）。</summary>
    public const int AmsFieldLength = 2;

    /// <summary>单个 Read 的 Length 上限；超大数组按元素边界分片循环读。</summary>
    public const int MaxReadBytes = 65535;

    /// <summary>InvokeId 起始值；从 1 起，避免 0 与「未初始化」混淆。</summary>
    public const uint InvokeIdStart = 1;
}
