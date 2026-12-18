namespace Uic.Codec.EipCip;

/// <summary>
/// 欧姆龙 NJ/NX CIP 的固定量。帧层（封装 / 会话 / 报文 / 路径 / 类型）与
/// <c>ethernet-ip-cip</c> 完全共用，这里只放欧姆龙差异：协议名与单标签字节上限。
///
/// 上限是项目缺口评估的保守口径（读 1000B / 写 1444B），可由设备标签
/// <c>maxReadBytes</c>/<c>maxWriteBytes</c> 覆盖；驱动按元素类型把它们换算成元素上限。
/// </summary>
public static class OmronCipConstants
{
    /// <summary>协议名，用于 <see cref="Uic.Driver.DriverException"/> 的 Protocol 字段与工厂注册。</summary>
    public const string ProtocolName = "omron-cip";

    /// <summary>单标签单次读上限（字节）。超出在组帧前拒绝，避免设备侧 0x03/0x06。</summary>
    public const int MaxReadBytes = 1000;

    /// <summary>单标签单次写上上限（字节）。</summary>
    public const int MaxWriteBytes = 1444;
}
