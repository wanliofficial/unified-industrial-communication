using System.Text;

namespace Uic.Codec.EipCip;

/// <summary>符号的外部访问权限（RSLogix 口径，与在线属性 10 / .acd Comps.Dat 共用）。</summary>
public enum SymbolExternalAccess
{
    None,
    ReadOnly,
    ReadWrite,
    Unknown,
}

/// <summary>
/// 在线/离线变量树的一个节点。纯值对象：不含句柄、不含非托管资源，重建树不影响已发出的节点。
/// Children 习惯上用 <see cref="List{T}"/> 构造，Add 时就地追加；上层可用 Loaded 表达懒加载。
/// </summary>
public sealed record CipSymbolNode(
    string FullName,
    string Name,
    ushort InstanceId,
    ushort TypeCode,
    SymbolExternalAccess Access,
    IReadOnlyList<CipSymbolNode> Children,
    bool Loaded);

/// <summary>
/// 变量树：按 FullName 索引，点号分段决定父子。空 FullName 是根。
/// 懒加载由上层决定：未展开的节点 Loaded=false、Children 为空，展开后上层 Add 子节点即可。
/// </summary>
public sealed class CipSymbolTree
{
    private readonly Dictionary<string, CipSymbolNode> _byName = new(StringComparer.Ordinal);

    public CipSymbolNode Root { get; } = new(
        string.Empty, string.Empty, 0, 0, SymbolExternalAccess.Unknown,
        new List<CipSymbolNode>(), true);

    public CipSymbolTree() => _byName[string.Empty] = Root;

    public bool TryFind(string fullName, out CipSymbolNode node)
        => _byName.TryGetValue(fullName ?? string.Empty, out node!);

    /// <summary>
    /// 登记节点并按 FullName 的最后一个 '.' 挂到父节点下。父节点不存在时建占位节点（Loaded=false），
    /// 这样先见到子节点再见到父节点也能正确成树；父节点随后 Add 时会替换占位节点并继承已挂的子节点。
    /// </summary>
    public void Add(CipSymbolNode node)
    {
        ArgumentNullException.ThrowIfNull(node);

        if (_byName.TryGetValue(node.FullName, out var existing) && !existing.Loaded)
        {
            // 用真实节点替换占位节点，并把占位节点已经收集的子节点迁移过来。
            var inherited = new List<CipSymbolNode>(node.Children is List<CipSymbolNode> own ? own : node.Children);
            foreach (var child in existing.Children)
                if (!inherited.Contains(child)) inherited.Add(child);
            node = node with { Children = inherited, Loaded = true };
        }
        _byName[node.FullName] = node;

        var dot = node.FullName.LastIndexOf('.');
        var parentName = dot < 0 ? string.Empty : node.FullName[..dot];
        if (_byName.TryGetValue(parentName, out var parent))
        {
            Attach(parentName, parent, node);
            return;
        }

        var leaf = dot < 0 ? node.FullName : node.FullName[(dot + 1)..];
        var placeholder = new CipSymbolNode(
            parentName, leaf, 0, 0, SymbolExternalAccess.Unknown,
            new List<CipSymbolNode> { node }, false);
        _byName[parentName] = placeholder;

        var grandDot = parentName.LastIndexOf('.');
        var grandName = grandDot < 0 ? string.Empty : parentName[..grandDot];
        if (_byName.TryGetValue(grandName, out var grand)) Attach(grandName, grand, placeholder);
    }

    public IReadOnlyList<CipSymbolNode> ChildrenOf(string fullName)
        => TryFind(fullName, out var node) ? node.Children : Array.Empty<CipSymbolNode>();

    /// <summary>子节点列表原地可变则直接追加；不可变则 with 一份新列表并更新索引。同名旧节点先剔除。</summary>
    private void Attach(string fullName, CipSymbolNode parent, CipSymbolNode child)
    {
        if (parent.Children is List<CipSymbolNode> list)
        {
            list.RemoveAll(c => string.Equals(c.FullName, child.FullName, StringComparison.Ordinal));
            list.Add(child);
            return;
        }

        var copy = new List<CipSymbolNode>(parent.Children);
        copy.RemoveAll(c => string.Equals(c.FullName, child.FullName, StringComparison.Ordinal));
        copy.Add(child);
        _byName[fullName] = parent with { Children = copy };
    }
}

/// <summary>
/// 文件内共享的符号索引：让 CipStructTemplateCache 的「符号树反查 CRC→实例号」有真实数据来源。
/// 在线 0x55 解析出的每个节点都会登记进来；Clear 由缓存清空时一并调用。
/// </summary>
internal static class CipSymbolRegistry
{
    private static readonly object Gate = new();
    private static readonly Dictionary<ushort, int> ByCrc = new();
    private static readonly Dictionary<string, int> ByName = new(StringComparer.Ordinal);

    internal static void Register(CipSymbolNode node)
    {
        ArgumentNullException.ThrowIfNull(node);
        lock (Gate)
        {
            ByCrc[Crc16(node.Name)] = node.InstanceId;
            // 类型码低 12 位就是模板实例号，也登记为一条 CRC 键，兼容驱动拿到的 crc 来自类型码的场景。
            ByCrc[(ushort)(node.TypeCode & 0x0FFF)] = node.InstanceId;
            ByName[node.FullName] = node.InstanceId;
        }
    }

    internal static bool TryResolveByCrc(ushort crc, out int instanceId)
    {
        lock (Gate) return ByCrc.TryGetValue(crc, out instanceId);
    }

    internal static bool TryResolveByName(string name, out int instanceId)
    {
        lock (Gate) return ByName.TryGetValue(name ?? string.Empty, out instanceId);
    }

    internal static void Clear()
    {
        lock (Gate)
        {
            ByCrc.Clear();
            ByName.Clear();
        }
    }

    /// <summary>CRC-16/CCITT-FALSE，初值 0xFFFF、多项式 0x1021；只用于索引，不参与协议。</summary>
    private static ushort Crc16(string text)
    {
        var crc = 0xFFFFu;
        foreach (var b in Encoding.Latin1.GetBytes(text))
        {
            crc ^= (uint)b << 8;
            for (var i = 0; i < 8; i++)
                crc = (crc << 1) ^ ((crc & 0x8000) != 0 ? 0x1021u : 0u);
        }
        return (ushort)crc;
    }
}
