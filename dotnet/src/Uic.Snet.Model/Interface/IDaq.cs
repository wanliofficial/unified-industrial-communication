using System.Collections.Concurrent;
using Serilog.Events;
using Snet.Model.data;
using Snet.Model.@enum;
using Snet.Model.@event;

namespace Snet.Model.@interface;

// IDaq 及其 15 个组件接口，签名逐字照 Snet 的 Snet.Model/interface/。
//
// 设计意图：把「一个大接口」拆成 15 个能力接口，驱动/网关可以只依赖自己
// 需要的能力（例如只读组件只认 IRead），测试也能针对单一能力打桩。
// IDaq 再把它们组合成「一个完整 DAQ 实例」，这样上层拿到 IDaq 就能用全部能力，
// 而具体实现（DaqAbstract<O,D>）只需按能力逐块落地。
//
// 所有同步方法都有对应 Async 变体，且异步统一收 CancellationToken——
// 驱动 I/O 是长耗时操作，取消能力必须从接口层就留出，不能等到实现时再补。

/// <summary>启动/上线。</summary>
public interface IOn
{
    OperateResult On();
    Task<OperateResult> OnAsync(CancellationToken token = default);
}

/// <summary>停止/下线。<paramref name="hardClose"/> 表示是否硬关闭底层连接。</summary>
public interface IOff
{
    OperateResult Off(bool hardClose = false);
    Task<OperateResult> OffAsync(bool hardClose = false, CancellationToken token = default);
}

/// <summary>批量读取一组地址。</summary>
public interface IRead
{
    OperateResult Read(Address address);
    Task<OperateResult> ReadAsync(Address address, CancellationToken token = default);
}

/// <summary>
/// 批量写入。三组重载对应「越用越细」的写入形态：
/// 裸值 / 值+编码 / 完整 WriteModel（含数据类型等）。
/// </summary>
public interface IWrite
{
    OperateResult Write(ConcurrentDictionary<string, object> values);
    Task<OperateResult> WriteAsync(ConcurrentDictionary<string, object> values, CancellationToken token = default);

    OperateResult Write(ConcurrentDictionary<string, (object value, EncodingType? encodingType)> values);
    Task<OperateResult> WriteAsync(ConcurrentDictionary<string, (object value, EncodingType? encodingType)> values, CancellationToken token = default);

    OperateResult Write(ConcurrentDictionary<string, WriteModel> values);
    Task<OperateResult> WriteAsync(ConcurrentDictionary<string, WriteModel> values, CancellationToken token = default);
}

/// <summary>
/// 订阅/退订。继承 <see cref="IEvent"/>：订阅的结果通过事件推回，
/// 所以「能订阅」天然意味着「能发事件」。
/// </summary>
public interface ISubscribe : IEvent
{
    OperateResult Subscribe(Address address);
    Task<OperateResult> SubscribeAsync(Address address, CancellationToken token = default);

    OperateResult UnSubscribe(Address address);
    Task<OperateResult> UnSubscribeAsync(Address address, CancellationToken token = default);
}

/// <summary>查询当前连接/运行状态。</summary>
public interface IStatus
{
    OperateResult GetStatus();
    Task<OperateResult> GetStatusAsync(CancellationToken token = default);
}

/// <summary>取底层对象（如原始 Socket/SerialPort），供高级场景绕过抽象层。</summary>
public interface IObject
{
    OperateResult GetBaseObject();
    Task<OperateResult> GetBaseObjectAsync(CancellationToken token = default);
}

/// <summary>
/// 运行时基础参数的管理：构造时传入的 Basics、重组后的参数、自动分配标识等。
/// </summary>
public interface IArgs
{
    OperateResult UpdateArgs<T>(T basics);
    Task<OperateResult> UpdateArgsAsync<T>(T basics, CancellationToken token = default);

    OperateResult UpdateArgs(string json);
    Task<OperateResult> UpdateArgsAsync(string json, CancellationToken token = default);

    OperateResult GetBasicsArgs();
    Task<OperateResult> GetBasicsArgsAsync(CancellationToken token = default);

    /// <summary><paramref name="getBasicsParam"/>: true=原始，false=重组后。</summary>
    OperateResult GetArgs(bool getBasicsParam = false);
    Task<OperateResult> GetArgsAsync(bool getBasicsParam = false, CancellationToken token = default);

    OperateResult GetAutoAllocatingArgs();
    Task<OperateResult> GetAutoAllocatingArgsAsync(CancellationToken token = default);

    OperateResult ExistsAutoAllocatingArgs();
    Task<OperateResult> ExistsAutoAllocatingArgsAsync(CancellationToken token = default);
}

/// <summary>创建/切换实例（泛型对象或 JSON）。</summary>
public interface IInstance
{
    OperateResult CreateInstance<T>(T param);
    Task<OperateResult> CreateInstanceAsync<T>(T param, CancellationToken token = default);

    OperateResult CreateInstance(string json);
    Task<OperateResult> CreateInstanceAsync(string json, CancellationToken token = default);
}

