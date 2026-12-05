namespace Snet.Model;

/// <summary>
/// Snet 的 SN 生成约定：32 位大写十六进制（Guid "N" 格式）。
/// SN 会被写进配置/线格式并做字符串比较，统一大写可避免大小写不同的重复键。
/// </summary>
public static class GuidExtensions
{
    public static string ToUpperNString(this Guid guid) => guid.ToString("N").ToUpperInvariant();
}