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
/// Siemens Fetch/Write 主站驱动（Snet <c>IDaq</c> 形态）。
///
/// 与 <see cref="S7Daq"/> 的关系：**完全独立的一条链路**。Fetch/Write 没有 TPKT、没有
/// COTP、没有 S7 头、没有握手、没有 PDU 引用号——16 字节定长头直接落在 TCP 上，
/// 连上就能发读写帧。所以这里没有 <c>HandshakeAsync</c>，也没有 PDU 预算切片。
///
/// 它存在的理由：老 S7-300/400 + CP343-1/CP443-1 上的 S7comm 是**被动连接**
/// （只做 server，拒绝 COTP 连接请求），<see cref="S7Daq"/> 连不上；Fetch/Write 是
/// 这类现场唯一的接法。
///
/// 三条线上约束决定了实现形态：
/// <list type="number">
/// <item><b>严格一问一答</b>：帧里没有序号（偏移 3 恒为 0x01），并发发帧必然错位。
///       所以每个实例一条流、逐帧串行。</item>
/// <item><b>应答数据段长度必须从已发请求推导</b>：应答头里没有数据长度字段
///       （偏移 12–13 在应答里是 free）。拿错倍率（DB 的字 vs M/I/Q 的字节）会粘帧或截断。</item>
/// <item><b>一帧一个地址</b>：协议没有多子项能力，所以读侧把**相邻且地址连续**的点位
///       并成一个窗口（<see cref="BuildWindows"/>）——这是这条协议上唯一的效率杠杆。</item>
/// </list>
///
/// 明确不支持（配置校验或运行期明确报错，不静默降级）：
/// T/C 区（ORG ID 未在官方文档中定义）、位写原子化（协议无原子位写，读-改-写非原子）、
/// ISO/ISO-on-TCP 承载（只做普通 TCP）。
/// </summary>
public sealed class FetchWriteDaq : DaqAbstract<FetchWriteDaq, FetchWriteBasics>
{
    private const string Protocol = FetchWriteBasics.Protocol;

    private readonly FetchWriteBasics _basics;

    private IByteStream? _stream;
    private bool _connected;

    /// <summary>供 <c>InstanceAsync</c> 的 <c>new()</c> 约束使用；实际实例由带参构造创建。</summary>
    public FetchWriteDaq() : this(new FetchWriteBasics()) { }

    public FetchWriteDaq(FetchWriteBasics basics) => _basics = basics ?? new FetchWriteBasics();

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await EnsureSessionAsync(token).ConfigureAwait(false);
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

        // 会话没建起来（含连接被拒）：这一轮读根本没发生。返回 Status=false，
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

