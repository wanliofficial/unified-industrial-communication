using System.Buffers.Binary;
using System.Text;
using Uic.Codec.EipCip;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// Wave 4 在线变量树：0x6B 逐实例记录（实例号/名字/类型/地址/维度/外部访问）、
/// ExternalAccess 映射、树的父子与懒加载、CRC 反查、Identity 友好名回退。
/// 回包字节按记录布局手算，不依赖驱动发包。
/// </summary>
internal static class CipSymbolTreeTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("eip/symbol_attribute_list_parses", AttributeListParses));
        tests.Add(new TestCase("eip/symbol_external_access_maps", ExternalAccessMaps));
        tests.Add(new TestCase("eip/symbol_tree_builds_parents", TreeBuildsParents));
        tests.Add(new TestCase("eip/symbol_tree_lazy_children", TreeLazyChildren));
        tests.Add(new TestCase("eip/symbol_crc_reverse_lookup", CrcReverseLookup));
        tests.Add(new TestCase("eip/identity_short_description_fallback", IdentityShortDescription));
    }

    private static Task AttributeListParses(TestContext t)
    {
        var tree = new CipSymbolTree();
        var nodes = CipSymbolBrowser.ParseInstanceAttributeList(
            CipSymbolBrowser.SymbolClassId, BuildReply(), tree);

        t.Equal(3, nodes.Count, "one node per record");
        t.Equal("Program", nodes[0].Name, "record 0 name");
        t.Equal((ushort)1, nodes[0].InstanceId, "record 0 instance");
        t.Equal((ushort)0x0000, nodes[0].TypeCode, "record 0 type");
        t.Equal(SymbolExternalAccess.ReadOnly, nodes[0].Access, "record 0 access = 2 (Read Only)");

        t.Equal("Program:Main", nodes[1].FullName, "record 1 keeps the full tag name");
        t.Equal((ushort)2, nodes[1].InstanceId, "record 1 instance");
        t.Equal(SymbolExternalAccess.ReadWrite, nodes[1].Access, "record 1 access = 0 (Read/Write)");

        t.Equal("Program:Main.Counter", nodes[2].Name, "record 2 name");
        t.Equal((ushort)0x00C4, nodes[2].TypeCode, "record 2 type = DINT");
        t.Equal(SymbolExternalAccess.None, nodes[2].Access, "record 2 access = 3 (None)");
        t.Ok(nodes[2].Loaded, "online nodes are loaded");

        // 老固件（v18 之前）不带属性 10：整条记录少 1 字节也不能误判。
        var oldFirmware = CipSymbolBrowser.ParseInstanceAttributeList(
            CipSymbolBrowser.SymbolClassId, BuildRecord(7, "Old", 0x0000, access: null), new CipSymbolTree());
        t.Equal(1, oldFirmware.Count, "old-firmware record still parses");
        t.Equal(SymbolExternalAccess.Unknown, oldFirmware[0].Access, "missing attribute 10 is Unknown, not Read/Write");

        // 类号不对：0x55 不是 Symbol Object 的枚举，直接拒绝。
        var ex = t.Throws<DriverException>(
            () => CipSymbolBrowser.ParseInstanceAttributeList(0x6C, BuildReply(), new CipSymbolTree()),
            "attribute list on another class is rejected");
        t.Equal(ErrorKind.Protocol, ex.Kind, "wrong class is a protocol error");

        // 截断到记录头中间。
        t.Throws<DriverException>(
            () => CipSymbolBrowser.ParseInstanceAttributeList(
                CipSymbolBrowser.SymbolClassId, BuildReply().AsSpan(0, 10), new CipSymbolTree()),
            "a truncated symbol record is rejected");

        return Task.CompletedTask;
    }

    private static Task ExternalAccessMaps(TestContext t)
    {
        t.Equal(SymbolExternalAccess.ReadWrite, CipSymbolBrowser.ParseExternalAccess(0), "0 = Read/Write");
        t.Equal(SymbolExternalAccess.ReadOnly, CipSymbolBrowser.ParseExternalAccess(2), "2 = Read Only");
        t.Equal(SymbolExternalAccess.None, CipSymbolBrowser.ParseExternalAccess(3), "3 = None");

        // 1/255/其它都不是合法权限：绝不能猜成 ReadOnly 或 ReadWrite。
        t.Equal(SymbolExternalAccess.Unknown, CipSymbolBrowser.ParseExternalAccess(1), "1 = Unknown");
        t.Equal(SymbolExternalAccess.Unknown, CipSymbolBrowser.ParseExternalAccess(255), "255 = Unknown");
        t.Equal(SymbolExternalAccess.Unknown, CipSymbolBrowser.ParseExternalAccess(0x1234), "out-of-range = Unknown");

        return Task.CompletedTask;
    }

    private static Task TreeBuildsParents(TestContext t)
    {
        var tree = new CipSymbolTree();
        tree.Add(Node("A.B", 2));
        tree.Add(Node("A.C", 3));

        t.Ok(tree.TryFind("A.B", out _), "child B is indexed");
        t.Ok(tree.TryFind("A.C", out _), "child C is indexed");
        t.Ok(tree.TryFind("A", out var parent), "the parent placeholder is indexed");
        t.Ok(!parent.Loaded, "a placeholder parent is not loaded");
        t.Equal("A.B,A.C", string.Join(",", tree.ChildrenOf("A").Select(c => c.FullName)),
            "both children hang off the placeholder parent");
        t.Equal("A", tree.ChildrenOf(string.Empty).Single().FullName, "root has exactly one child: A");

        // 后来才见到真实父节点：替换占位并迁移已挂子节点。
        tree.Add(Node("A", 1));
        t.Ok(tree.TryFind("A", out var loaded), "the real parent replaced the placeholder");
        t.Ok(loaded.Loaded, "the real parent is loaded");
        t.Equal((ushort)1, loaded.InstanceId, "the real parent keeps its instance id");
        t.Equal("A.B,A.C", string.Join(",", tree.ChildrenOf("A").Select(c => c.FullName)),
            "children are inherited by the real parent");

        // 重复登记同名节点：用后到的替换，不允许同一父下出现两份。
        tree.Add(Node("A.B", 9));
        t.Equal(2, tree.ChildrenOf("A").Count, "re-adding a child replaces it");
        t.Equal((ushort)9, tree.ChildrenOf("A").Single(c => c.FullName == "A.B").InstanceId,
            "the latest registration wins");

        return Task.CompletedTask;
    }

    private static Task TreeLazyChildren(TestContext t)
    {
        var tree = new CipSymbolTree();

        var lazy = new CipSymbolNode(
            "Program:Main", "Program:Main", 1, 0, SymbolExternalAccess.Unknown,
            new List<CipSymbolNode>(), Loaded: false);
        tree.Add(lazy);
        t.Ok(!tree.TryFind("Program:Main", out var stored) || !stored.Loaded, "an unexpanded node stays unloaded");
        t.Equal(0, tree.ChildrenOf("Program:Main").Count, "an unexpanded node has no children");

        // 展开后由上层 Add 子节点：ChildrenOf 立即可见。
        tree.Add(new CipSymbolNode(
            "Program:Main.Counter", "Program:Main.Counter", 2, 0x00C4,
            SymbolExternalAccess.ReadWrite, new List<CipSymbolNode>(), Loaded: true));
        t.Equal("Program:Main.Counter", tree.ChildrenOf("Program:Main").Single().FullName,
            "Add attaches a child to an existing parent");
        t.Equal(0, tree.ChildrenOf("Nope").Count, "unknown parent yields an empty list");

        return Task.CompletedTask;
    }

    private static Task CrcReverseLookup(TestContext t)
    {
        try
        {
            CipSymbolRegistry.Register(new CipSymbolNode(
                "Program:Main.MyUDT", "MyUDT", 0x0201, 0x00C4,
                SymbolExternalAccess.ReadWrite, new List<CipSymbolNode>(), Loaded: true));

            t.Ok(CipSymbolRegistry.TryResolveByName("Program:Main.MyUDT", out var byName), "name lookup hits");
            t.Equal(0x0201, byName, "name resolves to the instance id");

            // 类型码低 12 位也是合法反查键（驱动拿到的 crc 可能来自类型码）。
            t.Ok(CipSymbolRegistry.TryResolveByCrc((ushort)(0x00C4 & 0x0FFF), out var byType), "type-code lookup hits");
            t.Equal(0x0201, byType, "type code resolves to the instance id");

            CipSymbolRegistry.Clear();
            t.Ok(!CipSymbolRegistry.TryResolveByName("Program:Main.MyUDT", out _), "Clear drops name entries");
            t.Ok(!CipSymbolRegistry.TryResolveByCrc(0x00C4, out _), "Clear drops crc entries");
        }
        finally
        {
            CipSymbolRegistry.Clear();
        }

        return Task.CompletedTask;
    }

    private static Task IdentityShortDescription(TestContext t)
    {
        var known = CipIdentity.ShortDescription(0x0001, 0x0002, 0x1B1E, 4, 2);
        t.Equal("Rockwell Automation/Allen-Bradley Programmable Logic Controller 0x1B1E rev 4.2",
            known, "known vendor/type are friendly-named");

        var unknown = CipIdentity.ShortDescription(0x9999, 0x7777, 0x1234, 1, 0);
        t.Contains(unknown, "Vendor 0x9999", "unknown vendor falls back to its code");
        t.Contains(unknown, "Type 0x7777", "unknown type falls back to its code");
        t.Contains(unknown, "0x1234", "product code is preserved");
        t.Contains(unknown, "rev 1.0", "revision is preserved");

        return Task.CompletedTask;
    }

    private static CipSymbolNode Node(string fullName, ushort instance)
        => new(fullName, fullName[(fullName.LastIndexOf('.') + 1)..], instance, 0, SymbolExternalAccess.ReadWrite,
            new List<CipSymbolNode>(), Loaded: true);

    /// <summary>三条实例记录：Program / Program:Main / Program:Main.Counter。</summary>
    private static byte[] BuildReply()
    {
        var a = BuildRecord(1, "Program", 0x0000, 2);
        var b = BuildRecord(2, "Program:Main", 0x0000, 0);
        var c = BuildRecord(3, "Program:Main.Counter", 0x00C4, 3);
        var buffer = new byte[a.Length + b.Length + c.Length];
        a.CopyTo(buffer, 0);
        b.CopyTo(buffer, a.Length);
        c.CopyTo(buffer, a.Length + b.Length);
        return buffer;
    }

    /// <summary>
    /// 单实例记录：UDINT 实例号 / UINT 名字长度 + 名字 / UINT 类型 / UDINT×5 地址字段 /
    /// UDINT 维度3 / [USINT 外部访问]（<paramref name="access"/> 为 null 时省略，模拟老固件）。
    /// </summary>
    private static byte[] BuildRecord(uint instance, string name, ushort typeCode, byte? access)
    {
        var nameBytes = Encoding.Latin1.GetBytes(name);
        var length = 4 + 2 + nameBytes.Length + 2 + 4 * 5 + 4 + (access.HasValue ? 1 : 0);
        var buffer = new byte[length];

        var o = 0;
        BinaryPrimitives.WriteUInt32LittleEndian(buffer.AsSpan(o, 4), instance);
        o += 4;
        BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(o, 2), (ushort)nameBytes.Length);
        o += 2;
        nameBytes.CopyTo(buffer, o);
        o += nameBytes.Length;
        BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(o, 2), typeCode);
        o += 2;
        o += 4 * 5; // symbolAddress / symbolObjectAddress / softwareControl / dim1 / dim2
        o += 4;     // dim3
        if (access.HasValue) buffer[o] = access.Value;

        return buffer;
    }
}
