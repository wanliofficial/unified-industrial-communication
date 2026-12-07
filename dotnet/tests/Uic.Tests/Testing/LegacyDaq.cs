using System.Collections.Concurrent;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Logging.Abstractions;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using SnetEvent = Snet.Model.@event;
using SnetInterface = Snet.Model.@interface;
using Uic.Domain;
using Uic.Engine;

namespace Uic.Driver;

/// <summary>
/// 把 <see cref="IConn"/> 适配成 <see cref="SnetInterface.IDaq"/>。只实现引擎真正会走到的
/// 几段（On/Off/Read/Write/Status）；其余 15 接口方法留空实现。
/// </summary>
internal sealed class LegacyDaq : SnetInterface.IDaq
{
    private readonly IDriver _driver;
    private readonly Channel _channel;
    private readonly Device _device;
    private readonly ILogger _log = NullLogger.Instance;
    private IConn? _conn;
    private int _disposed;

    public LegacyDaq(IDriver driver, Channel channel, Device device)
    {
        _driver = driver;
        _channel = channel;
        _device = device;
    }

    private IConn Conn => _conn ??= _driver.Open(new OpenContext(
        _channel, _device, _log, new NullMetrics(), null, TimeProvider.System));

    public async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await Conn.ProbeAsync(token).ConfigureAwait(false);
            return SnetData.OperateResult.CreateSuccessResult("on");
        }
        catch (Exception ex)
        {
            await OffAsync(true, token).ConfigureAwait(false);
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    public SnetData.OperateResult On() => OnAsync().GetAwaiter().GetResult();

    public async Task<SnetData.OperateResult> OffAsync(bool hardClose = false, CancellationToken token = default)
    {
        if (_conn is { } conn)
        {
            _conn = null;
            try { await conn.DisposeAsync().ConfigureAwait(false); }
            catch { /* 关闭期异常忽略 */ }
        }

        return SnetData.OperateResult.CreateSuccessResult("off");
    }

    public SnetData.OperateResult Off(bool hardClose = false) => OffAsync(hardClose).GetAwaiter().GetResult();

    public async Task<SnetData.OperateResult> ReadAsync(SnetData.Address address, CancellationToken token = default)
    {
        var points = Collect(address);
        if (points.Count == 0)
            return SnetData.OperateResult.CreateFailureResult("no points");

        try
        {
            var samples = await Conn.ReadAsync(points, token)
                .ConfigureAwait(false);

            // 回包必须按 AddressName 键（DaqSession 用它逐点取结果），
            // 而驱动的 RawSample 用 PointId 标识。这里把 Id 映射回同一批点位视图的 AddressName，
            // 否则每个点位都查不到回包、整台设备被误判为读失败。
            var byId = new Dictionary<string, PointRef>(points.Count, StringComparer.Ordinal);
            foreach (var p in points) byId[p.Id] = p;

            var data = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
            foreach (var sample in samples)
            {
                var addressName = byId.TryGetValue(sample.PointId, out var p) ? p.AddressName : sample.PointId;
                data[addressName] = new SnetData.AddressValue(
                    ToQuality(sample.Quality), sample.Value, null, sample.Error)
                {
                    AddressName = addressName,
                    Time = sample.DeviceTime?.UtcDateTime ?? default,
                };
            }

            return SnetData.OperateResult.CreateSuccessResult("read", data);
        }
        catch (Exception ex)
        {
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    public SnetData.OperateResult Read(SnetData.Address address) => ReadAsync(address).GetAwaiter().GetResult();

    public async Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
        CancellationToken token = default)
    {
        var commands = new List<WriteCommand>(values.Count);
        foreach (var (_, value) in values)
        {
            if (value.value is PointWrite write)
                commands.Add(new WriteCommand(write.Point, AsDataValue(write.Value, write.Point.DataType)));
        }

        try
        {
            var results = await Conn.WriteAsync(commands, token).ConfigureAwait(false);

            // 写入回包同样按 AddressName 键（DaqSession 用 cmd.Point.AddressName 逐点取结果）；
            // 驱动的 WriteResult 用 PointId 标识，这里映射回同一批命令的 AddressName。
            var byId = new Dictionary<string, string>(commands.Count, StringComparer.Ordinal);
            foreach (var c in commands) byId[c.Point.Id] = c.Point.AddressName;

            var data = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
            foreach (var result in results)
            {
                var addressName = byId.TryGetValue(result.PointId, out var n) ? n : result.PointId;
                data[addressName] = new SnetData.AddressValue(
                    result.Ok ? SnetEnum.QualityType.Normal : SnetEnum.QualityType.Exception,
                    null, null, result.Error)
                {
                    AddressName = addressName,
                };
            }

            return SnetData.OperateResult.CreateSuccessResult("write", data);
        }
        catch (Exception ex)
        {
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    public Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, object> values, CancellationToken token = default)
    {
        var converted = new ConcurrentDictionary<string, (object, SnetEnum.EncodingType?)>(
            StringComparer.Ordinal);
        foreach (var kvp in values) converted[kvp.Key] = (kvp.Value, null);
        return WriteAsync(converted, token);
    }

    public Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, SnetData.WriteModel> values, CancellationToken token = default)
    {
        var converted = new ConcurrentDictionary<string, (object, SnetEnum.EncodingType?)>(
            StringComparer.Ordinal);
        foreach (var kvp in values) converted[kvp.Key] = (kvp.Value.Value, null);
        return WriteAsync(converted, token);
    }

    public SnetData.OperateResult Write(ConcurrentDictionary<string, object> values)
        => WriteAsync(values).GetAwaiter().GetResult();
    public SnetData.OperateResult Write(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values)
        => WriteAsync(values).GetAwaiter().GetResult();
    public SnetData.OperateResult Write(ConcurrentDictionary<string, SnetData.WriteModel> values)
        => WriteAsync(values).GetAwaiter().GetResult();

    public Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("status"));

    public SnetData.OperateResult GetStatus() => GetStatusAsync().GetAwaiter().GetResult();

    public Task<SnetData.OperateResult> SubscribeAsync(SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("subscribe is not supported by the legacy shim"));
    public SnetData.OperateResult Subscribe(SnetData.Address address)
        => SnetData.OperateResult.CreateFailureResult("subscribe is not supported by the legacy shim");
    public Task<SnetData.OperateResult> UnSubscribeAsync(SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("unsubscribe"));
    public SnetData.OperateResult UnSubscribe(SnetData.Address address)
        => SnetData.OperateResult.CreateSuccessResult("unsubscribe");

    // ── 其余能力接口的占位实现 ──────────────────────────────────────────

    public event EventHandler<SnetData.EventDataResult>? OnDataEvent { add { } remove { } }
    public event SnetEvent.EventHandlerAsync<SnetData.EventDataResult>? OnDataEventAsync { add { } remove { } }
    public event EventHandler<SnetData.EventInfoResult>? OnInfoEvent { add { } remove { } }
    public event SnetEvent.EventHandlerAsync<SnetData.EventInfoResult>? OnInfoEventAsync { add { } remove { } }
    public event EventHandler<SnetData.EventLanguageResult>? OnLanguageEvent { add { } remove { } }
    public event SnetEvent.EventHandlerAsync<SnetData.EventLanguageResult>? OnLanguageEventAsync { add { } remove { } }

    public Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("object", this));
    public SnetData.OperateResult GetBaseObject() => GetBaseObjectAsync().GetAwaiter().GetResult();

    public Task<SnetData.OperateResult> UpdateArgsAsync<T>(T basics, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("args"));
    public SnetData.OperateResult UpdateArgs<T>(T basics) => SnetData.OperateResult.CreateSuccessResult("args");
    public Task<SnetData.OperateResult> UpdateArgsAsync(string json, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("args"));
    public SnetData.OperateResult UpdateArgs(string json) => SnetData.OperateResult.CreateSuccessResult("args");
    public Task<SnetData.OperateResult> GetBasicsArgsAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("args"));
    public SnetData.OperateResult GetBasicsArgs() => SnetData.OperateResult.CreateSuccessResult("args");
    public Task<SnetData.OperateResult> GetArgsAsync(bool getBasicsParam = false, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("args"));
    public SnetData.OperateResult GetArgs(bool getBasicsParam = false) => SnetData.OperateResult.CreateSuccessResult("args");
    public Task<SnetData.OperateResult> GetAutoAllocatingArgsAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("args"));
    public SnetData.OperateResult GetAutoAllocatingArgs() => SnetData.OperateResult.CreateSuccessResult("args");
    public Task<SnetData.OperateResult> ExistsAutoAllocatingArgsAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("args"));
    public SnetData.OperateResult ExistsAutoAllocatingArgs() => SnetData.OperateResult.CreateSuccessResult("args");

    public Task<SnetData.OperateResult> CreateInstanceAsync<T>(T param, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("instance"));
    public SnetData.OperateResult CreateInstance<T>(T param) => SnetData.OperateResult.CreateSuccessResult("instance");
    public Task<SnetData.OperateResult> CreateInstanceAsync(string json, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("instance"));
    public SnetData.OperateResult CreateInstance(string json) => SnetData.OperateResult.CreateSuccessResult("instance");

    public Task<SnetData.OperateResult> LogOperateSetAsync(bool logOut = true, bool? consoleOut = null, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("log"));
    public SnetData.OperateResult LogOperateSet(bool logOut = true, bool? consoleOut = null)
        => SnetData.OperateResult.CreateSuccessResult("log");
    public Task<SnetData.OperateResult> LogOperateSetAsync(bool logOut = true, bool? consoleOut = null,
        Action<object, Serilog.Events.LogEventLevel, string?, Exception?>? notice = null, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("log"));
    public SnetData.OperateResult LogOperateSet(bool logOut = true, bool? consoleOut = null,
        Action<object, Serilog.Events.LogEventLevel, string?, Exception?>? notice = null)
        => SnetData.OperateResult.CreateSuccessResult("log");
    public Task<SnetData.OperateResult> LogOperateSetAsync(bool logOut = true, bool? consoleOut = null,
        Func<object, Serilog.Events.LogEventLevel, string?, Exception?, Task>? noticeAsync = null, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("log"));
    public SnetData.OperateResult LogOperateSet(bool logOut = true, bool? consoleOut = null,
        Func<object, Serilog.Events.LogEventLevel, string?, Exception?, Task>? noticeAsync = null)
        => SnetData.OperateResult.CreateSuccessResult("log");
    public Task<SnetData.OperateResult> LogOperateSetAsync(SnetData.LogModel logModel, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("log"));
    public SnetData.OperateResult LogOperateSet(SnetData.LogModel logModel) => SnetData.OperateResult.CreateSuccessResult("log");
    public Task<SnetData.OperateResult> LogOperateGetAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("log"));
    public SnetData.OperateResult LogOperateGet() => SnetData.OperateResult.CreateSuccessResult("log");

    public Task<SnetData.OperateResult> WAOnAsync(SnetData.WAModel wAModel, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("no web api"));
    public SnetData.OperateResult WAOn(SnetData.WAModel wAModel) => SnetData.OperateResult.CreateFailureResult("no web api");
    public Task<SnetData.OperateResult> WAOffAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("web api"));
    public SnetData.OperateResult WAOff() => SnetData.OperateResult.CreateSuccessResult("web api");
    public Task<SnetData.OperateResult> WAStatusAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("web api"));
    public SnetData.OperateResult WAStatus() => SnetData.OperateResult.CreateSuccessResult("web api");
    public Task<SnetData.OperateResult> WARequestExampleAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("web api"));
    public SnetData.OperateResult WARequestExample() => SnetData.OperateResult.CreateSuccessResult("web api");

    public SnetData.LanguageModel LanguageOperate { get; set; } = new();
    public string? GetLanguageValue(string key, SnetData.LanguageModel languageModel) => null;
    public Task<string?> GetLanguageValueAsync(string key, SnetData.LanguageModel languageModel, CancellationToken token = default)
        => Task.FromResult<string?>(null);
    public SnetEnum.LanguageType GetLanguage() => SnetEnum.LanguageType.zh;
    public Task<SnetEnum.LanguageType> GetLanguageAsync(CancellationToken token = default) => Task.FromResult(SnetEnum.LanguageType.zh);
    public bool SetLanguage(SnetEnum.LanguageType language) => true;
    public Task<bool> SetLanguageAsync(SnetEnum.LanguageType language, CancellationToken token = default) => Task.FromResult(true);

    public Task<SnetData.OperateResult> CloneThisAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("clone"));
    public SnetData.OperateResult CloneThis() => SnetData.OperateResult.CreateSuccessResult("clone");

    public Task<SnetData.OperateResult> PackerAsync(SnetData.Address? address, string protocolTypeKey,
        int maxByteLength = 0, SnetEnum.DataFormat format = SnetEnum.DataFormat.ABCD, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("no packer"));
    public SnetData.OperateResult Packer(SnetData.Address? address, string protocolTypeKey,
        int maxByteLength = 0, SnetEnum.DataFormat format = SnetEnum.DataFormat.ABCD)
        => SnetData.OperateResult.CreateFailureResult("no packer");
    public Task<SnetData.OperateResult> UnPackerAsync(SnetData.AddressValue addressValue,
        bool isStringReverseByteWord = false, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("unpack"));
    public SnetData.OperateResult UnPacker(SnetData.AddressValue addressValue,
        bool isStringReverseByteWord = false) => SnetData.OperateResult.CreateSuccessResult("unpack");
    public Task<SnetData.OperateResult> UnPackerAsync(
        ConcurrentDictionary<string, SnetData.AddressValue> pairs, bool isStringReverseByteWord = false,
        CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("unpack"));
    public SnetData.OperateResult UnPacker(ConcurrentDictionary<string, SnetData.AddressValue> pairs,
        bool isStringReverseByteWord = false) => SnetData.OperateResult.CreateSuccessResult("unpack");

    public void Dispose()
    {
        if (Interlocked.Exchange(ref _disposed, 1) != 0) return;
        OffAsync().GetAwaiter().GetResult();
    }

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _disposed, 1) != 0) return;
        await OffAsync().ConfigureAwait(false);
    }

    private static List<PointRef> Collect(SnetData.Address address)
    {
        var points = new List<PointRef>(address.AddressArray.Count);
        foreach (var details in address.AddressArray)
        {
            if (details.AddressExtendParam is PointRef point) points.Add(point);
            else if (details.AddressName is { } name)
            {
                // 回包键必须与 DaqSession 的查找键（AddressName）一致，故两者都取这段文本。
                var addressName = AddressText.TryParse(name, out _, out _) ? name : "symbol:" + name;
                points.Add(new PointRef(addressName, addressName, DataType.Double, DataFormat.ABCD, 1));
            }
        }
        return points;
    }

    private static DataValue AsDataValue(object? value, DataType type)
        => value is DataValue dv ? dv : DaqSession.ToDataValue(value, type)
           ?? DataValue.Number(type, 0);

    private static SnetEnum.QualityType ToQuality(QualityType quality) => quality switch
    {
        QualityType.Normal => SnetEnum.QualityType.Normal,
        QualityType.DataTypeError => SnetEnum.QualityType.DataTypeError,
        QualityType.None or QualityType.Exception => SnetEnum.QualityType.None,
        _ => SnetEnum.QualityType.Exception,
    };
}

