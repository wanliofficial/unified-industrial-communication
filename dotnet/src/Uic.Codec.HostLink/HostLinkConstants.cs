namespace Uic.Codec.HostLink;

/// <summary>
/// OMRON Host Link 的固定字段与容量上限（依据 W342-E1-14 §2-2、§3-5、§4-3）。
///
/// 这里只放「协议本身规定」的数。内存区与 C-mode 命令的映射属于寻址语义，
/// 放在 <see cref="HostLinkCMode"/> 里，避免常量类变成第二个事实来源。
/// </summary>
public static class HostLinkConstants
{
    /// <summary>驱动协议名。与 <c>fins</c>（FINS/TCP、FINS/UDP）是两条独立链路。</summary>
    public const string ProtocolName = "omron-hostlink";

    /// <summary>命令与响应的起始符（W342 §2-2：<c>@</c>，ASCII 0x40）。</summary>
    public const char StartCode = '@';

    /// <summary>终止符的固定部分（W342 §2-2：<c>*CR</c>）。</summary>
    public const char Terminator = '*';

    /// <summary>终止符的回车（ASCII 0x0D）。</summary>
    public const byte CarriageReturn = 0x0D;

    /// <summary>FA 头代码：其后紧跟 FINS 帧（W342 §3-5-3）。</summary>
    public const string HeaderCodeFins = "FA";

    /// <summary>一条命令最多 1,114 个字符（W342 §3-5-3 的 Note）。</summary>
    public const int MaxCommandChars = 1114;

    /// <summary>一条响应最多 1,115 个字符（W342 §3-5-3 的 Note）。</summary>
    public const int MaxResponseChars = 1115;

    /// <summary>
    /// Host Link 单元号 0..31（W342 §2-2：BCD 两位）。
    /// 32..99 不是合法单元号，配错会让 PLC 直接不回帧。
    /// </summary>
    public const int MaxUnit = 31;

    /// <summary>FA 帧的响应等待时间 0..F（W342 §3-5-3：单位 10 ms，十六进制一位）。</summary>
    public const int MaxWait = 15;

    /// <summary>
    /// C-mode 单帧读的字数上限：W342 §4-3-2 明写「首帧正文最多 30 字」，
    /// 超过 30 字 PLC 会用多帧响应。本驱动一次只收一帧，所以把请求卡在 30 字以内，
    /// 把「多帧拼接」这个复杂度挡在协议边界之外。
    /// </summary>
    public const int MaxCModeWords = 30;

    /// <summary>
    /// FA 单帧读的字数上限。
    ///
    /// 不是 FINS 的 499：Host Link 一条响应最多 1115 字符，而一个字占 4 个 hex 字符。
    /// 扣掉外壳（<c>@</c> + 单元号 + <c>FA</c> + 等待回显）、FINS 头与结束码（约 18 字符）后，
    /// 数据最多约 272 字。这里取 250 留出余量，宁可多切一窗，也不要让一条合法响应
    /// 因为超长被自己拒掉。
    /// </summary>
    public const int MaxFinsWords = 250;
}
