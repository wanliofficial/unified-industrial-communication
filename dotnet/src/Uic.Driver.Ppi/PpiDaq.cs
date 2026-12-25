using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Ppi;
using Uic.Codec.S7;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.Ppi;

/// <summary>
/// 西门子 S7-200 PPI 主站驱动，Snet <c>IDaq</c> 形态。
///
/// 链路层是 PPI 的**两段式**事务（spec §1.2）：作业帧 → 等 <c>E5</c> → 发确认
/// <c>10 DA SA 5C FCS 16</c> → 等数据帧（读）/ 再一个 <c>E5</c>（写）。应用层直接复用
/// <c>Uic.Codec.S7</c> 的 S7 作业（<see cref="S7Read"/> / <see cref="S7Write"/>），
/// 地址入口是 <see cref="PpiAddress"/>（V→DB1 等）。
///
/// 数据区沿用 S7-200 的线上布局（大端，与 S7-300/400 一致），按点位 <c>byteOrder</c>
/// 整段解码。与 DF1 的「固定小端、忽略 byteOrder」不同：S7 家族的字节序确实是点位级的
/// 工程约定（VD 里的 float 可能是 CDAB），所以这里尊重配置。
///
/// 明确不支持（本版，配置或运行期点名拒绝）：多主令牌环、STOP/RUN、密码读取、固件下载、
/// 自由口模式、SM/S/T/C/HC 区、AI/AQ 位访问、PPI Over Ethernet（走 <c>s7</c> 协议）。
/// </summary>
public sealed class PpiDaq : DaqAbstract<PpiDaq, PpiBasics>
{
    private readonly PpiBasics _basics;

    private IByteStream? _stream;
    private PpiSerialBusLease? _bus;
    private bool _connected;

    private long _roundTrips;

    /// <summary>PPI 链路层往返计数（诊断用）。</summary>
    public long RoundTrips => Interlocked.Read(ref _roundTrips);

    public PpiDaq() : this(new PpiBasics()) { }

    public PpiDaq(PpiBasics basics) => _basics = basics ?? new PpiBasics();

    private string Protocol => _basics.Protocol;

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await EnsureSessionAsync(token).ConfigureAwait(false);

            // 探活读一个字（VW0）：只探读不探写（写会改动产线设备状态）。一次完整的两段式读
            // 即确认分帧 + FCS + 事务 + S7 解析 + 值解码整条路径都通。
            var job = S7Read.BuildRequest(0, new[] { new S7ReadItem(_basics.Probe, 2, false) });
            var s7 = await TransactAsync(PpiFrame.EncodeRead(job, _basics.Station, _basics.Master), false, token)
                .ConfigureAwait(false);

            if (s7 is null)
                throw DriverException.ProtocolError(Protocol, "probe", "probe read returned no S7 response");

            var parsed = S7Read.ParseResponse(S7Frame.Parse(s7), 1);
            if (parsed.Count != 1 || !parsed[0].Ok)
            {
                _connected = false;
                return SnetData.OperateResult.CreateFailureResult(
                    $"probe read of {PpiAddress.Describe(_basics.Probe)} returned " +
                    $"'{S7Constants.DescribeReturn(parsed[0].ReturnCode)}'");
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
            await CloseStreamAsync().ConfigureAwait(false);
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    public override async Task<SnetData.OperateResult> OffAsync(
        bool hardClose = false, CancellationToken token = default)
    {
        _connected = false;
        await CloseStreamAsync().ConfigureAwait(false);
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
        var points = CollectPoints(address);
        if (points.Count == 0)
            return SnetData.OperateResult.CreateSuccessResult(
                "ok", new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal));

        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);

