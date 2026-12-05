using System.Text;
using Snet.Model.@enum;

namespace Snet.Core;

/// <summary>
/// 编码解析助手。
///
/// .NET Core 默认只带 Unicode/UTF 系列编码，GB2312(936)/GBK 等代码页需要显式注册
/// <see cref="CodePagesEncodingProvider"/> 才能 <see cref="Encoding.GetEncoding(int)"/>。
/// 工业现场大量设备用 GB2312，故 DaqAbstract 静态构造时统一注册一次；
/// 注册动作幂等，重复调用无副作用。
/// </summary>
public static class EncodingHelper
{
    private static readonly object _lock = new();
    private static bool _registered;

    public static void Register()
    {
        if (_registered) return;
        lock (_lock)
        {
            if (_registered) return;
            Encoding.RegisterProvider(CodePagesEncodingProvider.Instance);
            _registered = true;
        }
    }

    /// <summary>
    /// 把 Snet 的编码枚举（数值即代码页）落成 .NET Encoding。
    /// ANSI(0) 用系统默认；其余直接按代码页取，须先 <see cref="Register"/>。
    /// </summary>
    public static Encoding GetEncoding(EncodingType type)
        => type == EncodingType.ANSI ? Encoding.Default : Encoding.GetEncoding((int)type);
}