internal sealed class LegacySession(IConn conn) : IDeviceSession
{
    public Task ProbeAsync(CancellationToken ct) => conn.ProbeAsync(ct);
    public Task<IReadOnlyList<RawSample>> ReadAsync(IReadOnlyList<PointRef> points, CancellationToken ct)
        => conn.ReadAsync(points, ct);
    public Task<IReadOnlyList<WriteResult>> WriteAsync(IReadOnlyList<WriteCommand> commands, CancellationToken ct)
        => conn.WriteAsync(commands, ct);
    public ValueTask DisposeAsync() => conn.DisposeAsync();
}

/// <summary>
/// 测试辅助：用旧式假驱动构造生产 <see cref="Uic.Engine.DeviceActor"/>。生产代码已经只留
/// <c>Func&lt;IDeviceSession&gt;</c> 构造，测试侧在这里包一层 session 工厂，避免几十处用例
/// 各自拼 lambda。
/// </summary>
internal static class Legacy
{
    public static DeviceActor Actor(
        Device device,
        Channel channel,
        IDriver driver,
        PointCache cache,
        ChannelGate gate,
        ILogger log,
        SchedulerOptions options,
        TimeSpan? startPhase = null)
        => new(
            device,
            channel,
            () => new LegacySession(driver.Open(new OpenContext(
                channel, device, log, new NullMetrics(), options.DataDir, options.Time))),
            cache,
            gate,
            log,
            options,
            startPhase);

    /// <summary>用真实协议工厂（如 <see cref="ModbusFactory"/>）构造 actor：走生产同一条 DaqSession 路径。</summary>
    public static DeviceActor Actor(
        Device device,
        Channel channel,
        IDaqFactory factory,
        PointCache cache,
        ChannelGate gate,
        ILogger log,
        SchedulerOptions options,
        TimeSpan? startPhase = null)
        => new(
            device,
            channel,
            () => new DaqSession(factory.Create(device, channel), factory.Protocol),
            cache,
            gate,
            log,
            options,
            startPhase);
}

internal sealed class NullMetrics : IMetrics
{
    public static readonly NullMetrics Instance = new();
    public void Counter(string name, double delta, IReadOnlyDictionary<string, string>? labels = null) { }
    public void Observe(string name, double value, IReadOnlyDictionary<string, string>? labels = null) { }
}
