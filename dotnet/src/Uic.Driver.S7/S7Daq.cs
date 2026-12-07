using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.S7;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.S7;

/// <summary>
/// S7comm 主站驱动（Snet <c>IDaq</c> 形态）。
///
/// 与旧 <see cref="S7MasterDriver"/> 的关系：COTP 握手、PDU 协商、TPKT 分帧、
/// 逐项请求与 PDU 预算切片这些线上语义完全不变；变的是地址入口。旧驱动由调度器
/// 把点位切成 <see cref="ReadSpan"/>，驱动按 span 发帧；新驱动拿到一个
/// <c>Address</c>，每点的 <c>AddressExtendParam</c> 里装着完整 <see cref="PointRef"/>
/// （区域/字节偏移/bit/字节序/寄存器数），组帧逻辑因此完全落在驱动内。
///
/// S7 与 Modbus 最大的差别是**会话有状态**：必须先完成 COTP 连接与 PDU 协商，
/// 之后每个 Job 才能带 PDU 引用号。因此连接不是「用的时候现开一条流」，而是与
/// 实例同生命周期——<see cref="EnsureSessionAsync"/> 检查流的存活，对端关闭后
/// 下一次读自动重建。
///
/// 明确不支持（与旧驱动一致，配置校验或运行期明确报错，不静默降级）：
/// 符号寻址（0xB2）、S7Plus、分片 TPDU、多连接并发。
/// </summary>
public sealed class S7Daq : DaqAbstract<S7Daq, S7Basics>
{
    private const string Protocol = "s7";

    private readonly S7Basics _basics;

    private IByteStream? _stream;
    private int _pduSize = S7Constants.PduSmall;
    private bool _connected;
    private int _reference;

    // PDU 引用号在进程内单调（每实例一条会话）。旧驱动用静态计数让「同链路抓包能分清是谁」，
    // 但新形态里每设备一个实例、每实例一条流，实例内单调即可；跨设备撞号不会串帧，
    // 因为撞号的请求根本不在同一条 TCP 流上。
    private ushort NextReference() => (ushort)(Interlocked.Increment(ref _reference) & 0xFFFF);

    /// <summary>供 <c>InstanceAsync</c> 的 <c>new()</c> 约束使用；实际实例由带参构造创建。</summary>
    public S7Daq() : this(new S7Basics()) { }

    public S7Daq(S7Basics basics) => _basics = basics ?? new S7Basics();

    /// <summary>协商出来的 PDU 长度。诊断与日志用；未连接时为协议下限。</summary>
    public int PduSize => _pduSize;

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await EnsureSessionAsync(token).ConfigureAwait(false);

            // 探活不能只看握手：握手成功只证明对端愿意谈协议，不证明读服务可用。
            // 读一个字节（MB0）确认整条读路径是通的。
            var probe = new S7ReadItem(new S7Address(S7Constants.AreaFlag, 0, 0, -1), 1, false);
            var response = await RoundTripAsync(
                S7Read.BuildRequest(NextReference(), new[] { probe }), token).ConfigureAwait(false);

            var parsed = S7Read.ParseResponse(S7Frame.Parse(response), 1);
            if (parsed.Count != 1 || !parsed[0].Ok)
            {
                _connected = false;
                return SnetData.OperateResult.CreateFailureResult(
                    $"probe read of MB0 returned '{S7Constants.DescribeReturn(parsed[0].ReturnCode)}'");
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

        // 会话没建起来（含握手超时/连接被拒）：这一轮读根本没发生。返回 Status=false，
        // 由上层按链路故障处理（重试/熔断），而不是把每个点记成「坏值」。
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

        // 一个点位 → 一个请求项。逐项（而非按窗口合并）是 S7 的常态：一项本来就能
        // 指定任意区域与字节偏移，合并阅读数更省字节，但会让一个越界点连累整窗，
        // 按点位逐项请求的失败粒度更诚实。窗口只在 PDU 预算不足时切片。
        var pending = new List<(PointRef Point, S7ReadItem Item)>(points.Count);
        var budget = PduBudget();

        foreach (var point in points)
        {
            S7ReadItem item;
            try
            {
                item = ToReadItem(point);
            }
            catch (DriverException ex)
            {
                // 地址错（bool 无 bit / 位寻址类型不符）是「点位配错了」，逐点标坏，
                // 不拖垮同一轮里的其它点。
                result[point.Id] = Bad(point.Id, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
                continue;
            }
            catch (Exception ex)
            {
                result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception, ex.Message);
                continue;
            }

            // 单个点位本身就装不下：切不了，只能点名失败并指出 PLC 的 PDU 上限。
            if (ItemBytes(item) > budget)
            {
                result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception,
                    $"{item.Address.Describe()}: needs {ItemBytes(item)} bytes of PDU but the PLC negotiated " +
                    $"{_pduSize}; shorten the point length");
                continue;
            }

            pending.Add((point, item));
        }

