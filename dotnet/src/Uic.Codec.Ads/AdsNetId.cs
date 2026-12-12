using Uic.Driver;

namespace Uic.Codec.Ads;

/// <summary>
/// AMS NetId：6 字节，形如 <c>172.16.17.10.1.1</c>。
///
/// ADS 的 NetId 前 4 字节通常就是目标 IP，后 2 字节标识 AMS 端口路径；文本与字节
/// 之间必须能无损互转——请求/响应的 Target/Source NetId 都靠它。每段 0..255，
/// 越界一律 <see cref="ErrorKind.Address"/>，由驱动统一映射成坏点/连接错误。
/// </summary>
public static class AdsNetId
{
    private const string Protocol = "ads";
    private const int OctetCount = 6;

    /// <summary>把 <c>a.b.c.d.e.f</c> 文本解析成 6 字节；越段或段数错误抛 Address。</summary>
    public static byte[] ToBytes(string netId)
    {
        if (string.IsNullOrWhiteSpace(netId))
            throw DriverException.Address(Protocol, "encode", "AMS NetId is empty");

        var parts = netId.Trim().Split('.');
        if (parts.Length != OctetCount)
            throw DriverException.Address(Protocol, "encode",
                $"AMS NetId '{netId}' must have {OctetCount} dot-separated octets");

        var result = new byte[OctetCount];
        for (var i = 0; i < OctetCount; i++)
        {
            if (!byte.TryParse(parts[i].Trim(), out var octet))
                throw DriverException.Address(Protocol, "encode",
                    $"AMS NetId '{netId}' has a non-byte octet '{parts[i]}' at position {i + 1}");
            result[i] = octet;
        }

        return result;
    }

    /// <summary>把 6 字节 NetId 还原成 <c>a.b.c.d.e.f</c> 文本。</summary>
    public static string ToString(ReadOnlySpan<byte> netId)
    {
        if (netId.Length != OctetCount)
            throw DriverException.Address(Protocol, "encode",
                $"AMS NetId must be {OctetCount} bytes, got {netId.Length}");

        return string.Join('.', netId.ToArray());
    }
}
