using System.Globalization;
using Uic.Driver;

namespace Uic.Codec.Iec104;

/// <summary>
/// IEC 104 的 <c>ca:ioa</c> 地址：公共地址 CA + 信息对象地址 IOA。
///
/// 复用 <see cref="PointAddress"/> 的 <c>area:offset</c> 结构：Area 是十进制 CA
/// （1..65534，0xFFFF 保留给广播），Offset 是 IOA（0..0xFFFFFF，3 字节小端）。
/// IEC 104 没有 word.bit 寻址——一个 IOA 就是一个点——所以 Bit 必须缺省。
/// 所有非法地址在组帧前归 <see cref="ErrorKind.Address"/>，由驱动统一落坏点。
/// </summary>
public readonly record struct Iec104Address(ushort CommonAddress, int InformationObjectAddress)
{
    private const string Protocol = "iec104";

    /// <summary>把驱动层寄存器地址解析成 IEC 104 的 (CA, IOA)。</summary>
    public static Iec104Address From(PointAddress address)
    {
        if (address.Kind != PointAddressKind.Register)
            throw DriverException.Address(Protocol, "encode",
                $"IEC 104 supports only register addresses (ca:ioa), got {address.Kind}");

        if (address.Bit >= 0)
            throw DriverException.Address(Protocol, "encode",
                $"IEC 104 has no bit addressing; one IOA is one point (bit {address.Bit} is invalid)");

        var area = (address.Area ?? string.Empty).Trim();
        if (!int.TryParse(area, NumberStyles.None, CultureInfo.InvariantCulture, out var commonAddress))
            throw DriverException.Address(Protocol, "encode",
                $"IEC 104 common address must be decimal, got '{area}'");

        if (commonAddress < 1 || commonAddress > Iec104Constants.MaxCommonAddress)
            throw DriverException.Address(Protocol, "encode",
                $"IEC 104 common address {commonAddress} is outside 1..{Iec104Constants.MaxCommonAddress}");

        var ioa = address.Offset;
        if (ioa < 0 || ioa > Iec104Constants.MaxObjectAddress)
            throw DriverException.Address(Protocol, "encode",
                $"IEC 104 information object address {ioa} is outside 0..0x{Iec104Constants.MaxObjectAddress:X}");

        return new Iec104Address((ushort)commonAddress, ioa);
    }

    /// <summary>拼回配置里的 <c>ca:ioa</c> 文本。</summary>
    public static string ToAddressName(int commonAddress, int informationObjectAddress)
    {
        if (commonAddress < 1 || commonAddress > Iec104Constants.MaxCommonAddress)
            throw new ArgumentOutOfRangeException(nameof(commonAddress), commonAddress,
                $"IEC 104 common address must be 1..{Iec104Constants.MaxCommonAddress}");
        if (informationObjectAddress < 0 || informationObjectAddress > Iec104Constants.MaxObjectAddress)
            throw new ArgumentOutOfRangeException(nameof(informationObjectAddress), informationObjectAddress,
                $"IEC 104 IOA must be 0..0x{Iec104Constants.MaxObjectAddress:X}");

        return string.Create(CultureInfo.InvariantCulture, $"{commonAddress}:{informationObjectAddress}");
    }

    public override string ToString() => ToAddressName(CommonAddress, InformationObjectAddress);
}
