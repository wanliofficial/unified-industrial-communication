using System.Collections.Concurrent;
using System.Diagnostics;
using System.Reflection;
using System.Text.Json;
using Snet.Model.@enum;
using Snet.Model.@event;
using Snet.Model.@interface;
using Snet.Model.data;

namespace Snet.Core.extend;

/// <summary>
/// 所有操作组件（协议驱动 / 中间件）的基类：单例池 + 生命周期 + 事件 + 日志/语言/参数。
///
/// 为什么以「深度比较的配置」为键：调用方每次可能 new 一份相同的 Basics 传进来，
/// 如果按引用判等，同一个 PLC 会被开出多条连接。深比较保证「配置值相同 → 同一实例」。
///
/// 为什么硬上限 255：每个实例往往持有一条物理连接/线程/句柄，无上限的池会让
/// 一次配置错误耗尽进程资源；触顶时返回已登记实例而不是抛错，避免把「打开第 256 台」
/// 变成不可恢复的崩溃。
///
/// 静态字段位于封闭泛型 <c>CoreUnify&lt;O,D&gt;</c> 上，故每个具体 (O,D) 组合各自一池。
/// </summary>
public abstract class CoreUnify<O, D> : IArgs, IInstance, IEvent, ILog, ILanguage, IClone, IDisposable, IAsyncDisposable
    where O : class, new()
    where D : class, new()
{
    /// <summary>实例池：键为配置对象（深比较），值为单例操作对象。</summary>
    protected static readonly ConcurrentDictionary<D, O> objList = new();

    /// <summary>每个 (O,D) 组合最多登记的实例数。</summary>
    protected static readonly int maxInstanceCount = byte.MaxValue;

    /// <summary>
    /// 本进程里每个已触碰过的封闭泛型 <c>CoreUnify&lt;O,D&gt;</c> 的实例池清空委托，
    /// 登记在非泛型的 <see cref="CoreUnifyPoolSync.Clearers"/> 上。
    /// 运行时不变量是「一份配置一条会话、实例常驻」，所以生产不该清池；
    /// 但测试进程里多个 Host 会复用同一进程，单例池就成了跨用例的共享状态——
    /// 一个 Host 对 const 模式虚拟点写入的值，会漏进下一个读同一 DeviceId 的 Host。
    /// 用例因此在每个 Host 启动前调用 <see cref="DaqPool.ResetAll"/> 拿回全新实例。
    /// </summary>
    static CoreUnify()
    {
        lock (CoreUnifyPoolSync.Gate) CoreUnifyPoolSync.Clearers.Add(static () => objList.Clear());
    }

    /// <summary>串行化「查池-比较-创建-登记」，避免并发下开出重复实例。</summary>
    protected static readonly SemaphoreSlim sem = new(1, 1);

    protected virtual string CN => typeof(O).Name;
    protected virtual string CD => typeof(O).Name;

    private readonly object _eventLock = new();
    private EventHandler<EventDataResult>? _onDataEvent;
    private EventHandlerAsync<EventDataResult>? _onDataEventAsync;
    private EventHandler<EventInfoResult>? _onInfoEvent;
    private EventHandlerAsync<EventInfoResult>? _onInfoEventAsync;
    private EventHandler<EventLanguageResult>? _onLanguageEvent;
    private EventHandlerAsync<EventLanguageResult>? _onLanguageEventAsync;

    private D? _basicsArgs;
    private LogModel _logModel = new();
    private LanguageModel _languageOperate = new();
    private LanguageType _language = LanguageType.zh;

    // ── 单例池 ──────────────────────────────────────────────────────────

    /// <summary>按配置取（或创建并登记）单例。相同配置值返回同一引用。</summary>
    public static async Task<O> InstanceAsync(D? param = null, CancellationToken token = default)
    {
        param ??= new D();
        await sem.WaitAsync(token).ConfigureAwait(false);
        try
        {
            if (objList.TryGetValue(param, out var exist)) return exist;

            // 深比较：普通类默认按引用判等，这里补上「值相等即同一实例」的语义。
            foreach (var kvp in objList)
            {
                if (Comparer(kvp.Key, param))
                {
                    objList.TryAdd(param, kvp.Value);
                    return kvp.Value;
                }
            }

            // 触顶：返回任意已登记实例，绝不因「第 256 台」而崩溃。
            if (objList.Count >= maxInstanceCount)
            {
                foreach (var v in objList.Values) return v;
            }

            var inst = CreateViaReflection(param);
            objList.TryAdd(param, inst);
            return inst;
        }
        finally
        {
            sem.Release();
        }
    }

    /// <summary>同步便捷入口（不要在 UI 线程上调用会阻塞的驱动实现）。</summary>
    public static O Instance(D? param = null) => InstanceAsync(param).GetAwaiter().GetResult();

    /// <summary>
    /// 反射调用 <c>O(D)</c> 构造函数。之所以不把「创建」做成实例抽象方法：
    /// <see cref="InstanceAsync"/> 是静态的，静态上下文无法调用实例抽象成员。
    /// </summary>
    private static O CreateViaReflection(D param)
    {
        var ctor = typeof(O).GetConstructor(new[] { typeof(D) });
        if (ctor is not null) return (O)ctor.Invoke(new object?[] { param });
        return new O();
    }

    /// <summary>结构相等：逐公开属性按值比较，数组/集合按元素比较。</summary>
    protected static bool Comparer(D a, D b) => StructuralEqualityComparer.Equals(a, b);

    /// <summary>
    /// 从路径里取安全的文件名（去掉目录、统一分隔符）。
    /// 日志按调用方传入的 folder/name 建目录，未清洗的路径可能越权写到任意位置。
    /// </summary>
    public static string SafeFileName(string? path)
        => string.IsNullOrEmpty(path) ? "" : path.Replace('\\', '/').Split('/').Last();

    // ── IInstance ───────────────────────────────────────────────────────

    public OperateResult CreateInstance<T>(T param)
    {
        if (param is D d) return CreateInstanceCore(d);
        return OperateResult.CreateFailureResult($"参数类型 {typeof(T).Name} 不是 {typeof(D).Name}");
    }

    public Task<OperateResult> CreateInstanceAsync<T>(T param, CancellationToken token = default)
        => Task.FromResult(CreateInstance(param));

    public OperateResult CreateInstance(string json)
    {
        try
        {
            var d = JsonSerializer.Deserialize<D>(json, new JsonSerializerOptions { PropertyNameCaseInsensitive = true });
            if (d is null) return OperateResult.CreateFailureResult("JSON 反序列化为空");
            return CreateInstanceCore(d);
        }
        catch (Exception ex)
        {
            return OperateResult.CreateFailureResult($"JSON 反序列化失败: {ex.Message}");
        }
    }

    public Task<OperateResult> CreateInstanceAsync(string json, CancellationToken token = default)
        => Task.FromResult(CreateInstance(json));

    private static OperateResult CreateInstanceCore(D d)
    {
        var op = InstanceAsync(d).GetAwaiter().GetResult();
        return OperateResult.CreateSuccessResult("实例创建成功", op);
    }

    // ── IClone ──────────────────────────────────────────────────────────

    /// <summary>浅拷贝出一个独立对象：不入池，拥有自己的生命周期。</summary>
    public OperateResult CloneThis()
    {
        var clone = (O)MemberwiseClone();
        return OperateResult.CreateSuccessResult("克隆成功", clone);
    }

    public Task<OperateResult> CloneThisAsync(CancellationToken token = default)
        => Task.FromResult(CloneThis());

    // ── IArgs ───────────────────────────────────────────────────────────

    public OperateResult UpdateArgs<T>(T basics)
    {
        if (basics is not D d) return OperateResult.CreateFailureResult($"参数类型 {typeof(T).Name} 不是 {typeof(D).Name}");
        _basicsArgs = d;
        return OperateResult.CreateSuccessResult("基础参数已更新");
    }

    public Task<OperateResult> UpdateArgsAsync<T>(T basics, CancellationToken token = default)
        => Task.FromResult(UpdateArgs(basics));

    public OperateResult UpdateArgs(string json)
    {
        try
        {
            var d = JsonSerializer.Deserialize<D>(json, new JsonSerializerOptions { PropertyNameCaseInsensitive = true });
            if (d is null) return OperateResult.CreateFailureResult("JSON 反序列化为空");
            _basicsArgs = d;
            return OperateResult.CreateSuccessResult("基础参数已更新");
        }
        catch (Exception ex)
        {
            return OperateResult.CreateFailureResult($"JSON 反序列化失败: {ex.Message}");
        }
    }

    public Task<OperateResult> UpdateArgsAsync(string json, CancellationToken token = default)
        => Task.FromResult(UpdateArgs(json));

    public OperateResult GetBasicsArgs()
        => OperateResult.CreateSuccessResult("基础参数", _basicsArgs);

    public Task<OperateResult> GetBasicsArgsAsync(CancellationToken token = default)
        => Task.FromResult(GetBasicsArgs());

    public OperateResult GetArgs(bool getBasicsParam = false)
        => OperateResult.CreateSuccessResult(getBasicsParam ? "原始参数" : "重组参数", _basicsArgs);

    public Task<OperateResult> GetArgsAsync(bool getBasicsParam = false, CancellationToken token = default)
        => Task.FromResult(GetArgs(getBasicsParam));

    public OperateResult GetAutoAllocatingArgs()
        => OperateResult.CreateSuccessResult("自动分配参数");

    public Task<OperateResult> GetAutoAllocatingArgsAsync(CancellationToken token = default)
        => Task.FromResult(GetAutoAllocatingArgs());

    public OperateResult ExistsAutoAllocatingArgs()
        => OperateResult.CreateSuccessResult("是否存在自动分配参数", false);

    public Task<OperateResult> ExistsAutoAllocatingArgsAsync(CancellationToken token = default)
        => Task.FromResult(ExistsAutoAllocatingArgs());

    // ── ILog ────────────────────────────────────────────────────────────

    public OperateResult LogOperateSet(bool logOut = true, bool? consoleOut = null)
    {
        _logModel.Out = logOut;
        _logModel.ConsoleOut = consoleOut;
        return OperateResult.CreateSuccessResult("日志配置已应用");
    }

    public Task<OperateResult> LogOperateSetAsync(bool logOut = true, bool? consoleOut = null, CancellationToken token = default)
        => Task.FromResult(LogOperateSet(logOut, consoleOut));

    public OperateResult LogOperateSet(bool logOut = true, bool? consoleOut = null,
        Action<object, Serilog.Events.LogEventLevel, string?, Exception?>? notice = null)
    {
        var r = LogOperateSet(logOut, consoleOut);
        _logModel.Notice = notice;
        return r;
    }

    public Task<OperateResult> LogOperateSetAsync(bool logOut = true, bool? consoleOut = null,
        Action<object, Serilog.Events.LogEventLevel, string?, Exception?>? notice = null, CancellationToken token = default)
        => Task.FromResult(LogOperateSet(logOut, consoleOut, notice));

    public OperateResult LogOperateSet(bool logOut = true, bool? consoleOut = null,
        Func<object, Serilog.Events.LogEventLevel, string?, Exception?, Task>? noticeAsync = null)
    {
        var r = LogOperateSet(logOut, consoleOut);
        _logModel.NoticeAsync = noticeAsync;
        return r;
    }

    public Task<OperateResult> LogOperateSetAsync(bool logOut = true, bool? consoleOut = null,
        Func<object, Serilog.Events.LogEventLevel, string?, Exception?, Task>? noticeAsync = null, CancellationToken token = default)
        => Task.FromResult(LogOperateSet(logOut, consoleOut, noticeAsync));

    public OperateResult LogOperateSet(LogModel logModel)
    {
        _logModel = logModel;
        return OperateResult.CreateSuccessResult("日志配置已应用");
    }

    public Task<OperateResult> LogOperateSetAsync(LogModel logModel, CancellationToken token = default)
        => Task.FromResult(LogOperateSet(logModel));

    public OperateResult LogOperateGet()
        => OperateResult.CreateSuccessResult("当前日志配置", _logModel);

    public Task<OperateResult> LogOperateGetAsync(CancellationToken token = default)
        => Task.FromResult(LogOperateGet());

    // ── ILanguage ───────────────────────────────────────────────────────

    public LanguageModel LanguageOperate
    {
        get => _languageOperate;
        set => _languageOperate = value;
    }

    public string? GetLanguageValue(string key, LanguageModel languageModel)
        => string.IsNullOrEmpty(key) ? null : key;

    public Task<string?> GetLanguageValueAsync(string key, LanguageModel languageModel, CancellationToken token = default)
        => Task.FromResult(GetLanguageValue(key, languageModel));

    public LanguageType GetLanguage() => _language;

    public Task<LanguageType> GetLanguageAsync(CancellationToken token = default)
        => Task.FromResult(GetLanguage());

    public bool SetLanguage(LanguageType language)
    {
        _language = language;
        RaiseLanguage(LanguageChanged(language));
        return true;
    }

    public Task<bool> SetLanguageAsync(LanguageType language, CancellationToken token = default)
        => Task.FromResult(SetLanguage(language));

    // ── IEvent ──────────────────────────────────────────────────────────

    public event EventHandler<EventDataResult> OnDataEvent
    {
        add { lock (_eventLock) _onDataEvent += value; }
        remove { lock (_eventLock) _onDataEvent -= value; }
    }

    public event EventHandlerAsync<EventDataResult> OnDataEventAsync
    {
        add { lock (_eventLock) _onDataEventAsync += value; }
        remove { lock (_eventLock) _onDataEventAsync -= value; }
    }

    public event EventHandler<EventInfoResult> OnInfoEvent
    {
        add { lock (_eventLock) _onInfoEvent += value; }
        remove { lock (_eventLock) _onInfoEvent -= value; }
    }

    public event EventHandlerAsync<EventInfoResult> OnInfoEventAsync
    {
        add { lock (_eventLock) _onInfoEventAsync += value; }
        remove { lock (_eventLock) _onInfoEventAsync -= value; }
    }

    public event EventHandler<EventLanguageResult> OnLanguageEvent
    {
        add { lock (_eventLock) _onLanguageEvent += value; }
        remove { lock (_eventLock) _onLanguageEvent -= value; }
    }

    public event EventHandlerAsync<EventLanguageResult> OnLanguageEventAsync
    {
        add { lock (_eventLock) _onLanguageEventAsync += value; }
        remove { lock (_eventLock) _onLanguageEventAsync -= value; }
    }

    protected virtual EventLanguageResult LanguageChanged(LanguageType language)
        => EventLanguageResult.CreateSuccessResult("语言已切换", language);

    /// <summary>供子类发布数据事件（同步订阅者）。</summary>
    protected void RaiseData(EventDataResult result)
    {
        EventHandler<EventDataResult>? h;
        lock (_eventLock) h = _onDataEvent;
        h?.Invoke(this, result);
    }

    /// <summary>供子类发布数据事件（异步订阅者，逐个 await）。</summary>
    protected async Task RaiseDataAsync(EventDataResult result)
    {
        EventHandlerAsync<EventDataResult>? h;
        lock (_eventLock) h = _onDataEventAsync;
        if (h is null) return;
        foreach (var d in h.GetInvocationList())
            await ((EventHandlerAsync<EventDataResult>)d)(this, result).ConfigureAwait(false);
    }

    /// <summary>供子类发布信息事件。</summary>
    protected void RaiseInfo(EventInfoResult result)
    {
        EventHandler<EventInfoResult>? h;
        lock (_eventLock) h = _onInfoEvent;
        h?.Invoke(this, result);
    }

    /// <summary>供子类发布语言事件。</summary>
    protected void RaiseLanguage(EventLanguageResult result)
    {
        EventHandler<EventLanguageResult>? h;
        lock (_eventLock) h = _onLanguageEvent;
        h?.Invoke(this, result);
    }

    // ── 计时 ────────────────────────────────────────────────────────────

    /// <summary>开始计时；结果填进 OperateResult.RunTime。</summary>
    protected static Stopwatch BegOperate() => Stopwatch.StartNew();

    /// <summary>结束计时，返回毫秒。</summary>
    protected static int EndOperate(Stopwatch sw) => (int)sw.ElapsedMilliseconds;

    // ── 释放 ────────────────────────────────────────────────────────────

    /// <summary>按身份从池中移除本实例（同配置的其它实例不受影响）。</summary>
    public void Dispose()
    {
        foreach (var kvp in objList)
        {
            if (ReferenceEquals(kvp.Value, this)) objList.TryRemove(kvp.Key, out _);
        }
        GC.SuppressFinalize(this);
    }

    public ValueTask DisposeAsync()
    {
        Dispose();
        return ValueTask.CompletedTask;
    }
}

