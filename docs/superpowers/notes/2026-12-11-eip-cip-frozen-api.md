# EtherNet/IP + CIP 补齐（6 Wave）· 冻结公共 API 契约

> 冻结人：EIP-总领 ｜ 冻结日期：2026-12-11 ｜ correlationId：`eip-cip-completion-20261211`
> 本文件由 EIP-总领单独所有，其余席位只读。**公共签名要变更，必须先 MessageColleague 找 EIP-总领裁决**；
> 私有实现、内部辅助方法、文件内类型细节自由。所有席位按本契约编码，禁止越界改其他席位文件。

## 0. 全局硬约束（每个 task detail 同样写明）

1. 一个文件只有一个 owner；跨文件需求走 MessageColleague 找 EIP-总领协调，禁止越界修改。
2. 本机 SDK `10.0.405`，项目目标 `net10.0`，可正常编译（增量约 26–45 s，全量约 4.5 min）；
   交付证据 = 构建通过 + 全量测试实跑 + 手算黄金帧逐字节 + 扰动记录，不得假称通过。
3. 重连退避复用 `Uic.Engine/DeviceActor.cs:389` 的 `ScheduleMath.Backoff`，驱动层禁止另起重连线程。
4. 命名空间：codec 侧均为 `Uic.Codec.EipCip`；值模型为 `Uic.Domain`。
   风格沿用现有 `EipConstants/EipEncap/CipPath/CipMessage/CipTypes`：小端、纯函数无 IO、
   record struct 承载解析结果、错误统一 `DriverException(ErrorKind, protocol, op, msg)`。

---

## 1. EipConstants（owner：EIP-编解码核心）新增常量

```csharp
public static class EipConstants
{
    // CIP Forward Open 服务码（经 SendRRData 的 CIP 载荷承载，不是封装命令字；清单沿用 Cmd 前缀）
    public const byte CmdForwardOpen      = 0x54;
    public const byte CmdLargeForwardOpen = 0x5B;

    // Connected 传输的 Item 类型：0x00A1 是 Connected Address Item，0x00B1 是 Connected Data Item
    public const ushort ConnectedAddressItem = 0x00A1;
    public const ushort ConnectedDataItem    = 0x00B1;

    // 连接包大小协商（字节），online/离线解析统一口径
    public const int DefaultPacketBytes = 500;    // ForwardOpen 的 2 字节 Size 上限
    public const int LargePacketBytes   = 4000;   // LargeForwardOpen 默认大包
    public const int MaxPacketBytes     = 65535;  // LargeForwardOpen 的 4 字节 Size 上限
}
```

## 2. EipEncap（owner：EIP-编解码核心）新增签名

```csharp
public readonly record struct ForwardOpenParams(
    byte Priority, byte TimeTick,
    uint OToTConnectionId, uint TToOConnectionId,
    uint OToTSize, uint TToOSize,
    byte TimeoutMultiplier, byte TimeoutExponent,
    uint VendorIdOrPin,
    ReadOnlyMemory<byte> ConnectionPath);

public readonly record struct ForwardOpenResult(
    uint OToTConnectionId, uint TToOConnectionId,
    uint OToTSize, uint TToOSize,
    ushort SequenceNumber);

public static byte[] BuildForwardOpen(uint sessionHandle, ulong senderContext, bool large, ForwardOpenParams p);
public static ForwardOpenResult ParseForwardOpenResponse(ReadOnlySpan<byte> frame);
// 冻结签名保留：委托给下方带 connectionId 的重载并传 0（CID=0 仅供结构验证，真机不可用）。
public static byte[] BuildSendUnitData(uint sessionHandle, ulong senderContext, ushort sequence,
                                       ReadOnlySpan<byte> cip, bool large = false);
// 裁决增补（2026-12-11，EIP-总领）：Connected Address Item 需真实 O→T CID，由驱动层从
// ForwardOpenResult.OToTConnectionId 取后调此重载；第三参为 uint 以与冻结签名的 ushort sequence 区分。
public static byte[] BuildSendUnitData(uint sessionHandle, ulong senderContext, uint connectionId,
                                       ushort sequence, ReadOnlySpan<byte> cip, bool large = false);
public static bool TryGetUnitDataSequence(ReadOnlySpan<byte> frame, out ushort sequence);
// connected 带默认值兼容 EipCipDaq 既有 1 参调用（非破坏性扩展）。
public static ReadOnlySpan<byte> CipPayloadOf(ReadOnlySpan<byte> frame, bool connected = false);
```

