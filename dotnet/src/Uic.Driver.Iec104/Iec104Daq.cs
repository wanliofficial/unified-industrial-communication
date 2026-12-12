using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using DataType = Snet.Model.@enum.DataType;
using QualityType = Snet.Model.@enum.QualityType;
using Uic.Codec.Iec104;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.Iec104;

/// <summary>快照里的一个信息对象：TypeID + 去掉 IOA 后的定长信息体字节（值 + 质量位）。</summary>
internal readonly record struct Iec104SnapshotEntry(byte TypeId, byte[] Info);

/// <summary>
/// IEC 60870-5-104 主站驱动（Snet <c>IDaq</c> 形态）。
///
/// APDU 直接承载于 TCP 字节流：TCP 建链后第一件事是 STARTDT act，等从站回 STARTDT con
/// 才认为数据传输启动；随后发一次总召唤（C_IC_NA_1）做探活——只探读不探写，写探活会
/// 改动产线设备状态，不可接受。连接存活在单例里（<c>Iec104Factory</c> 经
/// <c>InstanceAsync</c> 取回同一实例），断线由读路径的 Connection 分支重连并重做 STARTDT，
/// 序号归零。
///
/// 读模型：IEC 104 的惯用读法是「发总召唤，收整站快照」，而非逐点读。每次 <see cref="ReadAsync"/>
/// 都按 CA 重发一次总召唤——网关是轮询模型，跨调用缓存快照会返回陈旧值；采集周期由调度器控制。
/// 快照收齐后逐点位按 <c>point.DataType</c> 选 TypeID（Bool→1 / 16 位→9 / 32 位与浮点→13），
/// 值经 <c>ValueCodec</c>（DataFormat.DCBA）解码，质量位逐位映射到 <c>QualityType</c>；快照里
/// 没有的 IOA 记坏点，不猜、不补。
///
/// 序号（N(S)/N(R)）是 15 位模 32768：发 I 帧自增 N(S)，收 I 帧更新 N(R)。收齐快照后回一个
/// S 帧把 N(R) 带给从站——这既是协议要求的确认，也让「驱动到底读到了几个 I 帧」变成可从从站侧
/// 观测的事实，漏读一个就对不上。
/// </summary>
public sealed class Iec104Daq : DaqAbstract<Iec104Daq, Iec104Basics>
{
    private const string Protocol = "iec104";

    /// <summary>探活总召唤使用的公共地址。CA 缺省 1（单站现场最常见）。</summary>
    private const ushort DefaultCommonAddress = 1;

    private readonly Iec104Basics _basics;
    private IByteStream? _stream;
    private int _sendSeq;
    private int _recvSeq;
    private bool _started;
    private bool _connected;

    public Iec104Daq() : this(new Iec104Basics()) { }

    public Iec104Daq(Iec104Basics basics) => _basics = basics ?? new Iec104Basics();