/// <summary>
/// 测试隔离钩子：清空进程内所有 <c>CoreUnify</c> 封闭泛型的实例池。
///
/// 运行时不变量是「一份配置一条会话、实例常驻」，生产路径从不清池。
/// 但测试进程承载多个 <c>Host</c>，单例池按 <c>VirtualBasics</c> 深比较键复用实例，
/// 而 <c>VirtualBasics</c> 不含点位布局与写入态——于是一个 Host 对 const 模式虚拟点的写入
/// 会漏进下一个读同一 DeviceId 的 Host。每个用例在 Host 启动前调用本方法，拿回全新实例。
///
/// 仅测试装配使用；<c>Uic.Snet.Core</c> 通过 <c>InternalsVisibleTo</c> 暴露给测试程序集。
/// </summary>
public static class DaqPool
{
    /// <summary>清空所有协议驱动的实例池。测试在每个 Host 启动前调用。</summary>
    internal static void ResetAll()
    {
        // 持同一把锁清空：静态构造登记也要这把锁，保证遍历期间列表不被并发修改。
        lock (CoreUnifyPoolSync.Gate)
        {
            foreach (var clear in CoreUnifyPoolSync.Clearers) clear();
        }
    }
}

/// <summary>池清空委托的进程级注册表（非泛型，跨封闭泛型统一）。</summary>
internal static class CoreUnifyPoolSync
{
    public static readonly object Gate = new();
    public static readonly List<Action> Clearers = new();
}