约定：`BuildForwardOpen` 组 SendRRData 帧（CIP 载荷 = 服务码 + 32B 参数 + 连接路径，路径字长向上补偶）；
`large=true` 用 4 字节 Size 与 `CmdLargeForwardOpen`，否则 2 字节 Size 与 `CmdForwardOpen`，超范围抛 Address。
`BuildSendUnitData` 的 Connected Data Item = `0x00B1` + 2B 序号 + CIP；地址项 = `0x00A1` + 4B ConnectionId。
地址项的 CID 必须是 ForwardOpen 协商出的真实 O→T CID：冻结的 5 参签名传 0 仅供帧结构验证，
**真实连接帧必须走带 `uint connectionId` 的 6 参重载**，否则真机上连接被拒。这是 2026-12-11 总领裁决的契约增补。
`TryGetUnitDataSequence` 从 Connected Data Item 读回 2B 序号；不是 UnitData 帧返回 false。
`CipPayloadOf`：`connected=true` 剥 24B 头 + 地址项 + 数据项 + 序号；`false` 走现有 SendRRData 的 16B 前缀。

## 3. CipPath（owner：EIP-编解码核心）新增签名

```csharp
// Port Segment：1 字节头 = (port<<4)|linkAddress.Length（低半字节是 link 地址字节数，非保留 0）；
// port>0xF 时高半字节取 0xF 并追加扩展端口字节。段长奇数时尾部补 0x00 对齐到字；返回字节已字对齐。
// （低半字节含 link 长度是 CIP 规范口径，2026-12-11 据核心席发现更正原注释遗漏。）
public static byte[] PortSegment(int port, ReadOnlySpan<byte> linkAddress, ReadOnlySpan<byte> tail = default);
// 槽号路由便捷重载：背板 port=1，linkAddress = slot 单字节，后接逻辑/符号段 tail。
public static byte[] SlotPortSegment(int slot, ReadOnlySpan<byte> tail = default);
```

## 4. CipService / CipMessage（owner：EIP-编解码核心）新增签名

```csharp
public static class CipService
{
    public const byte MultipleService          = 0x0A;
    public const byte ReadModifyWrite           = 0x4E;
    public const byte GetInstanceAttributeList  = 0x55;
}

public readonly record struct EmbeddedReply(ushort Status, ReadOnlyMemory<byte> Data);

public static byte[] BuildMultipleService(IReadOnlyList<ReadOnlyMemory<byte>> embeddedRequests);
public static IReadOnlyList<EmbeddedReply> ParseMultipleServiceReply(ReadOnlyMemory<byte> replyData);

public static byte[] BuildReadTagFragmented(EipTarget target, int elements, uint byteOffset);
public static byte[] BuildWriteTagFragmented(EipTarget target, DataType type, uint byteOffset,
                                             ReadOnlySpan<byte> values, int elements);
public static byte[] BuildMaskedWrite(EipTarget target, DataType type,
                                      ReadOnlySpan<byte> andMask, ReadOnlySpan<byte> orMask);
public static byte[] BuildGetInstanceAttributeList(int classId, int instanceId, IReadOnlyList<ushort> attributeIds);
```

约定：MultipleService 内嵌请求各自完整（service+path+params）；响应逐内嵌项以 `UINT status` 起头，
`ParseMultipleServiceReply` 必须保留每个内嵌项的错误码（不能因首项失败丢掉其余结果）。

## 5. CipStructCodec / CipStructTemplateCache（owner：EIP-编解码进阶，新增文件）

```csharp
public readonly record struct CipStructMember(
    string Name, ushort RawType, int BitOffset, int BitLength, DataType DataType);

public sealed record CipStructTemplate(
    ushort Handle, string? TypeName, int MemberCount,
    int StructureSize, int TemplateSize,
    IReadOnlyList<CipStructMember> Members);

public static class CipStructCodec
{
    // Get_Attributes_All(0x6C) 响应：成员数/结构大小/模板大小/成员 8B 布局(info+rawType+offset)。
    public static CipStructTemplate ParseTemplate(ReadOnlySpan<byte> replyData, ushort handle);
    // 按成员偏移解 UDT；BOOL 位打包；STRING 0x0FCE(LEN4+DATA82)；填充按官方 StructureSize 对齐。
    public static ValueStruct Decode(ReadOnlySpan<byte> valueBytes, CipStructTemplate template);
    public static byte[] Encode(ValueStruct value, CipStructTemplate template);
}

public sealed class CipStructTemplateCache
{
    public bool TryGet(ushort handle, out CipStructTemplate template);
    public void Put(ushort handle, CipStructTemplate template);
    // 句柄三级解析：缓存匹配 → 实例号直取 → 符号树反查(CRC→实例号)；全失败抛明确 DriverException。
    public bool TryResolve(int instanceId, string tagName, ushort crc, out ushort handle);
    public void Clear();
}
```

## 6. CipSymbolBrowser / CipSymbolTree / CipIdentity（owner：EIP-编解码进阶，新增文件）

