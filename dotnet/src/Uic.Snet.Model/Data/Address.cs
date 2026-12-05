using Snet.Model.@enum;

namespace Snet.Model.data;

/// <summary>
/// 一组读写地址点的容器。SN 可存机台号/组名/车间，便于跨设备聚合。
/// </summary>
public class Address
{
    public string SN { get; set; } = Guid.NewGuid().ToUpperNString();
    public List<AddressDetails> AddressArray { get; set; } = new();
    public DateTime CreationTime { get; set; } = DateTime.Now;

    public Address() { }

    public Address(string sn, List<AddressDetails> addressArray, DateTime creationTime)
    {
        SN = sn;
        AddressArray = addressArray;
        CreationTime = creationTime;
    }

    /// <summary>
    /// 按地址名或别名查找。两者都为 null 时返回 null（避免「查全部」的误用）。
    /// 地址名优先，命中即返回。
    /// </summary>
    public AddressDetails? GetAddressInfo(string? name, string? anotherName)
    {
        if (name is null && anotherName is null) return null;
        foreach (var d in AddressArray)
        {
            if (name is not null && d.AddressName == name) return d;
        }
        foreach (var d in AddressArray)
        {
            if (anotherName is not null && d.AddressAnotherName == anotherName) return d;
        }
        return null;
    }

    /// <summary>验证所有地址都已设置非空地址名。空列表视为有效。</summary>
    public bool CheckAddress()
    {
        foreach (var d in AddressArray)
        {
            if (string.IsNullOrEmpty(d.AddressName)) return false;
        }
        return true;
    }

    /// <summary>筛选出实际地址（Reality），返回新列表，不改动原集合。</summary>
    public List<AddressDetails> RemoveVirtualAddress()
    {
        var result = new List<AddressDetails>();
        foreach (var d in AddressArray)
        {
            if (d.AddressType == AddressType.Reality) result.Add(d);
        }
        return result;
    }

    /// <summary>统计实际地址数，不产生中间列表。</summary>
    public int GetRealityAddressCount()
    {
        var count = 0;
        foreach (var d in AddressArray)
        {
            if (d.AddressType == AddressType.Reality) count++;
        }
        return count;
    }
}

/// <summary>
/// 单个点位的配置。独立类（不继承 Address），可被 <see cref="AddressValue"/> 继承。
/// </summary>
public class AddressDetails
{
    public string SN { get; set; } = Guid.NewGuid().ToUpperNString();

    /// <summary>PLC 地址名（如 "1"、"DB1.DBX0.0"）。扩展数据的虚拟点可为空。</summary>
    public string? AddressName { get; set; }

    public string? AddressAnotherName { get; set; }
    public string? AddressPropertyName { get; set; }
    public string? AddressDescribe { get; set; }
    public object? AddressExtendParam { get; set; }
    public AddressMq? AddressMqParam { get; set; }
    public AddressParse? AddressParseParam { get; set; }

    public DataType AddressDataType { get; set; } = DataType.String;
    public AddressType AddressType { get; set; } = AddressType.Reality;
    public bool IsEnable { get; set; } = true;

    /// <summary>数组类型时的长度；标量默认 1。</summary>
    public ushort Length { get; set; } = 1;

    /// <summary>字符串编码。构造传 null 映射为 UTF8（Snet 26.235.x 起的约定）。</summary>
    public EncodingType EncodingType { get; set; } = EncodingType.UTF8;

    public AddressDetails() { }

    /// <summary>最简定义：地址名 + 数据类型（可选长度/编码）。</summary>
    public AddressDetails(string addressName, DataType addressDataType, ushort length = 1, EncodingType? encodingType = null)
    {
        AddressName = addressName;
        AddressDataType = addressDataType;
        Length = length;
        EncodingType = encodingType ?? EncodingType.UTF8;
    }

    /// <summary>完整定义。</summary>
    public AddressDetails(
        string sn,
        string addressName,
        string? addressAnotherName,
        string? addressPropertyName,
        string? addressDescribe,
        object? addressExtendParam,
        AddressMq? addressMqParam,
        AddressParse? addressParseParam,
        DataType addressDataType,
        AddressType addressType,
        bool isEnable,
        ushort length,
        EncodingType encodingType)
    {
        SN = sn;
        AddressName = addressName;
        AddressAnotherName = addressAnotherName;
        AddressPropertyName = addressPropertyName;
        AddressDescribe = addressDescribe;
        AddressExtendParam = addressExtendParam;
        AddressMqParam = addressMqParam;
        AddressParseParam = addressParseParam;
        AddressDataType = addressDataType;
        AddressType = addressType;
        IsEnable = isEnable;
        Length = length;
        EncodingType = encodingType;
        if (EncodingType == default && encodingType == default) EncodingType = EncodingType.UTF8;
    }

    /// <summary>把另一个 AddressDetails 的全部基础属性复制到本实例（供 AddressValue.SET 复用）。</summary>
    public void CopyDetailsFrom(AddressDetails source)
    {
        SN = source.SN;
        AddressName = source.AddressName;
        AddressAnotherName = source.AddressAnotherName;
        AddressPropertyName = source.AddressPropertyName;
        AddressDescribe = source.AddressDescribe;
        AddressExtendParam = source.AddressExtendParam;
        AddressMqParam = source.AddressMqParam;
        AddressParseParam = source.AddressParseParam;
        AddressDataType = source.AddressDataType;
        AddressType = source.AddressType;
        IsEnable = source.IsEnable;
        Length = source.Length;
        EncodingType = source.EncodingType;
    }
}