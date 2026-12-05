using System.Collections.Concurrent;
using Snet.Core.data;
using Snet.Core.extend;
using Snet.Core.handler;
using Snet.Model.@enum;
using Snet.Model.@interface;
using Snet.Model.data;

namespace Snet.Core;

/// <summary>
/// 协议驱动的抽象基类：把 IDaq 压成 8 个必须由驱动实现的异步动作，
/// 其余同步包装、便捷写重载、组包派发都在这里统一实现。
///
/// 为什么只要求 8 个异步方法：驱动的差异全在「怎么连、怎么收发一帧」，
/// 而「同步等异步、三种写入形态归一、把组包委托给处理器」是各驱动完全相同的
/// 样板代码。把这些放在基类，驱动作者少写错一次，行为就自动一致。
///
/// 静态构造注册 CodePages：GB2312 等代码页在 .NET Core 上不注册就不可用，
/// 而这一步极容易被每个驱动遗漏，故在基类一次性兜底。
/// </summary>
public abstract class DaqAbstract<O, D> : CoreUnify<O, D>, IDaq
    where O : class, new()
    where D : class, new()
{
    static DaqAbstract() => EncodingHelper.Register();

    /// <summary>本驱动类型的组包处理器（按类型名单例）。</summary>
    protected readonly PackerHandler packerHandler;

    /// <summary>本驱动类型的字节处理器（按类型名单例）。</summary>
    protected readonly BytesHandler bytesHandler;

    protected DaqAbstract()
    {
        packerHandler = PackerHandler.Instance(typeof(O).Name);
        bytesHandler = BytesHandler.Instance(typeof(O).Name);
    }

    // ── 8 个驱动必须实现的异步动作 ──────────────────────────────────────

    public abstract Task<OperateResult> OnAsync(CancellationToken token = default);

    public abstract Task<OperateResult> OffAsync(bool hardClose = false, CancellationToken token = default);

    public abstract Task<OperateResult> ReadAsync(Address address, CancellationToken token = default);

    /// <summary>主写入重载：(值, 可选编码)。其余两个重载最终都归一到它。</summary>
    public abstract Task<OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, EncodingType? encodingType)> values,
        CancellationToken token = default);

    public abstract Task<OperateResult> SubscribeAsync(Address address, CancellationToken token = default);

    public abstract Task<OperateResult> UnSubscribeAsync(Address address, CancellationToken token = default);

    public abstract Task<OperateResult> GetStatusAsync(CancellationToken token = default);

    public abstract Task<OperateResult> GetBaseObjectAsync(CancellationToken token = default);

    // ── IWrite 便捷重载 ─────────────────────────────────────────────────

    /// <summary>裸值写入：不指定编码，按 ANSI 交给主重载。</summary>
    public virtual async Task<OperateResult> WriteAsync(
        ConcurrentDictionary<string, object> values, CancellationToken token = default)
    {
        var converted = new ConcurrentDictionary<string, (object value, EncodingType? encodingType)>();
        foreach (var kvp in values) converted[kvp.Key] = (kvp.Value, EncodingType.ANSI);
        return await WriteAsync(converted, token).ConfigureAwait(false);
    }

    /// <summary>
    /// WriteModel 写入：按声明类型把值归一后再委托主重载。
    /// 关键：转换失败必须返回「失败结果」，不能让异常穿过抽象层——
    /// 上层拿到的应是「这次写失败、原因是什么」，而不是一个未处理异常。
    /// </summary>
    public virtual async Task<OperateResult> WriteAsync(
        ConcurrentDictionary<string, WriteModel> values, CancellationToken token = default)
    {
        var converted = new ConcurrentDictionary<string, (object value, EncodingType? encodingType)>();
        foreach (var kvp in values)
        {
            try
            {
                var v = ConvertValue(kvp.Value.Value, kvp.Value.AddressDataType);
                converted[kvp.Key] = (v!, kvp.Value.EncodingType);
            }
            catch (Exception ex)
            {
                return OperateResult.CreateFailureResult($"{kvp.Key} 地址数据类型转换异常:{ex.Message}");
            }
        }
        return await WriteAsync(converted, token).ConfigureAwait(false);
    }

    private static object? ConvertValue(object? value, DataType type)
    {
        if (value is null) return null;
        // 先落回字符串再按目标类型解析：这样字符串/数值/日期都能归一，
        // 且类型不匹配时由 ByteConverter 抛出可捕获的异常。
        var s = ByteConverter.ConvertBack(value, type);
        return ByteConverter.ConvertString(s, type);
    }

    // ── IOn / IOff / IRead / IStatus / IObject 同步包装 ─────────────────

    public OperateResult On() => OnAsync().GetAwaiter().GetResult();

    public OperateResult Off(bool hardClose = false) => OffAsync(hardClose).GetAwaiter().GetResult();

    public OperateResult Read(Address address) => ReadAsync(address).GetAwaiter().GetResult();

    public OperateResult Write(ConcurrentDictionary<string, object> values)
        => WriteAsync(values).GetAwaiter().GetResult();

    public OperateResult Write(ConcurrentDictionary<string, (object value, EncodingType? encodingType)> values)
        => WriteAsync(values).GetAwaiter().GetResult();

    public OperateResult Write(ConcurrentDictionary<string, WriteModel> values)
        => WriteAsync(values).GetAwaiter().GetResult();

    public OperateResult Subscribe(Address address) => SubscribeAsync(address).GetAwaiter().GetResult();

    public OperateResult UnSubscribe(Address address) => UnSubscribeAsync(address).GetAwaiter().GetResult();

    public OperateResult GetStatus() => GetStatusAsync().GetAwaiter().GetResult();

    public OperateResult GetBaseObject() => GetBaseObjectAsync().GetAwaiter().GetResult();

    // ── IPacker 委托 ────────────────────────────────────────────────────

    public OperateResult Packer(Address? address, string protocolTypeKey, int maxByteLength = 0, DataFormat format = DataFormat.ABCD)
        => packerHandler.Packer(address, protocolTypeKey, maxByteLength, format);

    public Task<OperateResult> PackerAsync(Address? address, string protocolTypeKey, int maxByteLength = 0,
        DataFormat format = DataFormat.ABCD, CancellationToken token = default)
        => packerHandler.PackerAsync(address, protocolTypeKey, maxByteLength, format, token);

    public OperateResult UnPacker(AddressValue addressValue, bool isStringReverseByteWord = false)
        => packerHandler.UnPacker(addressValue, isStringReverseByteWord);

    public Task<OperateResult> UnPackerAsync(AddressValue addressValue, bool isStringReverseByteWord = false,
        CancellationToken token = default)
        => packerHandler.UnPackerAsync(addressValue, isStringReverseByteWord, token);

    public OperateResult UnPacker(ConcurrentDictionary<string, AddressValue> pairs, bool isStringReverseByteWord = false)
        => packerHandler.UnPacker(pairs, isStringReverseByteWord);

    public Task<OperateResult> UnPackerAsync(ConcurrentDictionary<string, AddressValue> pairs,
        bool isStringReverseByteWord = false, CancellationToken token = default)
        => packerHandler.UnPackerAsync(pairs, isStringReverseByteWord, token);

    // ── IWA 桩（子项目 0） ──────────────────────────────────────────────

    public virtual OperateResult WAOn(WAModel wAModel)
        => OperateResult.CreateFailureResult("WebApi 未实现（子项目 0 桩）");

    public virtual Task<OperateResult> WAOnAsync(WAModel wAModel, CancellationToken token = default)
        => Task.FromResult(WAOn(wAModel));

    public virtual OperateResult WAOff() => OperateResult.CreateSuccessResult("WebApi 未启动");

    public virtual Task<OperateResult> WAOffAsync(CancellationToken token = default)
        => Task.FromResult(WAOff());

    public virtual OperateResult WAStatus() => OperateResult.CreateSuccessResult("WebApi 状态", false);

    public virtual Task<OperateResult> WAStatusAsync(CancellationToken token = default)
        => Task.FromResult(WAStatus());

    public virtual OperateResult WARequestExample() => OperateResult.CreateSuccessResult("WebApi 示例");

    public virtual Task<OperateResult> WARequestExampleAsync(CancellationToken token = default)
        => Task.FromResult(WARequestExample());
}