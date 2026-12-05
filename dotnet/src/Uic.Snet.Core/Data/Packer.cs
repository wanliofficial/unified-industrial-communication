using System.Collections.Concurrent;
using Snet.Model.@enum;
using Snet.Model.@interface;
using Snet.Model.data;

namespace Snet.Core.data;

/// <summary>
/// 地址组包/解包处理器（每个驱动类型一名单例）。
///
/// 子项目 0 只落「可被 DaqAbstract 持有并委托」的骨架；真正的按协议拼包
/// 在子项目 1 的 Packer 子项目里实现。这里保持透传语义：
/// 不支持协议时原样返回地址，解包结果保留原点的地址名。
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
        return OperateResult.CreateSuccessResult("UnPacker 骨架：透传点集", pairs);
    }

    public Task<OperateResult> UnPackerAsync(ConcurrentDictionary<string, AddressValue> pairs,
        bool isStringReverseByteWord = false, CancellationToken token = default)
        => Task.FromResult(UnPacker(pairs, isStringReverseByteWord));
}

/// <summary>字节序/位处理处理器（每个驱动类型一名单例）。子项目 0 仅作占位。</summary>
public class BytesHandler
{
    private static readonly ConcurrentDictionary<string, BytesHandler> _instances = new();

    public static BytesHandler Instance(string name)
        => _instances.GetOrAdd(name, _ => new BytesHandler());
}