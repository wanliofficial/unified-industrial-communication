using Uic.Codec.EipCip;

namespace Uic.Driver.EipCip;

/// <summary>
/// EtherNet/IP + CIP 变量浏览独立服务：在线 Symbol Object(0x6B) 枚举 + 离线 .acd 工程解析。
///
/// 刻意不进 <c>IDaq/DaqAbstract</c>：Browse 是低频的诊断/配置动作，一次调用可能翻几百个
/// 实例，把它塞进逐轮采集的采集接口只会让每个驱动都被迫实现一堆用不上的方法。浏览器
/// 借 <see cref="EipCipDaq.SendAsync"/> 复用已建立的会话与传输方式（unconnected/connected），
/// 不自建连接、不另起线程。
/// </summary>
public sealed class EipCipBrowser
{
    /// <summary>Symbol Object 类号。</summary>
    private const ushort SymbolClassId = 0x6B;

    /// <summary>0x55 枚举属性集：{1,2,3,5,6,8}，v18+ 追加 {10}=ExternalAccess。</summary>
    private static readonly ushort[] SymbolAttributes = { 1, 2, 3, 5, 6, 8, 10 };

    /// <summary>分页上限：防御固件对起始实例的异常回包导致死循环。</summary>
    private const int MaxPages = 4096;

    private readonly EipCipDaq _daq;

    public EipCipBrowser(EipCipDaq daq)
        => _daq = daq ?? throw new ArgumentNullException(nameof(daq));

    /// <summary>在线符号树（点号分段成父子）。</summary>
    public CipSymbolTree OnlineTree { get; private set; } = new();

    /// <summary>最近一次载入的离线工程树；未载入时为 null。</summary>
    public AcdSymbolTree? OfflineTree { get; private set; }

    /// <summary>
    /// 从实例 1 起逐页枚举 Symbol Object 的 0x55 属性列表，解析进 <see cref="OnlineTree"/>。
    /// status 0x06（partial transfer）视为「带部分结果的一页」：照常解析并在末尾实例后继续，
    /// 而不是把已经收到的节点丢掉。
    /// </summary>
    public async Task<IReadOnlyList<CipSymbolNode>> LoadOnlineAsync(CancellationToken token = default)
    {
        var all = new List<CipSymbolNode>();
        ushort start = 1;

        for (var page = 0; page < MaxPages; page++)
        {
            var cip = EipCipDaq.BuildPaddedInstanceAttributeList(SymbolClassId, start, SymbolAttributes);
            var reply = await _daq.SendAsync(cip, token).ConfigureAwait(false);
            if (!reply.IsOk && reply.Status != 0x06)
                throw CipStatus.ToException(reply.Status, "browse");

            if (reply.Data.IsEmpty) break;
            var nodes = CipSymbolBrowser.ParseInstanceAttributeList(
                SymbolClassId, reply.Data.Span, OnlineTree);
            if (nodes.Count == 0) break;

            all.AddRange(nodes);
            var next = unchecked((ushort)(nodes[^1].InstanceId + 1));
            if (next == 0 || next <= start) break; // 回绕/不前进：停止，避免重复分页
            start = next;
        }

        return all;
    }

    /// <summary>载入离线 .acd 工程（路径）。</summary>
    public AcdSymbolTree LoadOffline(string path)
    {
        OfflineTree = AcdArchiveReader.Read(path);
        return OfflineTree;
    }

    /// <summary>载入离线 .acd 工程（流）。</summary>
    public AcdSymbolTree LoadOffline(Stream archive)
    {
        OfflineTree = AcdArchiveReader.Read(archive);
        return OfflineTree;
    }

    /// <summary>按全名取在线节点；找不到返回 false。</summary>
    public bool TryFind(string fullName, out CipSymbolNode node)
        => OnlineTree.TryFind(fullName, out node);

    /// <summary>展开一个在线节点的直接子节点。</summary>
    public IReadOnlyList<CipSymbolNode> ChildrenOf(string fullName)
        => OnlineTree.ChildrenOf(fullName);

    /// <summary>清空在线/离线树，便于重新枚举。</summary>
    public void Reset()
    {
        OnlineTree = new CipSymbolTree();
        OfflineTree = null;
    }

    /// <summary>设备身份友好名（厂商/产品码表 + 未知回退）。</summary>
    public static string Describe(
        ushort vendorId, ushort productType, ushort productCode, ushort major, ushort minor)
        => CipIdentity.ShortDescription(vendorId, productType, productCode, major, minor);
}
