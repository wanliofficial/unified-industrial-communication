using System.Collections.Concurrent;
using Snet.Model.@enum;
using Snet.Model.@interface;
using Snet.Model.data;

namespace Snet.Core.handler;

/// <summary>
/// 地址组包/解包处理器（每个驱动类型一名单例）。
///
/// 子项目 0 只落「可被 DaqAbstract 持有并委托」的骨架；真正的按协议拼包
/// 在后续 Packer 子项目里实现。这里保持可预期的透传语义：
/// 不支持协议时原样返回地址，解包结果按 AddressName 重建字典，
/// 避免把上游的临时键（如 k1/k2）漏给下游造成地址错位。
/// </summary>
public class PackerHandler : IPacker
{
    private static readonly ConcurrentDictionary<string, PackerHandler> _instances = new();

    /// <summary>按驱动类型名取单例；同名只创建一次。</summary>
    public static PackerHandler Instance(string name)
        => _instances.GetOrAdd(name, _ => new PackerHandler());

    public OperateResult Packer(Address? address, string protocolTypeKey, int maxByteLength = 0, DataFormat format = DataFormat.ABCD)
        => OperateResult.CreateSuccessResult("Packer 骨架：透传地址", address);

    public Task<OperateResult> PackerAsync(Address? address, string protocolTypeKey, int maxByteLength = 0,
        DataFormat format = DataFormat.ABCD, CancellationToken token = default)
        => Task.FromResult(Packer(address, protocolTypeKey, maxByteLength, format));

    public OperateResult UnPacker(AddressValue addressValue, bool isStringReverseByteWord = false)
    {
        if (addressValue is null) return OperateResult.CreateFailureResult("待解包点位为空");
        return OperateResult.CreateSuccessResult("UnPacker 骨架：透传点位", addressValue);
    }

    public Task<OperateResult> UnPackerAsync(AddressValue addressValue, bool isStringReverseByteWord = false,
        CancellationToken token = default)
        => Task.FromResult(UnPacker(addressValue, isStringReverseByteWord));

    public OperateResult UnPacker(ConcurrentDictionary<string, AddressValue> pairs, bool isStringReverseByteWord = false)
    {
        if (pairs is null || pairs.IsEmpty) return OperateResult.CreateFailureResult("待解包点集为空");

        // 以 AddressName 为键重建：AddressName 才是配置侧稳定键，上游遍历键不可依赖。
        // AddressName 缺省时退回原键，保证不丢点。
        var result = new ConcurrentDictionary<string, AddressValue>(StringComparer.Ordinal);
        foreach (var kvp in pairs)
        {
            var name = string.IsNullOrEmpty(kvp.Value.AddressName) ? kvp.Key : kvp.Value.AddressName!;
            result[name] = kvp.Value;
        }
        return OperateResult.CreateSuccessResult("UnPacker 骨架：按地址名重建", result);
    }

    public Task<OperateResult> UnPackerAsync(ConcurrentDictionary<string, AddressValue> pairs,
        bool isStringReverseByteWord = false, CancellationToken token = default)
        => Task.FromResult(UnPacker(pairs, isStringReverseByteWord));
}

/// <summary>
/// 字节解析处理器（每个驱动类型一名单例）。
/// 子项目 0 只落签名骨架；把 byte[] 按 BytesModel 解成结构化值在后续子项目实现。
/// </summary>
public class BytesHandler
{
    private static readonly ConcurrentDictionary<string, BytesHandler> _instances = new();

    public static BytesHandler Instance(string name)
        => _instances.GetOrAdd(name, _ => new BytesHandler());

    public OperateResult Transform(AddressValue addressValue, bool isStringReverseByteWord = false)
        => OperateResult.CreateSuccessResult("BytesHandler 骨架：透传点", addressValue);

    public Task<OperateResult> TransformAsync(AddressValue addressValue, bool isStringReverseByteWord = false,
        CancellationToken token = default)
        => Task.FromResult(Transform(addressValue, isStringReverseByteWord));

    public OperateResult Transform(byte[] bytes, DateTime time, IEnumerable<BytesModel> transformParams,
        bool isStringReverseByteWord = false)
        => OperateResult.CreateSuccessResult("BytesHandler 骨架：批解析未实现", bytes);

    public Task<OperateResult> TransformAsync(byte[] bytes, DateTime time, IEnumerable<BytesModel> transformParams,
        bool isStringReverseByteWord = false, CancellationToken token = default)
        => Task.FromResult(Transform(bytes, time, transformParams, isStringReverseByteWord));
}