    // ── 连接生命周期 ────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await ConnectAsync(token).ConfigureAwait(false);
            _connected = true;
            return SnetData.OperateResult.CreateSuccessResult("on");
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (DriverException ex) when (ex.Kind == ErrorKind.Connection && !token.IsCancellationRequested)
        {
            // 对端关闭后第一次写通常仍成功（进了内核缓冲），真正失败在读。重连一次并重做
            // STARTDT；重连失败要如实返回，不能把「一次偶发失败」报成已连接。
            _connected = false;
            await CloseStreamAsync().ConfigureAwait(false);
            try
            {
                await ConnectAsync(token).ConfigureAwait(false);
                _connected = true;
                return SnetData.OperateResult.CreateSuccessResult("on");
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (Exception retry)
            {
                _connected = false;
                await CloseStreamAsync().ConfigureAwait(false);
                return SnetData.OperateResult.CreateFailureResult(retry.Message);
            }
        }
        catch (Exception ex) when (ex is not OperationCanceledException)
        {
            _connected = false;
            await CloseStreamAsync().ConfigureAwait(false);
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    public override async Task<SnetData.OperateResult> OffAsync(
        bool hardClose = false, CancellationToken token = default)
    {
        _connected = false;
        // Off 幂等：上层关链路、超时清理、重连前都可能各调一次。
        if (_stream is { IsOpen: true })
        {
            try
            {
                await SendAsync(Iec104Apdu.Build(Iec104Apci.UFrame(Iec104Constants.StopDtAct)), token)
                    .ConfigureAwait(false);
            }
            catch
            {
                // 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作。
            }
        }

        await CloseStreamAsync().ConfigureAwait(false);
        return SnetData.OperateResult.CreateSuccessResult("off");
    }

    public override Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
        => Task.FromResult(_connected
            ? SnetData.OperateResult.CreateSuccessResult("connected")
            : SnetData.OperateResult.CreateFailureResult("disconnected"));

    /// <summary>建链 → STARTDT → 总召唤探活。任一环节失败都不留半开连接。</summary>
    private async Task ConnectAsync(CancellationToken token)
    {
        await EnsureConnectedAsync(token).ConfigureAwait(false);
        await InterrogateSnapshotAsync(DefaultCommonAddress, token).ConfigureAwait(false);
    }

    /// <summary>已建链且 STARTDT 完成则复用；否则建链并重做 STARTDT。</summary>
    private async Task EnsureConnectedAsync(CancellationToken token)
    {
        if (_stream is { IsOpen: true } && _started) return;

        await EnsureLinkAsync(token).ConfigureAwait(false);
        await StartDataTransferAsync(token).ConfigureAwait(false);
        _started = true;
    }

    private async Task EnsureLinkAsync(CancellationToken token)
    {
        if (_stream is { IsOpen: true }) return;

        await CloseStreamAsync().ConfigureAwait(false);

        var stream = await ByteStreams.OpenAsync(_basics.ToChannel(), token).ConfigureAwait(false);
        _stream = stream;
        // 新链路从序号 0 开始：重连后继承上一条连接的 N(S)/N(R) 会让从站丢帧。
        _sendSeq = 0;
        _recvSeq = 0;
    }

    /// <summary>发 STARTDT act 并读到 STARTDT con；途中收到的 TESTFR act 顺手确认。</summary>
    private async Task StartDataTransferAsync(CancellationToken token)
    {
        await SendAsync(Iec104Apdu.Build(Iec104Apci.UFrame(Iec104Constants.StartDtAct)), token)
            .ConfigureAwait(false);

        while (true)
        {
            var (apci, _) = await ReadApduAsync(token).ConfigureAwait(false);

            if (apci.Format == Iec104Apci.Format.U && apci.UFunction == Iec104Constants.StartDtCon)
                return;

            if (apci.Format == Iec104Apci.Format.U && apci.UFunction == Iec104Constants.TestFrAct)
            {
                await SendAsync(Iec104Apdu.Build(Iec104Apci.UFrame(Iec104Constants.TestFrCon)), token)
                    .ConfigureAwait(false);
            }

            // 其它帧（迟到数据、重复确认）忽略，继续等 STARTDT con。
        }
    }

    // ── 读 ──────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> ReadAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        var points = CollectPoints(address);
        if (points.Count == 0)
            return SnetData.OperateResult.CreateSuccessResult(
                "ok", new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal));

        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);

        // 先按 CA 分组：一条连接可服务多个 CA，但总召唤按 CA 发，一次快照服务本轮该 CA 的全部点位。
        var byCa = new Dictionary<ushort, List<(PointRef Point, Iec104Address Address)>>();
        foreach (var point in points)
        {
            Iec104Address parsed;
            try
            {
                parsed = Iec104Address.From(point.Address);
            }
            catch (DriverException ex)
            {
                result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
                continue;
            }
            catch (Exception ex)
            {
                result[point.Id] = Bad(point.Id, QualityType.Exception, ex.Message);
                continue;
            }

            if (!byCa.TryGetValue(parsed.CommonAddress, out var group))
                byCa[parsed.CommonAddress] = group = new List<(PointRef, Iec104Address)>();
            group.Add((point, parsed));
        }

        var linkFailures = 0;
        string? linkError = null;