        var chunks = Batch(pending, budget).ToList();
        var linkFailures = 0;
        string? linkError = null;

        foreach (var chunk in chunks)
        {
            var request = chunk.Select(c => c.Item).ToArray();

            try
            {
                var frame = S7Read.BuildRequest(NextReference(), request);
                var response = await RoundTripAsync(frame, token).ConfigureAwait(false);
                var results = S7Read.ParseResponse(S7Frame.Parse(response), request.Length);

                for (var i = 0; i < request.Length; i++)
                {
                    var (point, item) = chunk[i];
                    var (ok, returnCode, data) = results[i];

                    if (!ok)
                    {
                        // 逐项返回码：地址类错误保持 AddressError（配置问题），
                        // 其余折算成坏值（设备问题），二者不混用。
                        result[point.Id] = Bad(point.Id, ToSnetQuality(S7Write.QualityFor(returnCode)),
                            $"{item.Address.Describe()}: {S7Constants.DescribeReturn(returnCode)}");
                        continue;
                    }

                    try
                    {
                        result[point.Id] = ToAddressValue(Decode(point, item, data));
                    }
                    catch (Exception ex)
                    {
                        result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception,
                            $"{item.Address.Describe()}: {ex.Message}");
                    }
                }
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex)
            {
                if (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
                {
                    // 链路级失败：主动拆掉流，保证下一次读一定重建会话，
                    // 不依赖 TcpClient.Connected 在失败 I/O 后是否及时翻 false。
                    linkFailures++;
                    linkError ??= ex.Message;
                    await CloseStreamAsync().ConfigureAwait(false);
                }

                foreach (var (point, _) in chunk)
                    result[point.Id] = Bad(point.Id, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
            }
            catch (Exception ex)
            {
                foreach (var (point, _) in chunk)
                    result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        // 所有切片都栽在链路级：这一轮读根本没发生。返回 Status=false 交上层重试，
        // 而不是把每个点记成坏值（那会污染缓存、误导界面）。
        if (chunks.Count > 0 && linkFailures == chunks.Count)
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
                    throw new DriverException(ErrorKind.Internal, Protocol, "write",
                        "write value carries no point metadata");

                // 用这次请求的地址名覆盖 Id：1c 起点位配置的协议地址名会与内部 Id 分家。
                var point = write.Point with { Id = name };

                // 用户给的是 domain 值（成败/数组/字符串都不归一），由驱动按点位类型转。
                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                                "write value is empty");

                await EnsureSessionAsync(token).ConfigureAwait(false);

                var item = ToWriteItem(new WriteCommand(point, value));
                var frame = S7Write.BuildRequest(NextReference(), new[] { item });
                GuardPduSize(frame, point.Id);

                var response = await RoundTripAsync(frame, token).ConfigureAwait(false);
                var codes = S7Write.ParseResponse(S7Frame.Parse(response), 1);

                var quality = S7Write.QualityFor(codes[0]);
                var ok = quality == QualityType.Normal;

                result[name] = new SnetData.AddressValue(
                    ToSnetQuality(quality), write.Value, null,
                    ok ? null : S7Constants.DescribeReturn(codes[0]))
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

                result[name] = Bad(name, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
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
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("s7 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("s7 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("s7 无底层对象", null));

    // ── 点位 → 请求项 ───────────────────────────────────────────────────

    /// <summary>
    /// 从 <c>AddressExtendParam</c> 取回完整点位。取不到的点（例如调用方只用
    /// <c>AddressName</c> 构造了 Address）不猜、也不发帧，由上层看到「无数据」。
    /// </summary>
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

    /// <summary>
    /// 一个点位 → 一个请求项。位访问单独成项（传输尺寸 BIT，个数 1）；字访问按
    /// 「需要几个字节」请求——<see cref="PointRef.ByteLength"/> 已按元素个数乘过，
    /// 数组点位在这里天然生效。
    /// </summary>
    private static S7ReadItem ToReadItem(PointRef point)
    {
        var address = S7Address.Parse(point.Address);

        if (point.DataType == Uic.Domain.DataType.Bool && address.IsBit)
            return new S7ReadItem(address, 1, true);

        if (point.DataType == Uic.Domain.DataType.Bool && point.Address.Bit == -1)
            throw DriverException.Address(Protocol, "encode",
                $"{address.Describe()}: bool points need address.bit (0..7), or use a byte/word type");

        // 位访问但类型不是 bool：S7 的一位读回来只能是布尔，没有别的解释。
        if (address.IsBit && point.DataType != Uic.Domain.DataType.Bool)
            throw DriverException.Address(Protocol, "encode",
                $"{address.Describe()}: address.bit requires dataType bool, got {point.DataType}");

        return new S7ReadItem(address, Math.Max(1, point.ByteLength), false);
    }

    private static RawSample Decode(PointRef point, S7ReadItem item, byte[] data)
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

    private static S7WriteItem ToWriteItem(WriteCommand cmd)
    {
        var point = cmd.Point;
        var address = S7Address.Parse(point.Address);

        if (point.DataType == Uic.Domain.DataType.Bool)
        {
            if (!address.IsBit)
                throw DriverException.Address(Protocol, "encode",
                    $"{address.Describe()}: writing a bool needs address.bit (0..7)");

            return new S7WriteItem(address, true, new[] { cmd.Value.AsBool() ? (byte)0x01 : (byte)0x00 });
        }

        if (address.IsBit)
            throw DriverException.Address(Protocol, "encode",
                $"{address.Describe()}: address.bit can only be written as bool");

        var bytes = ValueCodec.Encode(cmd.Value, point.DataType, point.ByteOrder,
            Math.Max(1, point.ByteLength / 2));
        return new S7WriteItem(address, false, bytes);
    }

    // ── PDU 预算 ────────────────────────────────────────────────────────

    /// <summary>请求头 10 字节 + 参数头 2 字节（功能码 + 项数）。</summary>
    private int PduBudget() => Math.Max(12, _pduSize - S7Constants.JobHeaderLength - 2);

    /// <summary>
    /// 一项在线上占多少字节（请求 + 响应）。两边都要算：只按请求切片，
    /// 读回一批长字符串时响应仍会超长，而 PLC 对超长响应同样可能「直接不回」——
    /// 现象是超时，不是错误。
    /// </summary>
    private static int ItemBytes(S7ReadItem item)
    {
        const int requestBytes = 12;
        var dataBytes = item.IsBit ? 1 : Math.Max(1, item.ByteCount);
        var responseBytes = 4 + dataBytes + (dataBytes % 2);
        return requestBytes + responseBytes;
    }

    /// <summary>按 PDU 预算把请求项切片，保持原有的点位顺序。</summary>
    private static IEnumerable<List<(PointRef Point, S7ReadItem Item)>> Batch(
        List<(PointRef Point, S7ReadItem Item)> items, int budget)
    {
        var chunk = new List<(PointRef, S7ReadItem)>();
        var used = 0;

        foreach (var entry in items)
        {
            var need = ItemBytes(entry.Item);
            if (chunk.Count > 0 && used + need > budget)
            {
                yield return chunk;
                chunk = new List<(PointRef, S7ReadItem)>();
                used = 0;
            }

            chunk.Add(entry);
            used += need;
        }

        if (chunk.Count > 0) yield return chunk;
    }

    /// <summary>
    /// 请求超过协商出的 PDU 长度时提前失败。正常路径不会走到这里——读请求已按 PDU
    /// 切过片；能超的只有「单个点位本身就装不下」。不靠 PLC 回错误：有些型号对
    /// 超长请求直接不回，运维看到的会是「网络慢」，而不是「这个点位太大」。
    /// </summary>
    private void GuardPduSize(byte[] s7pdu, string pointId)
    {
        if (s7pdu.Length <= _pduSize) return;

        throw DriverException.ProtocolError(Protocol, "encode",
            $"write of '{pointId}' needs {s7pdu.Length} bytes but the PLC negotiated {_pduSize}");
    }

    // ── 会话 ────────────────────────────────────────────────────────────

    private async Task EnsureSessionAsync(CancellationToken ct)
    {
        if (_stream is { IsOpen: true }) return;

        await CloseStreamAsync().ConfigureAwait(false);

        var stream = await ByteStreams.OpenAsync(_basics.ToChannel(), ct).ConfigureAwait(false);
        _stream = stream;

        try
        {
            await HandshakeAsync(stream, ct).ConfigureAwait(false);
            _connected = true;
        }
        catch
        {
            // 握手失败必须把流关掉：留着一条「TCP 通但会话没建」的连接，
            // 下一轮会以为可以复用，错误就从「连接失败」退化成各种莫名其妙的协议错。
            await CloseStreamAsync().ConfigureAwait(false);
            throw;
        }
    }

    private async Task HandshakeAsync(IByteStream stream, CancellationToken ct)
    {
        var connect = Cotp.BuildConnectRequest(_basics.Rack, _basics.Slot);
        await stream.WriteAsync(connect, ct).ConfigureAwait(false);

        var confirmFrame = await ReadFrameAsync(stream, ct).ConfigureAwait(false);
        var cotp = Tpkt.Payload(confirmFrame);
        Cotp.ExpectConnectConfirm(cotp);

        var tpdu = Cotp.NegotiatedTpduSize(cotp);
        if (tpdu > 0 && tpdu < S7Constants.PduSmall)
            throw DriverException.Unsupported(Protocol, "connect",
                $"PLC only accepts {tpdu}-byte TPDUs, the S7 minimum is {S7Constants.PduSmall}");

        var setup = S7Setup.BuildRequest(NextReference(), (ushort)_basics.RequestedPdu);
        await stream.WriteAsync(Cotp.BuildData(setup), ct).ConfigureAwait(false);

        var setupFrame = await ReadFrameAsync(stream, ct).ConfigureAwait(false);
        var setupPdu = S7Frame.Parse(Cotp.ExpectData(Tpkt.Payload(setupFrame)));

        // 以 PLC 给的值为准而不是请求值：请求 960、PLC 只支持 240 时按 960 组帧会被判成协议错。
        _pduSize = S7Setup.ParseResponse(setupPdu);
    }

    private async Task<byte[]> RoundTripAsync(byte[] s7pdu, CancellationToken ct)
    {
        var stream = _stream ?? throw DriverException.Connection(Protocol, "write", "connection is not open");

        await stream.WriteAsync(Cotp.BuildData(s7pdu), ct).ConfigureAwait(false);
        var frame = await ReadFrameAsync(stream, ct).ConfigureAwait(false);
        return Cotp.ExpectData(Tpkt.Payload(frame)).ToArray();
    }

    /// <summary>读一条完整的 TPKT 帧：先读 4 字节头算长度，再读剩余部分。</summary>
    private static async Task<byte[]> ReadFrameAsync(IByteStream stream, CancellationToken ct)
    {
        var header = new byte[S7Constants.TpktHeaderLength];
        await stream.ReadExactlyAsync(header, ct).ConfigureAwait(false);

        var total = Tpkt.TotalLength(header);
        if (total is < 7 or > 8192)
            throw DriverException.ProtocolError(Protocol, "read", $"implausible TPKT length {total}");

        var frame = new byte[total];
        header.CopyTo(frame, 0);
        if (total > header.Length)
            await stream.ReadExactlyAsync(frame.AsMemory(header.Length), ct).ConfigureAwait(false);

        return frame;
    }

    private async Task CloseStreamAsync()
    {
        _connected = false;

        var stream = Interlocked.Exchange(ref _stream, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }
    }

    // ── 映射 ────────────────────────────────────────────────────────────

    private static SnetData.AddressValue ToAddressValue(RawSample sample)
        => new(ToSnetQuality(sample.Quality), sample.Value, null, sample.Error)
        {
            AddressName = sample.PointId,
        };

    /// <summary>
    /// 引擎侧 6 态 <c>QualityType</c> → Snet 的 <c>QualityType</c>。Normal / DataTypeError
    /// 原样保留，其余一律收敛到 <c>Exception</c>：这样「点表配错」不会和「设备离线」
    /// 一起参与熔断，而 None/Parse* 这些南向没有的档不会漏进采集结果。
    /// </summary>
    private static SnetEnum.QualityType ToSnetQuality(QualityType quality) => quality switch
    {
        QualityType.Normal => SnetEnum.QualityType.Normal,
        QualityType.DataTypeError => SnetEnum.QualityType.DataTypeError,
        _ => SnetEnum.QualityType.Exception,
    };

    private static SnetData.AddressValue Bad(string name, SnetEnum.QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };
}