```csharp
public enum SymbolExternalAccess { None, ReadOnly, ReadWrite, Unknown }

public sealed record CipSymbolNode(
    string FullName, string Name, ushort InstanceId,
    ushort TypeCode, SymbolExternalAccess Access,
    IReadOnlyList<CipSymbolNode> Children, bool Loaded);

public sealed class CipSymbolTree
{
    public CipSymbolNode Root { get; }
    public bool TryFind(string fullName, out CipSymbolNode node);
    public void Add(CipSymbolNode node);
    public IReadOnlyList<CipSymbolNode> ChildrenOf(string fullName);
}

public static class CipSymbolBrowser
{
    // Symbol Object(0x6B) 的 Get_Instance_Attribute_List(0x55) 响应；属性集 {1,2,3,5,6,8,10}。
    public static IReadOnlyList<CipSymbolNode> ParseInstanceAttributeList(
        ushort classId, ReadOnlySpan<byte> replyData, CipSymbolTree tree);
    public static SymbolExternalAccess ParseExternalAccess(ushort raw);
}

public static class CipIdentity
{
    // 厂商/产品码友好名表；未知项回退 RSLinx 风格 ShortDescription。
    public static string ShortDescription(ushort vendorId, ushort productType, ushort productCode,
                                          ushort major, ushort minor);
}
```

## 7. AcdArchiveReader / AcdSymbolTree（owner：EIP-编解码进阶，新增文件）

```csharp
public sealed record AcdTagInfo(
    string Name, string DataType, IReadOnlyList<int> Dimensions, string? RawType, bool Hidden);

public sealed class AcdSymbolTree
{
    public IReadOnlyList<AcdTagInfo> Tags { get; }
    public bool TryFind(string name, out AcdTagInfo tag);
}

public static class AcdArchiveReader
{
    public static AcdSymbolTree Read(string path);
    public static AcdSymbolTree Read(Stream archive);
}
```

约定：.acd 三段（文本头 / 文件数据区 gzip `1F8B` / 尾部 528B 文件表）；`TagInfo.XML` 为 UTF-16，
递归展开 UDT/嵌套/数组/预定义类型/AB:模块/Hidden；数组维度只信 XML；权限取 `Comps.Dat` 的
RxTag `u16@48` 与 v20 `u16@0x21E`。离线树只用于类型/维度/权限，不伪造在线过程值。

## 8. Uic.Domain.ValueStruct（owner：EIP-值模型，新增 ValueStruct.cs）

```csharp
namespace Uic.Domain;

public sealed record ValueStruct
{
    public IReadOnlyDictionary<string, DataValue> Members { get; init; }
    public static ValueStruct Create(IEnumerable<KeyValuePair<string, DataValue>> members);
    public bool TryGet(string name, out DataValue value);
    public DataValue this[string name] { get; }
}
```

约定：只承载「成员名 → `DataValue`」映射，风格对齐现有 `DataValue/DataType`；不引入新标量类型，
不写第二份字节序；`CipStructCodec.Decode` 按本类型回填 UDT 成员。

---

## 9. 文件所有权表（一个文件一个 owner）

| 席位 | 独占文件 |
|---|---|
| EIP-总领 | 本笔记文件（只读基准） |
| EIP-文档基线 | `docs/superpowers/specs/2026-12-11-ethernet-ip-cip-completion.md`、`dotnet/docs/{protocol-status,configuration,architecture,implementation-notes,testing,requirements-traceability}.md`、`README.md` |
| EIP-编解码核心 | `EipConstants.cs`、`EipEncap.cs`、`CipPath.cs`、`CipMessage.cs`、`CipStatus.cs`、`EipAddress.cs`、`EipSymbolicParser.cs` |
| EIP-值模型 | `Uic.Domain/ValueStruct.cs`（新建） |
| EIP-编解码进阶 | `CipTypes.cs` + 新增 `CipStructCodec.cs`、`CipStructTemplateCache.cs`、`CipSymbolBrowser.cs`、`CipSymbolTree.cs`、`CipIdentity.cs`、`AcdArchiveReader.cs`、`AcdSymbolTree.cs` |
| EIP-驱动集成 | `EipCipBasics.cs`、`EipCipDaq.cs`、新增 `EipCipBrowser.cs` |
| EIP-仿真测试 | `EipSlaveHandler.cs`、`EipSlaveModel.cs`、`dotnet/tests/Uic.Tests/EipCip/` 下全部文件 |

## 10. 验收纪律

手算黄金帧逐字节断言 → 真 TCP/UDP 回环 → 扰动测试（改坏 → 只跑相关用例确认 FAIL → 还原）→ 基线重算；
构建与全量测试在本机（SDK `10.0.405`）实跑通过并写进交付说明，不得假称通过。