/// <summary>
/// 事件出口。三类结果（数据/信息/语言）各配同步与异步两种订阅方式：
/// 同步适合轻量回调，异步适合需要 await（入库、转发）的场景。
/// </summary>
public interface IEvent
{
    event EventHandler<EventDataResult> OnDataEvent;
    event EventHandlerAsync<EventDataResult> OnDataEventAsync;

    event EventHandler<EventInfoResult> OnInfoEvent;
    event EventHandlerAsync<EventInfoResult> OnInfoEventAsync;

    event EventHandler<EventLanguageResult> OnLanguageEvent;
    event EventHandlerAsync<EventLanguageResult> OnLanguageEventAsync;
}

/// <summary>日志行为配置。</summary>
public interface ILog
{
    OperateResult LogOperateSet(bool logOut = true, bool? consoleOut = null);
    Task<OperateResult> LogOperateSetAsync(bool logOut = true, bool? consoleOut = null, CancellationToken token = default);

    OperateResult LogOperateSet(bool logOut = true, bool? consoleOut = null,
        Action<object, LogEventLevel, string?, Exception?>? notice = null);
    Task<OperateResult> LogOperateSetAsync(bool logOut = true, bool? consoleOut = null,
        Action<object, LogEventLevel, string?, Exception?>? notice = null, CancellationToken token = default);

    OperateResult LogOperateSet(bool logOut = true, bool? consoleOut = null,
        Func<object, LogEventLevel, string?, Exception?, Task>? noticeAsync = null);
    Task<OperateResult> LogOperateSetAsync(bool logOut = true, bool? consoleOut = null,
        Func<object, LogEventLevel, string?, Exception?, Task>? noticeAsync = null, CancellationToken token = default);

    OperateResult LogOperateSet(LogModel logModel);
    Task<OperateResult> LogOperateSetAsync(LogModel logModel, CancellationToken token = default);

    OperateResult LogOperateGet();
    Task<OperateResult> LogOperateGetAsync(CancellationToken token = default);
}

/// <summary>内置 WebApi 服务的开关与状态。</summary>
public interface IWA
{
    OperateResult WAOn(WAModel wAModel);
    Task<OperateResult> WAOnAsync(WAModel wAModel, CancellationToken token = default);

    OperateResult WAOff();
    Task<OperateResult> WAOffAsync(CancellationToken token = default);

    OperateResult WAStatus();
    Task<OperateResult> WAStatusAsync(CancellationToken token = default);

    OperateResult WARequestExample();
    Task<OperateResult> WARequestExampleAsync(CancellationToken token = default);
}

/// <summary>
/// 多语言。注意这里返回的是原始类型（string?/LanguageType/bool），不是 OperateResult：
/// 语言查询是本地资源查找，不会失败，套一层结果信封只会增加调用噪音。
/// </summary>
public interface ILanguage
{
    LanguageModel LanguageOperate { get; set; }

    string? GetLanguageValue(string key, LanguageModel languageModel);
    Task<string?> GetLanguageValueAsync(string key, LanguageModel languageModel, CancellationToken token = default);

    LanguageType GetLanguage();
    Task<LanguageType> GetLanguageAsync(CancellationToken token = default);

    bool SetLanguage(LanguageType language);
    Task<bool> SetLanguageAsync(LanguageType language, CancellationToken token = default);
}

/// <summary>克隆当前实例（用于只读快照/多线程分片）。</summary>
public interface IClone
{
    OperateResult CloneThis();
    Task<OperateResult> CloneThisAsync(CancellationToken token = default);
}

/// <summary>
/// 地址自动组包/解包。Packer 把离散地址拼成一块连续报文；UnPacker 再把回包
/// 拆回逐点 AddressValue。这样驱动只需实现「一次大块读写」，不必关心点位布局。
/// </summary>
public interface IPacker
{
    OperateResult Packer(Address? address, string protocolTypeKey, int maxByteLength = 0, DataFormat format = DataFormat.ABCD);
    Task<OperateResult> PackerAsync(Address? address, string protocolTypeKey, int maxByteLength = 0, DataFormat format = DataFormat.ABCD, CancellationToken token = default);

    OperateResult UnPacker(AddressValue addressValue, bool isStringReverseByteWord = false);
    Task<OperateResult> UnPackerAsync(AddressValue addressValue, bool isStringReverseByteWord = false, CancellationToken token = default);

    OperateResult UnPacker(ConcurrentDictionary<string, AddressValue> pairs, bool isStringReverseByteWord = false);
    Task<OperateResult> UnPackerAsync(ConcurrentDictionary<string, AddressValue> pairs, bool isStringReverseByteWord = false, CancellationToken token = default);
}

/// <summary>
/// 完整 DAQ 实例：把 15 个能力接口组合起来。任何实现 IDaq 的类型即可被
/// 上层当作「一个能连、能读写、能订阅、能管日志/语言」的完整设备。
/// </summary>
public interface IDaq : IOn, IOff, IRead, IWrite, ISubscribe,
    IStatus, IEvent, IArgs, IInstance, ILog,
    IWA, IObject, ILanguage, IClone, IPacker, IDisposable, IAsyncDisposable
{
}