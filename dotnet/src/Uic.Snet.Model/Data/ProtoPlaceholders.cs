// protobuf-net 特性的占位定义。
//
// 子项目 0 不引入 protobuf-net（避免过早拉第三方依赖），但 AddressValueSimplify
// 需要 [ProtoContract]/[ProtoMember] 才能「一模一样」。这里在 ProtoBuf 命名空间
// 下提供最小同形特性；等「序列化」子项目真正引用 protobuf-net 时，
// 移除本文件并把 SNET_PROTOBUF 定义打开即可（届时这些特性来自官方包）。
#if !SNET_PROTOBUF
namespace ProtoBuf;

[AttributeUsage(AttributeTargets.Class | AttributeTargets.Struct)]
public sealed class ProtoContractAttribute : Attribute
{
}

[AttributeUsage(AttributeTargets.Property | AttributeTargets.Field)]
public sealed class ProtoMemberAttribute : Attribute
{
    public ProtoMemberAttribute(int tag) => Tag = tag;
    public int Tag { get; }
}
#endif