namespace Uic.Codec.EipCip;

/// <summary>
/// CIP Identity Object 的友好名。已知项走小表，未知项回退 RSLinx 风格的
/// "<模型/类型> rev <major>.<minor>" 描述，保证任何设备都能给出可读短名。
/// 表只承载展示名，不改变协议解析；未知码绝不臆造具体型号。
/// </summary>
public static class CipIdentity
{
    private static readonly IReadOnlyDictionary<ushort, string> Vendors = new Dictionary<ushort, string>
    {
        [0x0001] = "Rockwell Automation/Allen-Bradley",
        [0x0002] = "Omron",
        [0x0003] = "Mitsubishi Electric",
        [0x0005] = "Siemens",
        [0x0006] = "Rockwell Software",
        [0x0008] = "Schneider Electric",
        [0x0011] = "ABB",
        [0x0030] = "Ingersoll-Rand",
    };

    private static readonly IReadOnlyDictionary<ushort, string> ProductTypes = new Dictionary<ushort, string>
    {
        [0x0000] = "Generic",
        [0x0002] = "Programmable Logic Controller",
        [0x0003] = "Programmable Logic Controller (legacy)",
        [0x0004] = "Human Machine Interface",
        [0x0005] = "Programming Terminal",
        [0x0007] = "Communications Adapter",
        [0x000C] = "Drive",
        [0x0010] = "Ethernet/IP Adapter",
    };

    public static string ShortDescription(
        ushort vendorId, ushort productType, ushort productCode, ushort major, ushort minor)
    {
        // 产品码到目录号的映射随型号/固件变化，不在本层臆造；统一回退到 RSLinx 风格的
        // "<厂商> <类型> 0x<code> rev <major>.<minor>"，已知厂商/类型部分友好化。
        var revision = $"rev {major}.{minor}";
        var vendor = Vendors.TryGetValue(vendorId, out var v) ? v : $"Vendor 0x{vendorId:X4}";
        var type = ProductTypes.TryGetValue(productType, out var t) ? t : $"Type 0x{productType:X4}";
        return $"{vendor} {type} 0x{productCode:X4} {revision}";
    }
}
