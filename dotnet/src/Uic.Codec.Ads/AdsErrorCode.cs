using Uic.Driver;

namespace Uic.Codec.Ads;

/// <summary>
/// ADS 返回码到驱动错误分类的集中映射（Result 与 AMS ErrorCode 共用）。
///
/// 只把「连不上目标」与「协议/数据问题」分开：端口未开、路由未配、设备状态非法
/// 属于连接类（可重连/换目标），索引组/偏移/长度/符号类属于协议类（配置错）。
/// 0x711 在线变更需重建句柄，单独可识别。原始码由 <see cref="Describe"/> 带进消息，
/// 日志和抓包能对回同一份手册。
/// </summary>
public static class AdsErrorCode
{
    /// <summary>符号版本失效（在线变更）；驱动据此重建句柄。</summary>
    public const uint SymbolVersionInvalid = 0x711;

    public static ErrorKind KindOf(uint code) => code switch
    {
        0x0 => ErrorKind.Protocol, // 成功不应走到映射；保守回 Protocol
        0x6 or 0x7 or 0x712 => ErrorKind.Connection,
        _ => ErrorKind.Protocol,
    };

    /// <summary>是否为「符号版本失效」，需要释放旧句柄并重新按名字取句柄。</summary>
    public static bool IsSymbolVersionInvalid(uint code) => code == SymbolVersionInvalid;

    public static string Describe(uint code) => code switch
    {
        0x0 => "ADS result 0x0: success",
        0x6 => "ADS error 0x6: target port not found",
        0x7 => "ADS error 0x7: target machine/route not found",
        0x700 => "ADS error 0x700: general device error",
        0x701 => "ADS error 0x701: service is not supported by the server",
        0x702 => "ADS error 0x702: invalid index group",
        0x703 => "ADS error 0x703: invalid index offset",
        0x704 => "ADS error 0x704: invalid access",
        0x705 => "ADS error 0x705: invalid size",
        0x710 => "ADS error 0x710: symbol not found",
        0x711 => "ADS error 0x711: symbol version invalid (rebuild the handle)",
        0x712 => "ADS error 0x712: device is in an invalid state",
        _ => $"ADS error 0x{code:X}",
    };

    /// <summary>把非 0 返回码翻成驱动异常；连接类用可重试工厂，其余用普通构造。</summary>
    public static DriverException ExceptionFor(uint code, string op)
        => KindOf(code) == ErrorKind.Connection
            ? DriverException.Connection("ads", op, Describe(code))
            : new DriverException(KindOf(code), "ads", op, Describe(code));
}