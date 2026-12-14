using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Modbus;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Modbus;

/// <summary>
/// Modbus 主站驱动（Snet <c>IDaq</c> 形态）。
///
/// 与旧 Modbus 主站驱动的关系：PDU 编解码、异常码分类、部分失败保留
/// 好样本这些语义完全不变，变的是「地址从哪来」。旧驱动由调度器把点位预先切成
/// 窗口，驱动只负责逐窗口发帧；1c 起驱动直接拿到一个 <c>Address</c>，
/// 每个 <c>AddressDetails</c> 的 <c>AddressExtendParam</c> 里装着完整的 <see cref="PointRef"/>
/// （area/offset/bit/fileId/ByteOrder/寄存器数都在这），窗口合并在驱动内部完成。
///
/// 为什么窗口合并要留在驱动里：Modbus 的「125 寄存器 / 2000 位」上限属于协议本身，
/// 网关不再有独立的规划器。把合并规则放在协议驱动内，换到 Snet 的地址模型之后
/// 批量读不会退化成「一点一帧」。
/// </summary>
public sealed class ModbusDaq : DaqAbstract<ModbusDaq, ModbusBasics>
{
    private readonly ModbusBasics _basics;
    private readonly ModbusCodec _codec;

    private IModbusFraming? _framing;
    private bool _connected;
    private long _roundTrips;

    /// <summary>供 <c>InstanceAsync</c> 的 <c>new()</c> 约束使用；实际实例由带参构造创建。</summary>
    public ModbusDaq() : this(new ModbusBasics()) { }

    public ModbusDaq(ModbusBasics basics)
    {
        _basics = basics ?? new ModbusBasics();
        _codec = new ModbusCodec(_basics.DeviceId);
    }

    /// <summary>累计发出的请求 / 响应往返次数。用于断言「批量读没有被拆成一点一帧」。</summary>
    public long RoundTrips => Interlocked.Read(ref _roundTrips);

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            // 探活读一个保持寄存器：读成功即链路与会话都可用。用固定 ABCD/uint16：
            // 只关心「能不能收发」，值本身与点位字节序无关。
            var probe = new PointRef("_probe", "holding:0",
                DataType.UInt16, DataFormat.ABCD, 1);

            var pdu = _codec.EncodeRead(new[] { probe });
            var response = await RoundTripAsync(pdu, token).ConfigureAwait(false);
            var samples = _codec.DecodeRead(new[] { probe }, response);

            if (samples.Count != 1 || samples[0].Quality != QualityType.Normal)
            {
                _connected = false;
                return SnetData.OperateResult.CreateFailureResult("probe read returned no good sample");
            }

            _connected = true;
            return SnetData.OperateResult.CreateSuccessResult("on");
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            _connected = false;
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    public override async Task<SnetData.OperateResult> OffAsync(
        bool hardClose = false, CancellationToken token = default)
    {
        _connected = false;

        // Off 必须幂等：上层关链路、超时清理、重连前都可能各调一次。
        var framing = Interlocked.Exchange(ref _framing, null);
        if (framing is not null)
        {
            try { await framing.DisposeAsync().ConfigureAwait(false); }
            catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }
        }