        foreach (var (ca, group) in byCa)
        {
            IReadOnlyDictionary<int, Iec104SnapshotEntry> snapshot;
            try
            {
                snapshot = await ReadSnapshotWithReconnectAsync(ca, token).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex) when (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
            {
                // 链路级失败：主动拆流，保证下一次读一定重建会话。
                linkFailures++;
                linkError ??= ex.Message;
                await CloseStreamAsync().ConfigureAwait(false);
                foreach (var (point, _) in group)
                    result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
                continue;
            }
            catch (DriverException ex)
            {
                foreach (var (point, _) in group)
                    result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
                continue;
            }
            catch (Exception ex)
            {
                foreach (var (point, _) in group)
                    result[point.Id] = Bad(point.Id, QualityType.Exception, ex.Message);
                continue;
            }

            foreach (var (point, parsed) in group)
                result[point.Id] = DecodePoint(point, parsed, snapshot);
        }

        // 所有 CA 都栽在链路级：这一轮读根本没发生，返回 Status=false 交上层重试，
        // 而不是把每个点记成坏值（那会污染缓存、误导界面）。
        if (byCa.Count > 0 && linkFailures == byCa.Count)
            return SnetData.OperateResult.CreateFailureResult(linkError ?? "read failed");

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    /// <summary>发一次总召唤收快照；链路断开（Connection）重连一次重试，超时不重试（从站可能只是慢）。</summary>
    private async Task<IReadOnlyDictionary<int, Iec104SnapshotEntry>> ReadSnapshotWithReconnectAsync(
        ushort commonAddress, CancellationToken token)
    {
        await EnsureConnectedAsync(token).ConfigureAwait(false);

        try
        {
            return await InterrogateSnapshotAsync(commonAddress, token).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (DriverException ex) when (ex.Kind == ErrorKind.Connection)
        {
            await CloseStreamAsync().ConfigureAwait(false);
            await EnsureConnectedAsync(token).ConfigureAwait(false);
            return await InterrogateSnapshotAsync(commonAddress, token).ConfigureAwait(false);
        }
    }

    /// <summary>
    /// 发一次总召唤并收完整站快照。收齐判定：收到 S 帧（从站的「无更多数据」结束标记）
    /// 或 U 帧；若从站只发数据不发结束标记，则在已收到 I 帧后读空闲超时收尾。
    /// 只收 COT=20（站召唤）的 I 帧：激活确认（COT=7）不是点位数据。
    /// </summary>
    private async Task<Dictionary<int, Iec104SnapshotEntry>> InterrogateSnapshotAsync(
        ushort commonAddress, CancellationToken token)
    {
        var request = Iec104Asdu.BuildInterrogation(
            commonAddress, ioa: 0, Iec104Constants.InterrogationStation);
        await SendIFrameAsync(request, token).ConfigureAwait(false);

        var snapshot = new Dictionary<int, Iec104SnapshotEntry>();
        var receivedIFrame = false;
        while (true)
        {
            Iec104Apci.ApciFrame apci;
            ReadOnlyMemory<byte> asdu;
            try
            {
                (apci, asdu) = await ReadApduAsync(token).ConfigureAwait(false);
            }
            catch (DriverException ex) when (ex.Kind == ErrorKind.Timeout && receivedIFrame)
            {
                // 从站没有结束标记，但已经发过数据：读空闲即视为快照收齐。
                break;
            }

            if (apci.Format == Iec104Apci.Format.I)
            {
                // ReadApduAsync 已把 N(R) 前移到「下一个期望的 I 帧」。
                receivedIFrame = true;
                AccumulateInterrogation(asdu, commonAddress, snapshot);
                continue;
            }

            // S 帧（结束标记）或 U 帧都表示本轮响应结束。
            break;
        }

        if (receivedIFrame)
        {
            // 确认收到的全部 I 帧：N(R) 是驱动真正读到的帧数。
            await SendAsync(Iec104Apdu.Build(Iec104Apci.SFrame(_recvSeq)), token).ConfigureAwait(false);
        }

        return snapshot;
    }

    /// <summary>把一个 COT=20 的过程信息 I 帧按 IOA 收进快照；非本期类型/其它 CA 的帧跳过。</summary>
    private static void AccumulateInterrogation(
        ReadOnlyMemory<byte> asdu, ushort commonAddress, Dictionary<int, Iec104SnapshotEntry> snapshot)
    {
        Iec104AsduMessage message;
        try
        {
            message = Iec104Asdu.Parse(asdu.Span);
        }
        catch (DriverException)
        {
            // 非本期覆盖的类型（如时钟同步）解析不了，也不该让整轮读失败。
            return;
        }

        if (message.CommonAddress != commonAddress) return;
        if (message.Cause != Iec104Constants.CotInterrogatedByStation) return;

        foreach (var obj in message.Objects)
            snapshot[obj.InformationObjectAddress] = new Iec104SnapshotEntry(
                message.TypeId, obj.InformationElements);
    }

    /// <summary>从快照按 (CA,IOA) 取点位值：选 TypeID 解码 + 聚合质量；缺失 IOA 记坏点。</summary>
    private static SnetData.AddressValue DecodePoint(
        PointRef point, Iec104Address address, IReadOnlyDictionary<int, Iec104SnapshotEntry> snapshot)
    {
        if (!TryTypeId(point.DataType, out var typeId))
            return Bad(point.Id, QualityType.DataTypeError,
                $"IEC 104 cannot map DataType {point.DataType} to a TypeID");

        var elements = Math.Max(1, point.Count);
        var valueLength = Iec104Types.InfoElementSize(typeId) - 1; // 末尾 1 字节是质量位

        // 单点：每个 IOA 1 字节 SIQ，值在 bit0，质量在 bit4..7。
        if (typeId == Iec104Constants.TypeSinglePoint)
        {
            var flags = new double[elements];
            var quality = QualityType.Normal;
            for (var i = 0; i < elements; i++)
            {
                var ioa = address.InformationObjectAddress + i;
                if (!snapshot.TryGetValue(ioa, out var entry) || entry.TypeId != typeId)
                    return MissingIoa(point, ioa);

                var siq = entry.Info[0];
                flags[i] = Iec104Quality.SinglePointOn(siq) ? 1 : 0;
                quality = Worse(quality, Iec104Quality.FromSiq(siq));
            }

            var value = elements == 1
                ? DataValue.Boolean(flags[0] != 0)
                : DataValue.Numbers(DataType.Bool, flags);
            return Good(point.Id, value, quality);
        }

        // 测量值：每个 IOA 定长值 + QDS。逐元素剥掉质量位后拼成连续值字节，再交 ValueCodec
        // （DCBA 逐元素归一）——现场对「一组 float32」是逐元素交换字内字节，不是整段反转。
        var raw = new byte[valueLength * elements];
        var aggregated = QualityType.Normal;
        for (var i = 0; i < elements; i++)
        {
            var ioa = address.InformationObjectAddress + i;
            if (!snapshot.TryGetValue(ioa, out var entry) || entry.TypeId != typeId)
                return MissingIoa(point, ioa);

            Array.Copy(entry.Info, 0, raw, i * valueLength, valueLength);
            aggregated = Worse(aggregated, Iec104Quality.FromQds(entry.Info[valueLength]));
        }

        var decoded = ValueCodec.Decode(raw, point.DataType, point.ByteOrder, elements);
        return Good(point.Id, decoded, aggregated);
    }

    /// <summary>DataType → TypeID。本期只覆盖单点（1）、16 位归一化（9）、32 位短浮点（13）。</summary>
    private static bool TryTypeId(DataType type, out byte typeId)
    {
        switch (type.ElementType())
        {
            case DataType.Bool:
                typeId = Iec104Constants.TypeSinglePoint;
                return true;
            case DataType.Int16 or DataType.UInt16 or DataType.Short or DataType.Ushort:
                typeId = Iec104Constants.TypeMeasuredNormalized;
                return true;
            case DataType.Int32 or DataType.UInt32 or DataType.Int or DataType.Uint or
                 DataType.Float or DataType.Single:
                typeId = Iec104Constants.TypeMeasuredFloat;
                return true;
            default:
                typeId = 0;
                return false;
        }
    }

    /// <summary>质量聚合：取更差的一个（数组点位只要有一个元素坏，整点就是坏）。</summary>
    private static QualityType Worse(QualityType left, QualityType right) =>
        Severity(right) > Severity(left) ? right : left;

    private static int Severity(QualityType quality) => quality switch
    {
        QualityType.Normal => 0,
        QualityType.None => 1,       // IEC「非当前/替代/阻塞」→ uncertain
        QualityType.Exception => 2,  // IV → bad
        QualityType.DataTypeError => 3,
        _ => 4,
    };

    private static SnetData.AddressValue Good(string id, DataValue? value, QualityType quality)
        => new(quality, value, null, null) { AddressName = id };

    private static SnetData.AddressValue Bad(string id, QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = id };

    private static SnetData.AddressValue MissingIoa(PointRef point, int ioa)
        => Bad(point.Id, QualityType.DataTypeError,
            $"IEC 104 snapshot is missing information object address {ioa} for {point.AddressName}");

    /// <summary>从 <c>AddressExtendParam</c> 取回完整点位；取不到的点不猜、不发包。</summary>
    private static List<PointRef> CollectPoints(SnetData.Address address)
    {
        var points = new List<PointRef>(address.AddressArray.Count);
        foreach (var details in address.AddressArray)
        {
            if (details.AddressExtendParam is PointRef point)
                points.Add(point with { Id = details.AddressName ?? point.Id });
        }

        return points;
    }

    // ── 写 ──────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
        CancellationToken token = default)
    {
        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);

        foreach (var (name, payload) in values)
        {
            if (payload.value is not PointWrite write)
            {
                result[name] = Bad(name, QualityType.DataTypeError,
                    "IEC 104 write expects a point write payload");
                continue;
            }

            try
            {
                await WritePointAsync(write, token).ConfigureAwait(false);
                result[name] = Good(name, null, QualityType.Normal);
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex) when (ex.Kind is ErrorKind.Connection or ErrorKind.Timeout)
            {
                // 链路级失败：主动拆流，下一次写/读一定重建会话。命令不自动重发。
                await CloseStreamAsync().ConfigureAwait(false);
                result[name] = Bad(name, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (DriverException ex)
            {
                result[name] = Bad(name, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                result[name] = Bad(name, QualityType.Exception, ex.Message);
            }
        }

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    /// <summary>
    /// 发一个控制命令并等激活确认。命令有副作用（合闸/分闸），**不做自动重试**：
    /// 同一帧重发等于两次命令。成功要求 COT=7 且 P/N=0；否定确认或错误原因一律失败。
    /// </summary>
    private async Task WritePointAsync(PointWrite write, CancellationToken token)
    {
        var point = write.Point;
        var address = Iec104Address.From(point.Address);
        var (typeId, request) = EncodeCommand(address, point.DataType, write.Value);

        await EnsureConnectedAsync(token).ConfigureAwait(false);
        await SendIFrameAsync(request, token).ConfigureAwait(false);
        await WaitForCommandConfirmationAsync(typeId, address.InformationObjectAddress, token).ConfigureAwait(false);
    }

    /// <summary>按点位 DataType 选命令 TypeID 并组帧：Bool→C_SC_NA_1(45)，32 位/浮点→C_SE_NC_1(50)。</summary>
    private static (byte TypeId, byte[] Request) EncodeCommand(
        Iec104Address address, DataType type, object? value)
    {
        switch (type.ElementType())
        {
            case DataType.Bool:
                var on = value is bool b ? b : Convert.ToDouble(value) != 0;
                return (Iec104Constants.TypeSingleCommand,
                    Iec104Asdu.BuildSingleCommand(address.CommonAddress, address.InformationObjectAddress, on));

            case DataType.Int32 or DataType.UInt32 or DataType.Int or DataType.Uint or
                 DataType.Float or DataType.Single:
                var setpoint = Convert.ToSingle(value, System.Globalization.CultureInfo.InvariantCulture);
                return (Iec104Constants.TypeSetpointFloat,
                    Iec104Asdu.BuildSetpointFloat(address.CommonAddress, address.InformationObjectAddress, setpoint));

            default:
                throw DriverException.Address(Protocol, "encode",
                    $"IEC 104 cannot write DataType {type} (only bool and 32-bit/float setpoints are covered)");
        }
    }

    /// <summary>读到本条命令的激活确认为止；否定确认（P/N=1）或错误原因抛失败。</summary>
    private async Task WaitForCommandConfirmationAsync(byte typeId, int ioa, CancellationToken token)
    {
        while (true)
        {
            var (apci, asdu) = await ReadApduAsync(token).ConfigureAwait(false);

            // S/U 帧（含从站对命令的 S 确认）不是命令激活确认，跳过继续等。
            if (apci.Format != Iec104Apci.Format.I) continue;

            Iec104AsduMessage message;
            try
            {
                message = Iec104Asdu.Parse(asdu.Span);
            }
            catch (DriverException)
            {
                // 非本期类型的过程信息（如时钟同步回显）跳过，不当作命令确认。
                continue;
            }

            // 只认「同类型 + 同 IOA」的帧：迟到的其它过程信息不参与本条命令的判定。
            if (message.TypeId != typeId) continue;
            if (message.Objects.Count == 0 || message.Objects[0].InformationObjectAddress != ioa) continue;

            // COT 已由 Parse 掩到低 6 位；P/N 单独给出。
            if (message.Cause == Iec104Constants.CotActivationCon && !message.Negative)
                return;

            throw DriverException.ProtocolError(Protocol, "write",
                $"IEC 104 command on IOA {ioa} was rejected " +
                $"(COT={message.Cause}, P/N={(message.Negative ? 1 : 0)})");
        }
    }

    public override Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("iec104 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("iec104 无底层对象", null));

    // ── 分帧 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 收一帧 APDU：先读 2 字节前导（起始字节 + 长度），再按长度把剩余字节读满。
    /// 不用「一次 read 等于一帧」：TCP 是字节流，分片写/分片回都必须能拼回。
    /// </summary>
    private async Task<(Iec104Apci.ApciFrame Apci, ReadOnlyMemory<byte> Asdu)> ReadApduAsync(
        CancellationToken token)
    {
        var stream = _stream
            ?? throw DriverException.Connection(Protocol, "read", "connection is not open");

        var preamble = new byte[Iec104Apdu.PreambleLength];
        await stream.ReadExactlyAsync(preamble, token).ConfigureAwait(false);

        var total = ValidatePreamble(preamble);
        var frame = new byte[total];
        preamble.CopyTo(frame, 0);
        await stream.ReadExactlyAsync(frame.AsMemory(Iec104Apdu.PreambleLength), token).ConfigureAwait(false);

        var (control, asdu) = Iec104Apdu.Split(frame);
        var apci = Iec104Apci.Parse(control.Span);
        if (apci.Format == Iec104Apci.Format.I)
            _recvSeq = Iec104Apci.NormalizeSequence(apci.SendSequence + 1);

        return (apci, asdu);
    }

    private static int ValidatePreamble(ReadOnlySpan<byte> preamble)
    {
        if (preamble[0] != Iec104Constants.StartByte)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 APDU must start with 0x{Iec104Constants.StartByte:X2}, got 0x{preamble[0]:X2}");

        var length = preamble[1];
        if (length < Iec104Constants.MinApduLength || length > Iec104Constants.MaxApduLength)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 APDU length field {length} is outside " +
                $"{Iec104Constants.MinApduLength}..{Iec104Constants.MaxApduLength}");

        return Iec104Apdu.PreambleLength + length;
    }

    private async Task SendIFrameAsync(ReadOnlyMemory<byte> asdu, CancellationToken token)
    {
        var control = Iec104Apci.IFrame(_sendSeq, _recvSeq);
        _sendSeq = Iec104Apci.NormalizeSequence(_sendSeq + 1);
        await SendAsync(Iec104Apdu.Build(control, asdu.Span), token).ConfigureAwait(false);
    }

    private async Task SendAsync(ReadOnlyMemory<byte> frame, CancellationToken token)
    {
        var stream = _stream
            ?? throw DriverException.Connection(Protocol, "write", "connection is not open");
        await stream.WriteAsync(frame, token).ConfigureAwait(false);
    }

    private async Task CloseStreamAsync()
    {
        _started = false;
        var stream = Interlocked.Exchange(ref _stream, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }
    }
}
