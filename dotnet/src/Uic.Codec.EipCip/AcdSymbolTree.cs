namespace Uic.Codec.EipCip;

/// <summary>
/// 离线工程里的一个标签/成员。数组维度只信 TagInfo.XML（不拿 CIP 类型码猜），
/// RawType 保留 XML 给出的原始类型文本，Hidden 标记 Rockwell 隐藏成员/被权限隐藏的标签。
/// 离线树只描述类型/维度/权限，绝不伪造在线过程值。
/// </summary>
public sealed record AcdTagInfo(
    string Name,
    string DataType,
    IReadOnlyList<int> Dimensions,
    string? RawType,
    bool Hidden);

/// <summary>离线符号树（扁平索引 + 按名字查找）。</summary>
public sealed class AcdSymbolTree
{
    private readonly Dictionary<string, AcdTagInfo> _byName;

    internal AcdSymbolTree(IReadOnlyList<AcdTagInfo> tags)
    {
        ArgumentNullException.ThrowIfNull(tags);
        Tags = tags;
        _byName = new Dictionary<string, AcdTagInfo>(StringComparer.Ordinal);
        foreach (var tag in tags) _byName[tag.Name] = tag;
    }

    public IReadOnlyList<AcdTagInfo> Tags { get; }

    public bool TryFind(string name, out AcdTagInfo tag)
        => _byName.TryGetValue(name ?? string.Empty, out tag!);
}
