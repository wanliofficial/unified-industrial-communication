using System.Globalization;
using Uic.Driver;

namespace Uic.Codec.Fins;

/// <summary>
/// 一个 FINS 内存区地址：区代码 + 16 位字地址 + 可选的位号。
/// <see cref="IsBit"/> 决定走 word 还是 bit area code；两者在 FINS 里是不同区代码。
///
/// 区表按 W342 的 CS/CJ/CP 通用集合收窄：CIO/WR/HR/AR/DM 与 EM0..EM12。
/// EM bank 编在 area token 里（<c>EM7:100</c>），不把 bank 拆成配置字段——
/// 这样一条地址文本就能完整描述「哪个 bank 的哪个字」，迁移和日志都不丢信息。
/// </summary>
public readonly record struct FinsAddress(
    string AreaName, byte AreaCode, int WordAddress, int BitAddress, bool IsBit)
{
    private const string Protocol = "fins";

    /// <summary>本版覆盖的 EM bank 上限：W342 的 CS/CJ/CP 通用表只到 EM12。</summary>
    private const int MaxEmBank = 12;

    private static readonly Dictionary<string, (byte Word, byte Bit)> FixedAreas =
        new(StringComparer.OrdinalIgnoreCase)
        {
            ["CIO"] = (0xB0, 0x30),
            ["WR"] = (0xB1, 0x31),
            ["HR"] = (0xB2, 0x32),
            ["AR"] = (0xB3, 0x33),
            ["DM"] = (0x82, 0x02),
        };

    /// <summary>
    /// 把驱动层寄存器地址翻成 FINS 区代码。
    ///
    /// 只接受 <see cref="PointAddressKind.Register"/>：FINS 没有符号寻址，
    /// 把 symbol 地址硬塞进某个区会让「配错协议」表现为「读到另一个点」。
    /// 未知区、越界 bank、越界位号全部在组帧前拒绝，错误类别固定为
    /// <see cref="ErrorKind.Address"/>，由驱动统一映射成坏点质量。
    /// </summary>
    public static FinsAddress From(PointAddress address)
    {
        if (address.Kind != PointAddressKind.Register)
            throw DriverException.Address(Protocol, "encode",
                $"FINS supports only register addresses (area:offset[.bit]), got {address.Kind}");

        var area = (address.Area ?? string.Empty).Trim();
        if (area.Length == 0)
            throw DriverException.Address(Protocol, "encode", "FINS address is missing an area");

        var wordAddress = address.Offset;
        if (wordAddress is < 0 or > FinsConstants.MaxAddress)
            throw DriverException.Address(Protocol, "encode",
                $"FINS word address {wordAddress} is outside 0..{FinsConstants.MaxAddress}");

        if (address.Bit < -1)
            throw DriverException.Address(Protocol, "encode",
                $"FINS bit {address.Bit} must be 0..15, or omitted for word access");

        var isBit = address.Bit >= 0;
        if (isBit && address.Bit > 15)
            throw DriverException.Address(Protocol, "encode",
                $"FINS bit {address.Bit} must be 0..15");

        var (name, wordCode, bitCode) = ResolveArea(area);
        return new FinsAddress(
            name,
            isBit ? bitCode : wordCode,
            wordAddress,
            isBit ? address.Bit : 0,
            isBit);
    }

    private static (string Name, byte Word, byte Bit) ResolveArea(string area)
    {
        if (FixedAreas.TryGetValue(area, out var codes))
            return (area.ToUpperInvariant(), codes.Word, codes.Bit);

        // EM 必须带 bank：EM 单独出现不是「bank 0」，而是一个不完整地址。
        if (area.StartsWith("EM", StringComparison.OrdinalIgnoreCase))
        {
            var digits = area[2..];
            if (digits.Length > 0 &&
                int.TryParse(digits, NumberStyles.None, CultureInfo.InvariantCulture, out var bank))
            {
                if (bank > MaxEmBank)
                    throw DriverException.Address(Protocol, "encode",
                        $"FINS EM bank {bank} is not supported; this driver covers EM0..EM{MaxEmBank}");

                return ($"EM{bank.ToString(CultureInfo.InvariantCulture)}",
                    (byte)(0xA0 + bank), (byte)(0x20 + bank));
            }
        }

        throw DriverException.Address(Protocol, "encode",
            $"unknown FINS area '{area}'; supported areas are CIO, WR, HR, AR, DM and EM0..EM{MaxEmBank}");
    }
}