        return SnetData.OperateResult.CreateSuccessResult("off");
    }

    public override Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
        => Task.FromResult(_connected
            ? SnetData.OperateResult.CreateSuccessResult("connected")
            : SnetData.OperateResult.CreateFailureResult("disconnected"));

    // ── 读 ──────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> ReadAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        var (points, failed) = CollectPoints(address);

        // 厂商地址换算失败（未知软元件 / 越界 / 位号语义不对）是**坏点位**，不是链路故障：
        // 先逐点标坏，剩余好点照常建窗口。若在这里抛异常，一个写错的地址会把整轮采集
        // 变成失败，进而触发熔断——那比「一个点坏」严重得多。
        foreach (var (id, error) in failed)
            result[id] = Bad(id, SnetEnum.QualityType.DataTypeError, error);

        if (points.Count == 0)
            return SnetData.OperateResult.CreateSuccessResult("ok", result);

        var windows = BuildWindows(points);

        string? linkError = null;
        var linkFailures = 0;

        foreach (var window in windows)
        {
            try
            {
                var pdu = _codec.EncodeRead(window);
                var response = await RoundTripAsync(pdu, token).ConfigureAwait(false);

                foreach (var sample in _codec.DecodeRead(window, response))
                    result[sample.PointId] = ToAddressValue(sample);
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex)
            {
                // 单个窗口失败不拖垮整轮：其余窗口照常返回，坏窗口逐点标坏。
                if (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
                {
                    linkFailures++;
                    linkError ??= ex.Message;
                }

                AddBad(result, window, ToQuality(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                AddBad(result, window, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        // 所有窗口都栽在链路级（超时/连接）：这不是「值坏」，而是「这一轮读根本没发生」。
        // 返回 Status=false 让上层按链路故障处理（重试/熔断），而不是把每个点记成坏值。
        // 只要有一个窗口成功，或失败是地址/协议级的，就保留成功信封走逐点质量。
        if (windows.Count > 0 && linkFailures == windows.Count)
            return SnetData.OperateResult.CreateFailureResult(linkError ?? "read failed");

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    // ── 写 ──────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
        CancellationToken token = default)
    {
        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);

        foreach (var kvp in values)
        {
            var name = kvp.Key;

            try
            {
                if (kvp.Value.value is not PointWrite write)
                    throw new DriverException(ErrorKind.Internal, "modbus", "write",
                        "write value carries no point metadata");

                // 用这次请求的地址名覆盖 Id：1c 起点位配置的协议地址名会与内部 Id 分家。
                var point = write.Point with { Id = name };

                // 厂商 profile 只在这一层存在：把 D100 / MW100 归一化成 area:offset[.bit]，
                // 帧层（EncodeWrite → 功能码/位读写）一个字节都不用知道厂商名。
                if (_basics.Profile != ModbusProfile.None)
                {
                    if (!ModbusAddress.TryNormalize(_basics.Profile, point.AddressName, point.DataType,
                            out var normalized, out var addressError))
                    {
                        result[name] = Bad(name, SnetEnum.QualityType.DataTypeError, addressError);
                        continue;
                    }

                    point = point with { AddressName = normalized! };
                }

                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, "modbus", "write",
                                "write value is empty");

                var command = new WriteCommand(point, value);
                var pdu = _codec.EncodeWrite(command);
                var response = await RoundTripAsync(pdu, token).ConfigureAwait(false);
                var written = _codec.DecodeWrite(command, response);

                result[name] = new SnetData.AddressValue(
                    written.Ok ? SnetEnum.QualityType.Normal : SnetEnum.QualityType.Exception,
                    write.Value, null, written.Error)
                {
                    AddressName = name,
                };
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex)
            {
                result[name] = Bad(name, ToQuality(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                result[name] = Bad(name, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    public override Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("modbus 不支持订阅"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("modbus 不支持订阅"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("modbus 无底层对象", null));

    // ── 内部分帧 ────────────────────────────────────────────────────────

    private async Task<byte[]> RoundTripAsync(byte[] pdu, CancellationToken ct)
    {
        _framing ??= _basics.CreateFraming();
        Interlocked.Increment(ref _roundTrips);
        return await _framing.RoundTripAsync(pdu, ct).ConfigureAwait(false);
    }

    /// <summary>
    /// 从 <c>AddressExtendParam</c> 取回完整点位。取不到的点（例如调用方只用
    /// <c>AddressName</c> 构造了 Address）不猜、也不发帧，由上层看到「无数据」。
    ///
    /// 配了厂商 <c>profile</c> 时在这里把 <c>D100</c> 之类的文本归一化成
    /// <c>holding:4196</c>：只改 <see cref="PointRef.AddressName"/>（驱动私有地址文本），
    /// <see cref="PointRef.Id"/> 与回显都不动。换算失败**不抛**——收进 <c>failed</c>，
    /// 由调用方逐点标坏，避免一个错地址把整轮采集变成链路失败。
    /// </summary>
    private (List<PointRef> Points, List<(string Id, string Error)> Failed) CollectPoints(
        SnetData.Address address)
    {
        var points = new List<PointRef>(address.AddressArray.Count);
        var failed = new List<(string, string)>();

        foreach (var details in address.AddressArray)
        {
            if (details.AddressExtendParam is not PointRef point) continue;

            var candidate = point with { Id = details.AddressName ?? point.Id };

            // 未配 profile 时**不重写**地址文本：既有配置的行为（含错误消息与解析时机）逐字节不变。
            if (_basics.Profile == ModbusProfile.None)
            {
                points.Add(candidate);
                continue;
            }

            if (ModbusAddress.TryNormalize(_basics.Profile, candidate.AddressName, candidate.DataType,
                    out var normalized, out var error))
                points.Add(candidate with { AddressName = normalized! });
            else
                failed.Add((candidate.Id, error!));
        }

        return (points, failed);
    }

    /// <summary>
    /// 把点位切成协议允许的读窗口。规则与网关早期的规划器一致（已随 1c 下线）：
    /// 同区、按 offset 排序、只合并「首尾相接」的点（gap ≤ 0），且不超过
    /// 125 寄存器 / 2000 位。文件记录与符号/对象寻址一点一窗。
    ///
    /// 合并会放大单次失败的代价，所以不贪多：只合并真正连续的点，异常窗口不会
    /// 顺带拖坏中间的正常点。
    /// </summary>
    private static List<PointRef[]> BuildWindows(IReadOnlyList<PointRef> points)
    {
        var windows = new List<PointRef[]>();

        foreach (var point in points.Where(p => p.Address.Kind is not (PointAddressKind.Register or PointAddressKind.File)))
            windows.Add(new[] { point });

        // FC20 一次只引用一条文件记录，无法与寄存器点合并成一个「起始+数量」窗口。
        foreach (var point in points.Where(p => p.Address.Kind == PointAddressKind.File))
            windows.Add(new[] { point });

        var registerPoints = points.Where(p => p.Address.Kind == PointAddressKind.Register);

        foreach (var group in registerPoints.GroupBy(
                     p => (p.Address.Area ?? string.Empty).Trim().ToLowerInvariant(),
                     StringComparer.Ordinal))
        {
            var isBits = IsBitArea(group.Key);
            var limit = isBits ? ModbusConstants.MaxReadBits : ModbusConstants.MaxReadRegisters;

            var ordered = group
                .OrderBy(p => p.Address.Offset)
                .ThenBy(p => p.Id, StringComparer.Ordinal)
                .ToList();

            var bucket = new List<PointRef>();
            var start = 0;
            var end = 0;

            foreach (var p in ordered)
            {
                var length = isBits ? 1 : Math.Max(1, p.Length);
                var pStart = p.Address.Offset;
                var pEnd = pStart + length;

                if (bucket.Count == 0)
                {
                    bucket.Add(p);
                    start = pStart;
                    end = pEnd;
                    continue;
                }

                var mergedEnd = Math.Max(end, pEnd);
                var gap = pStart - end;

                if (mergedEnd - start <= limit && gap <= 0)
                {
                    bucket.Add(p);
                    end = mergedEnd;
                }
                else
                {
                    windows.Add(bucket.ToArray());
                    bucket = new List<PointRef> { p };
                    start = pStart;
                    end = pEnd;
                }
            }

            if (bucket.Count > 0) windows.Add(bucket.ToArray());
        }

        return windows;
    }

    /// <summary>
    /// 区名是否位区。未知区名在这里按字区处理（窗口宽度上限不同而已），
    /// 真正的「未知区」由 <see cref="ModbusCodec.EncodeRead"/> 在组帧时拒绝，
    /// 这样错误会以逐点质量返回，而不是让整轮读抛出去。
    /// </summary>
    private static bool IsBitArea(string area)
    {
        try { return ModbusConstants.IsBitArea(area); }
        catch (DriverException) { return false; }
    }

    private static SnetData.AddressValue ToAddressValue(RawSample sample)
    {
        var quality = sample.Quality switch
        {
            QualityType.Normal => SnetEnum.QualityType.Normal,
            // 地址/协议级坏值：上层据此把它折成 address_error（1c 起与普通失败一样计入熔断）。
            QualityType.DataTypeError => SnetEnum.QualityType.DataTypeError,
            _ => SnetEnum.QualityType.Exception,
        };

        return new SnetData.AddressValue(quality, sample.Value, null, sample.Error)
        {
            AddressName = sample.PointId,
        };
    }

    private static SnetEnum.QualityType ToQuality(ErrorKind kind)
        => kind == ErrorKind.Address
            ? SnetEnum.QualityType.DataTypeError
            : SnetEnum.QualityType.Exception;

    private static void AddBad(
        ConcurrentDictionary<string, SnetData.AddressValue> result,
        IReadOnlyList<PointRef> window,
        SnetEnum.QualityType quality,
        string? message)
    {
        foreach (var point in window) result[point.Id] = Bad(point.Id, quality, message);
    }

    private static SnetData.AddressValue Bad(string name, SnetEnum.QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };
}