        var items = new List<ReadItem>(points.Count);
        foreach (var point in points)
        {
            try
            {
                items.Add(ToReadItem(point));
            }
            catch (DriverException ex)
            {
                // 地址错（T/C、DB 奇数偏移、位号越界）是「点位配错了」，逐点标坏，
                // 不拖垮同一轮里的其它点。
                result[point.Id] = Bad(point.Id, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
            }
            catch (Exception ex)
            {
                result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        var linkFailures = 0;
        string? linkError = null;

        foreach (var window in BuildWindows(items))
        {
            var first = window[0];

            // 一帧 = 一个窗口。单点窗口直接用点位自己的地址（bool 只取所在字节/字）；
            // 多点窗口用覆盖 [start, end) 的合成地址，读回后按偏移切片。
            var windowAddress = window.Count == 1
                ? first.Address
                : first.Address with { Bit = -1 };
            var byteCount = window.Count == 1
                ? first.ByteCount
                : window[^1].Address.ByteOffset + window[^1].ByteCount - first.Address.ByteOffset;

            try
            {
                var request = FetchWriteFrame.BuildRequest(
                    FetchWriteConstants.OpFetch, windowAddress, windowAddress.EncodeLength(byteCount));

                var data = await RoundTripAsync(
                    request, FetchWriteConstants.OpFetchAck, byteCount, token).ConfigureAwait(false);

                foreach (var item in window)
                {
                    var slice = data.AsSpan(item.Address.ByteOffset - first.Address.ByteOffset, item.ByteCount);
                    result[item.Point.Id] = ToAddressValue(Decode(
                        item.Point, item.Address, item.ByteCount, item.IsBit, slice.ToArray()));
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
                    linkFailures += window.Count;
                    linkError ??= ex.Message;
                    await CloseStreamAsync().ConfigureAwait(false);
                }

                foreach (var item in window)
                    result[item.Point.Id] = Bad(item.Point.Id, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
            }
            catch (Exception ex)
            {
                foreach (var item in window)
                    result[item.Point.Id] = Bad(item.Point.Id, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        // 所有可发帧的点都栽在链路级：这一轮读根本没发生。返回 Status=false 交上层重试，
        // 而不是把每个点记成坏值（那会污染缓存、误导界面）。
        if (items.Count > 0 && linkFailures == items.Count)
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
            FetchWriteAddress? addr = null;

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

                addr = FetchWriteAddress.Parse(point.Address, Protocol);
                await WritePointAsync(point, addr.Value, value, token).ConfigureAwait(false);

                result[name] = new SnetData.AddressValue(
                    SnetEnum.QualityType.Normal, write.Value, null, null)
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

                result[name] = Bad(name, ToSnetQuality(QualityMap.From(ex.Kind)),
                    WithBoundaryHint(ex, addr));
            }
            catch (Exception ex)
            {
                result[name] = Bad(name, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    /// <summary>
    /// 官方明示的例外：M/I/Q 的 WRITE 越界时 PLC **不回错误码，直接断 TCP**。
    /// 不补这句提示，现场看到的只是「莫名断线」，会去查网络而不是查点表。
    /// </summary>
    private static string WithBoundaryHint(DriverException ex, FetchWriteAddress? addr)
    {
        if (ex.Kind is not (ErrorKind.Connection or ErrorKind.Timeout)) return ex.Message;
        if (addr is not { } a || a.IsWordArea) return ex.Message;

        return ex.Message +
               " (a WRITE beyond the M/I/Q area boundary makes the PLC drop the TCP connection " +
               "without an error code; check the offset and length)";
    }

    private async Task WritePointAsync(
        PointRef point, FetchWriteAddress address, DataValue value, CancellationToken ct)
    {
        if (point.DataType == DataType.Bool)
        {
            if (!address.IsBit)
                throw DriverException.Address(Protocol, "encode",
                    $"{address.Describe()}: writing a bool needs a bit (0..7)");

            await WriteBitAsync(address, value.AsBool(), ct).ConfigureAwait(false);
            return;
        }

        if (address.IsBit)
            throw DriverException.Address(Protocol, "encode",
                $"{address.Describe()}: a bit address can only be written as bool");

        var byteCount = Math.Max(1, point.ByteLength);
        GuardArea(address, byteCount);

        var bytes = ValueCodec.Encode(value, point.DataType, point.ByteOrder, Math.Max(1, byteCount / 2));
        if (bytes.Length != byteCount)
            throw DriverException.ProtocolError(Protocol, "encode",
                $"{address.Describe()}: encoded {bytes.Length} byte(s) for a {byteCount}-byte point");

        var request = FetchWriteFrame.BuildRequest(
            FetchWriteConstants.OpWrite, address, address.EncodeLength(byteCount), bytes);

        await RoundTripAsync(request, FetchWriteConstants.OpWriteAck, 0, ct).ConfigureAwait(false);
    }

    /// <summary>
    /// 位写 = 读-改-写。协议线路层没有位寻址，这是唯一的做法，**且非原子**：
    /// 同一字节上并发的位写会互相覆盖。临界场景应把整字节/整字规划成一个点位。
    /// </summary>
    private async Task WriteBitAsync(FetchWriteAddress address, bool on, CancellationToken ct)
    {
        // DB 读所在字（2 字节），M/I/Q 读所在字节（1 字节）。
        var byteCount = address.IsWordArea ? 2 : 1;

        var read = FetchWriteFrame.BuildRequest(
            FetchWriteConstants.OpFetch, address, address.EncodeLength(byteCount));
        var data = await RoundTripAsync(
            read, FetchWriteConstants.OpFetchAck, byteCount, ct).ConfigureAwait(false);

        var index = address.IsWordArea ? address.ByteOffset % 2 : 0;
        if (data.Length <= index)
            throw DriverException.ProtocolError(Protocol, "write",
                $"{address.Describe()}: read-modify-write got {data.Length} byte(s), need index {index}");

        var mask = (byte)(1 << address.Bit);
        if (on) data[index] |= mask;
        else data[index] &= (byte)~mask;

        var write = FetchWriteFrame.BuildRequest(
            FetchWriteConstants.OpWrite, address, address.EncodeLength(byteCount), data);
        await RoundTripAsync(write, FetchWriteConstants.OpWriteAck, 0, ct).ConfigureAwait(false);
    }

    public override Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult(
            "siemens-fetch-write 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult(
            "siemens-fetch-write 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult(
            "siemens-fetch-write 无底层对象", null));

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
    /// 一个点位 → (地址, 请求字节数, 是否位访问)。
    ///
    /// bool 的长度**不用** <see cref="PointRef.ByteLength"/>：它对 bool 是 2（一个寄存器），
    /// 但 M/I/Q 的位只需读所在字节（1 字节），照 2 读会多读一个字节、还可能越过区边界。
    /// </summary>
    private static ReadItem ToReadItem(PointRef point)
    {
        var address = FetchWriteAddress.Parse(point.Address, Protocol);

        if (point.DataType == DataType.Bool)
        {
            if (!address.IsBit)
                throw DriverException.Address(Protocol, "encode",
                    $"{address.Describe()}: bool points need a bit (0..7), or use a byte/word type");

            return new ReadItem(point, address, address.IsWordArea ? 2 : 1, true);
        }

        // 位访问但类型不是 bool：一位读回来只能是布尔，没有别的解释。
        if (address.IsBit)
            throw DriverException.Address(Protocol, "encode",
                $"{address.Describe()}: a bit address requires dataType bool, got {point.DataType}");

        var byteCount = Math.Max(1, point.ByteLength);
        GuardArea(address, byteCount);

        return new ReadItem(point, address, byteCount, false);
    }

    /// <summary>一个待读点位在窗口里的位置。<paramref name="ByteCount"/> 是它自己需要的字节数。</summary>
    private sealed record ReadItem(PointRef Point, FetchWriteAddress Address, int ByteCount, bool IsBit);

    /// <summary>
    /// 把相邻且地址连续的点位并成一个窗口（= 一帧）。
    ///
    /// Fetch/Write 没有多子项能力，一帧只能读一个地址段；窗口合并是这条协议上唯一的
    /// 效率杠杆——20 个连续的点从 20 个来回降到 1 个。
    ///
    /// 三条不合并的理由：
    /// <list type="bullet">
    /// <item><b>区或 DB 不同</b>：一帧只有一个 ORG ID 与 DBNR，跨区合并根本表达不出来。</item>
    /// <item><b>地址不连续</b>：合起来会把中间那段也读回来。读本身无害，但一帧的错误码
    ///       会从「这个点越界」放大成「整段越界」，把好点也标坏。</item>
    /// <item><b>有点是位访问</b>：位读只取所在字节/字，并进长窗口会多读几十字节，
    ///       且位点常常跳着配（M:0.1 / M:0.5 / M:1.2），合并收益低、放大风险高。</item>
    /// </list>
    ///
    /// 只在**列表相邻**的点之间合并（不重排点位）：重排会让「第几个点」与「第几次读」
    /// 脱钩，日志与抓包就对不上了。
    /// </summary>
    private static List<List<ReadItem>> BuildWindows(List<ReadItem> items)
    {
        var windows = new List<List<ReadItem>>();
        var current = new List<ReadItem>();

        foreach (var item in items)
        {
            var joins = current.Count > 0
                && !item.IsBit
                && !current[0].IsBit
                && current[0].Address.Org == item.Address.Org
                && current[0].Address.Db == item.Address.Db
                && item.Address.ByteOffset == current[^1].Address.ByteOffset + current[^1].ByteCount
                && Span(item, current) <= FetchWriteConstants.MaxDataBytes;

            if (joins)
            {
                current.Add(item);
                continue;
            }

            if (current.Count > 0) windows.Add(current);
            current = new List<ReadItem> { item };
        }

        if (current.Count > 0) windows.Add(current);
        return windows;
    }

    /// <summary>窗口加入 <paramref name="item"/> 后的总字节数。</summary>
    private static int Span(ReadItem item, List<ReadItem> window)
        => item.Address.ByteOffset + item.ByteCount - window[0].Address.ByteOffset;

    /// <summary>
    /// DB 区按字寻址：字节偏移与字节长度都必须是偶数。**不自动对齐**——补 0 凑偶会让
    /// 接收侧按「字段 × 2」多拿一个字节，是静默错值，比直接报错难查得多。
    /// </summary>
    private static void GuardArea(FetchWriteAddress address, int byteCount)
    {
        if (byteCount > FetchWriteConstants.MaxDataBytes)
            throw DriverException.Address(Protocol, "encode",
                $"{address.Describe()}: {byteCount} bytes exceed the " +
                $"{FetchWriteConstants.MaxDataBytes}-byte protocol limit");

        if (!address.IsWordArea) return;

        if (address.ByteOffset % 2 != 0)
            throw DriverException.Address(Protocol, "encode",
                $"{address.Describe()}: the DB area is word-addressed, so the byte offset must be even " +
                "(use a bit address to touch a single byte)");

        if (byteCount % 2 != 0)
            throw DriverException.Address(Protocol, "encode",
                $"{address.Describe()}: the DB length field is in words, so the byte count must be even " +
                $"({byteCount} bytes requested)");
    }

    private static RawSample Decode(
        PointRef point, FetchWriteAddress address, int byteCount, bool isBit, byte[] data)
    {
        if (isBit)
        {
            // DB 读的是所在字（2 字节），目标字节是 offset % 2；M/I/Q 读的就是所在字节。
            var index = address.IsWordArea ? address.ByteOffset % 2 : 0;
            if (data.Length <= index)
                throw DriverException.ProtocolError(Protocol, "read",
                    $"{address.Describe()}: got {data.Length} byte(s), need index {index}");

            var on = (data[index] & (1 << address.Bit)) != 0;
            return new RawSample(point.Id, DataValue.Boolean(on), QualityType.Normal, null);
        }

        if (data.Length < byteCount)
            throw DriverException.ProtocolError(Protocol, "read",
                $"{address.Describe()}: got {data.Length} byte(s), expected {byteCount}");

        var value = ValueCodec.Decode(data.AsSpan(0, byteCount), point.DataType, point.ByteOrder,
            point.IsArray ? point.Elements : 1);

        return new RawSample(point.Id, value, QualityType.Normal, null);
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
            // 没有握手，但「TCP 通了」不等于「CP 启用了 Fetch/Write」——首帧无响应
            // 正是这个配置项没开的典型现象。读一个字节（M:0）确认整条读路径是通的。
            var probe = FetchWriteAddress.Parse("M:0", Protocol);
            var request = FetchWriteFrame.BuildRequest(
                FetchWriteConstants.OpFetch, probe, probe.EncodeLength(1));

            await RoundTripAsync(request, FetchWriteConstants.OpFetchAck, 1, ct).ConfigureAwait(false);
            _connected = true;
        }
        catch
        {
            // 探活失败必须把流关掉：留着一条「TCP 通但读不了」的连接，下一轮会以为
            // 可以复用，错误就从「连接失败」退化成各种莫名其妙的协议错。
            await CloseStreamAsync().ConfigureAwait(false);
            throw;
        }
    }

    /// <summary>
    /// 一问一答：发请求 → 读 16 字节头 → 按**已发请求**推导的数据长度读剩余。
    ///
    /// 先只读头再决定要不要读数据段，是因为出错帧仍是 16 字节、没有数据段；
    /// 若按请求长度硬读，出错时会卡在等一段永远不会来的字节上（现象是超时，不是错误码）。
    /// </summary>
    private async Task<byte[]> RoundTripAsync(
        byte[] request, byte expectedOp, int expectedDataBytes, CancellationToken ct)
    {
        var stream = _stream ?? throw DriverException.Connection(Protocol, "write", "connection is not open");

        await stream.WriteAsync(request, ct).ConfigureAwait(false);

        var header = new byte[FetchWriteConstants.HeaderLength];
        await stream.ReadExactlyAsync(header, ct).ConfigureAwait(false);

        var head = FetchWriteFrame.ParseResponse(header, expectedOp, 0, Protocol);
        if (!head.Ok)
            throw DriverException.ProtocolError(Protocol, "read",
                $"{FetchWriteConstants.DescribeError(head.ErrorCode)} (error code {head.ErrorCode})");

        if (expectedDataBytes == 0) return Array.Empty<byte>();

        var data = new byte[expectedDataBytes];
        await stream.ReadExactlyAsync(data, ct).ConfigureAwait(false);
        return data;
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