        // 先在发帧前把「表外区 / bool 缺 bit / 单点超上限」这类配置错拦下，逐点标坏，
        // 不连累同一轮里的其它点。地址语法由 PpiAddress.Parse 负责。
        var pending = new List<(PointRef Point, S7ReadItem Item)>(points.Count);
        foreach (var point in points)
        {
            S7ReadItem item;
            try
            {
                item = ToReadItem(point);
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

            if (DataBytes(item) > _basics.MaxReadBytes)
            {
                result[point.Id] = Bad(point.Id, QualityType.DataTypeError,
                    $"{PpiAddress.Describe(item.Address)}: {DataBytes(item)} bytes exceed the {Protocol} " +
                    $"single-request read limit ({_basics.MaxReadBytes}); split the point");
                continue;
            }

            pending.Add((point, item));
        }

        if (pending.Count > 0)
        {
            try
            {
                await EnsureSessionAsync(token).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (Exception ex)
            {
                return SnetData.OperateResult.CreateFailureResult(ex.Message);
            }
        }

        var linkFailures = 0;
        string? linkError = null;

        foreach (var (point, item) in pending)
        {
            try
            {
                var job = S7Read.BuildRequest(0, new[] { item });
                var s7 = await TransactAsync(PpiFrame.EncodeRead(job, _basics.Station, _basics.Master), false, token)
                    .ConfigureAwait(false);

                if (s7 is null)
                    throw DriverException.ProtocolError(Protocol, "read",
                        $"{PpiAddress.Describe(item.Address)}: read transaction returned no data frame");

                var results = S7Read.ParseResponse(S7Frame.Parse(s7), 1);
                var (ok, returnCode, data) = results[0];

                if (!ok)
                {
                    result[point.Id] = Bad(point.Id, S7Write.QualityFor(returnCode),
                        $"{PpiAddress.Describe(item.Address)}: {S7Constants.DescribeReturn(returnCode)}");
                    continue;
                }

                result[point.Id] = ToAddressValue(Decode(point, item, data));
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex) when (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
            {
                linkFailures++;
                linkError ??= ex.Message;
                await CloseStreamAsync().ConfigureAwait(false);
                result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (DriverException ex)
            {
                result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                result[point.Id] = Bad(point.Id, QualityType.Exception, ex.Message);
            }
        }

        if (pending.Count > 0 && linkFailures == pending.Count)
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
                    throw DriverException.Unsupported(Protocol, "write",
                        "write value carries no point metadata");

                var point = write.Point with { Id = name };
                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw DriverException.Unsupported(Protocol, "write",
                                $"{point.AddressName}: write value is empty");

                var item = ToWriteItem(new WriteCommand(point, value));
                if (item.Data.Length > _basics.MaxWriteBytes)
                {
                    result[name] = Bad(name, QualityType.DataTypeError,
                        $"{PpiAddress.Describe(item.Address)}: {item.Data.Length} bytes exceed the {Protocol} " +
                        $"single-request write limit ({_basics.MaxWriteBytes})");
                    continue;
                }

                await EnsureSessionAsync(token).ConfigureAwait(false);

                var job = S7Write.BuildRequest(0, new[] { item });
                var s7 = await TransactAsync(PpiFrame.EncodeWrite(job, _basics.Station, _basics.Master), true, token)
                    .ConfigureAwait(false);

                // 写成功：PPI 的写回是纯 <c>E5</c>（无数据帧）。若 PLC 回了 S7 写响应帧，
                // 按其返回码判质量；否则一律视为成功。
                byte code = S7Constants.ReturnOk;
                if (s7 is not null)
                {
                    var codes = S7Write.ParseResponse(S7Frame.Parse(s7), 1);
                    code = codes[0];
                }

                var quality = S7Write.QualityFor(code);
                var ok = quality == QualityType.Normal;

                result[name] = new SnetData.AddressValue(
                    quality, write.Value, null, ok ? null : S7Constants.DescribeReturn(code))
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
                if (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
                    await CloseStreamAsync().ConfigureAwait(false);

                result[name] = Bad(name, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                result[name] = Bad(name, QualityType.Exception, ex.Message);
            }
        }

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    public override Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult($"{Protocol} 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult($"{Protocol} 无底层对象", null));

    // ── 点位 → 请求项 ───────────────────────────────────────────────────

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

    private S7ReadItem ToReadItem(PointRef point)
    {
        var address = PpiAddress.Parse(point.Address, Protocol);

        if (point.DataType == DataType.Bool && address.IsBit)
            return new S7ReadItem(address, 1, true);

        if (point.DataType == DataType.Bool && !address.IsBit)
            throw DriverException.Address(Protocol, "encode",
                $"{PpiAddress.Describe(address)}: bool points need a .bit (0..7), or use a byte/word type");

        if (address.IsBit && point.DataType != DataType.Bool)
            throw DriverException.Address(Protocol, "encode",
                $"{PpiAddress.Describe(address)}: address.bit requires dataType bool, got {point.DataType}");

        return new S7ReadItem(address, Math.Max(1, point.ByteLength), false);
    }

    private RawSample Decode(PointRef point, S7ReadItem item, byte[] data)
    {
        if (item.IsBit)
        {
            // 位读取的数据项固定 1 字节，bit0 有效；其余位是填充。
            var on = data.Length > 0 && (data[0] & 0x01) != 0;
            return new RawSample(point.Id, DataValue.Boolean(on), QualityType.Normal, null);
        }

        var expected = Math.Max(1, point.ByteLength);
        if (data.Length < expected)
            throw DriverException.ProtocolError(Protocol, "read",
                $"got {data.Length} byte(s), expected {expected}");

        var value = ValueCodec.Decode(data.AsSpan(0, expected), point.DataType, point.ByteOrder,
            point.IsArray ? point.Elements : 1);

        return new RawSample(point.Id, value, QualityType.Normal, null);
    }

    private S7WriteItem ToWriteItem(WriteCommand cmd)
    {
        var point = cmd.Point;
        var address = PpiAddress.Parse(point.Address, Protocol);

        if (point.DataType == DataType.Bool)
        {
            if (!address.IsBit)
                throw DriverException.Address(Protocol, "encode",
                    $"{PpiAddress.Describe(address)}: writing a bool needs a .bit (0..7)");

            return new S7WriteItem(address, true, new[] { cmd.Value.AsBool() ? (byte)0x01 : (byte)0x00 });
        }

        if (address.IsBit)
            throw DriverException.Address(Protocol, "encode",
                $"{PpiAddress.Describe(address)}: address.bit can only be written as bool");

        var bytes = ValueCodec.Encode(cmd.Value, point.DataType, point.ByteOrder,
            Math.Max(1, point.ByteLength / 2));
        return new S7WriteItem(address, false, bytes);
    }

    /// <summary>
    /// 一项读回来的**数据字节数**。上限口径按数据字节算，不含请求项 12 字节与响应头
    /// 4 字节的开销——PPI 的 208 字节限制约束的是载荷，不是整帧。
    /// </summary>
    private static int DataBytes(S7ReadItem item)
        => item.IsBit ? 1 : Math.Max(1, item.ByteCount);

    // ── 会话与两段式事务 ────────────────────────────────────────────────

    private async Task EnsureSessionAsync(CancellationToken ct)
    {
        if (_stream is { IsOpen: true }) return;

        await CloseStreamAsync().ConfigureAwait(false);

        if (_basics.SerialPort is null)
        {
            _stream = await ByteStreams.OpenAsync(_basics.ToChannel(), ct).ConfigureAwait(false);
            return;
        }

        var lease = await PpiSerialBusTable.AcquireAsync(_basics.ToChannel()).ConfigureAwait(false);
        _bus = lease;
        _stream = lease.Stream;
    }

    private async Task CloseStreamAsync()
    {
        _connected = false;

        var bus = Interlocked.Exchange(ref _bus, null);
        var stream = Interlocked.Exchange(ref _stream, null);

        if (bus is not null)
        {
            try { await PpiSerialBusTable.ReleaseAsync(bus).ConfigureAwait(false); }
            catch { /* 关闭期异常忽略：连接已拆掉，报错也没有可恢复的动作 */ }

            return;
        }

        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已拆掉，报错也没有可恢复的动作 */ }
    }

    /// <summary>
    /// 一次两段式事务（带重试）。返回内层 S7 响应载荷；写成功且 PLC 只回 <c>E5</c> 时返回 null。
    /// 超时 / 协议错重发，上限 <see cref="PpiBasics.Retries"/>。
    /// </summary>
    private async Task<byte[]?> TransactAsync(byte[] jobFrame, bool isWrite, CancellationToken ct)
    {
        var retries = Math.Max(0, _basics.Retries);
        DriverException? last = null;

        for (var attempt = 0; attempt <= retries; attempt++)
        {
            var lease = _bus;
            if (lease is not null) await lease.Mutex.WaitAsync(ct).ConfigureAwait(false);
            try
            {
                if (lease is not null)
                    await lease.WaitFrameGapAsync(ct).ConfigureAwait(false);

                return await ExchangeAsync(jobFrame, isWrite, ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                throw;
            }
            catch (OperationCanceledException)
            {
                last = DriverException.Timeout(Protocol, "transaction",
                    $"no PPI response within {_basics.TimeoutMs}ms (attempt {attempt + 1})");
                _stream?.DiscardInBuffer();
            }
            catch (DriverException ex) when (ex.Kind is ErrorKind.Timeout or ErrorKind.Protocol)
            {
                last = ex;
                _stream?.DiscardInBuffer();
            }
            finally
            {
                if (lease is not null)
                {
                    lease.MarkFrameEnd();
                    lease.Mutex.Release();
                }
            }
        }

        throw last ?? DriverException.Timeout(Protocol, "transaction",
            $"no valid PPI response after {retries + 1} attempts");
    }

    private async Task<byte[]?> ExchangeAsync(byte[] jobFrame, bool isWrite, CancellationToken ct)
    {
        var stream = _stream ?? throw DriverException.Connection(Protocol, "write", "connection is not open");

        using var step = CancellationTokenSource.CreateLinkedTokenSource(ct);
        step.CancelAfter(_basics.TimeoutMs);
        var t = step.Token;

        await stream.WriteAsync(jobFrame, t).ConfigureAwait(false);

        var first = await ReadMessageAsync(stream, t).ConfigureAwait(false);

        byte[]? s7;

        if (first.Kind == PpiMsgKind.Data)
        {
            // 一阶段从站：直接回了数据帧，免确认。
            s7 = DecodeDataPayload(first.Frame);
        }
        else if (first.Kind == PpiMsgKind.Ack)
        {
            // 标准两段式：回确认，再读执行结果。
            var confirm = PpiFrame.EncodeConfirm(_basics.Station, _basics.Master);
            await stream.WriteAsync(confirm, t).ConfigureAwait(false);

            var second = await ReadMessageAsync(stream, t).ConfigureAwait(false);
            s7 = second.Kind switch
            {
                PpiMsgKind.Data => DecodeDataPayload(second.Frame),
                PpiMsgKind.Ack when isWrite => null,   // 写成功：纯 E5，无数据帧
                PpiMsgKind.Ack => throw DriverException.ProtocolError(Protocol, "read",
                    "the PLC acknowledged the read but returned no data frame"),
                _ => throw DriverException.ProtocolError(Protocol, "transaction",
                    $"unexpected short frame 0x{second.Frame[0]:x2} after the confirm"),
            };
        }
        else
        {
            throw DriverException.ProtocolError(Protocol, "transaction",
                $"unexpected short frame 0x{first.Frame[0]:x2} in place of a data/ack response");
        }

        Interlocked.Increment(ref _roundTrips);
        return s7;
    }

    private byte[] DecodeDataPayload(byte[] frame)
    {
        var result = PpiFrame.Decode(frame);
        if (result.Error is not null)
            throw DriverException.ProtocolError(Protocol, "parse", result.Error);
        return result.S7Job;
    }

    // ── 字节流分帧（PPI 消息）────────────────────────────────────────────

    private enum PpiMsgKind
    {
        Data,
        Ack,
        Short,
    }

    private readonly record struct PpiMsg(PpiMsgKind Kind, byte[] Frame);

    /// <summary>
    /// 从流里读一条完整的 PPI 消息。三种形态（spec §1.1）：<c>68 … 16</c> 变长数据帧、
    /// <c>10 … 16</c> 六字节短帧、单字节 <c>E5</c>/<c>F9</c> 应答。半截帧按协议错处理，
    /// 由上层重发（半双工总线上噪声会导致半截帧）。
    /// </summary>
    private async Task<PpiMsg> ReadMessageAsync(IByteStream stream, CancellationToken ct)
    {
        var head = new byte[1];
        await stream.ReadExactlyAsync(head, ct).ConfigureAwait(false);
        var b0 = head[0];

        if (b0 is PpiConstants.Ack or PpiConstants.AckAlt)
            return new PpiMsg(PpiMsgKind.Ack, head);

        if (b0 == PpiConstants.Sd1)
        {
            var frame = new byte[6];
            frame[0] = b0;
            await stream.ReadExactlyAsync(frame.AsMemory(1, 5), ct).ConfigureAwait(false);
            return new PpiMsg(PpiMsgKind.Short, frame);
        }

        if (b0 == PpiConstants.Sd)
        {
            var header = new byte[3]; // LE LER SD2
            await stream.ReadExactlyAsync(header, ct).ConfigureAwait(false);

            if (header[2] != PpiConstants.Sd)
                throw DriverException.ProtocolError(Protocol, "read",
                    $"second start delimiter 0x{header[2]:x2} != 0x68");

            var le = header[0];
            var body = new byte[le + 2]; // DA..末数据字节(le) + FCS + ED
            await stream.ReadExactlyAsync(body, ct).ConfigureAwait(false);

            var frame = new byte[4 + body.Length];
            frame[0] = b0;
            header.CopyTo(frame, 1);
            body.CopyTo(frame, 4);
            return new PpiMsg(PpiMsgKind.Data, frame);
        }

        throw DriverException.ProtocolError(Protocol, "read",
            $"unexpected PPI start byte 0x{b0:x2} (expected 0x68, 0x10, 0xE5, or 0xF9)");
    }

    // ── 映射 ────────────────────────────────────────────────────────────

    private static SnetData.AddressValue ToAddressValue(RawSample sample)
        => new(sample.Quality, sample.Value, null, sample.Error)
        {
            AddressName = sample.PointId,
        };

    private static SnetData.AddressValue Bad(string name, QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };
}