/// <summary>
/// 结构相等：逐公开属性按值比较。0 阶段只覆盖「标量 + 数组/集合 + 嵌套对象」，
/// 足以支撑配置模型（Basics）的比较；后续可用 Snet.Utility 的完整比较框架替换。
/// </summary>
internal static class StructuralEqualityComparer
{
    public static bool Equals<T>(T a, T b) => EqualsDynamic(a, b);

    private static bool EqualsDynamic(object? a, object? b)
    {
        if (ReferenceEquals(a, b)) return true;
        if (a is null || b is null) return false;

        var ta = a.GetType();
        var tb = b.GetType();
        if (ta != tb) return false;

        if (ta.IsPrimitive || ta.IsEnum || a is string || a is decimal || a is DateTime)
            return a.Equals(b);

        if (a is System.Collections.IEnumerable ea && b is System.Collections.IEnumerable eb)
        {
            var ia = ea.GetEnumerator();
            var ib = eb.GetEnumerator();
            while (true)
            {
                var ma = ia.MoveNext();
                var mb = ib.MoveNext();
                if (ma != mb) return false;
                if (!ma) return true;
                if (!EqualsDynamic(ia.Current, ib.Current)) return false;
            }
        }

        foreach (var p in ta.GetProperties(BindingFlags.Public | BindingFlags.Instance))
        {
            if (p.GetIndexParameters().Length > 0 || !p.CanRead) continue;
            if (!EqualsDynamic(p.GetValue(a), p.GetValue(b))) return false;
        }
        return true;
    }
}