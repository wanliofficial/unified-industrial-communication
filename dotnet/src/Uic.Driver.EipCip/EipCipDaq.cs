using System.Buffers.Binary;
using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.EipCip;

/// <summary>
/// EtherNet/IP + CIP（罗克韦尔 / Allen-Bradley 及兼容设备）显式信息主站驱动，Snet <c>IDaq</c> 形态。
///
/// 传输面：TCP 44818 上先 RegisterSession 拿会话句柄。缺省走 SendRRData（Class 3 unconnected +
/// UCMM）；配置 <c>transport=connected</c> 时再 ForwardOpen/LargeForwardOpen 协商连接，此后显式
/// 请求走 SendUnitData（地址项带真实 O→T CID、数据项带自增序号）。另有一条 UDP 2222 的裸 CIP 路径
/// （本项目的 UCMM 约定，无需会话即可读一点）。两种方言（ControlLogix 符号标签 / PLC-5 文件地址）
/// 在 <see cref="EipAddress"/> 里收敛成统一的 <see cref="EipTarget"/>，驱动不关心差异。
///
/// 批量：不同标签按协商包阈值打进 MultipleService(0x0A)；同一标签的多点位合并成一次读再各自切片。
/// 超 500 元素改走 ReadTagFragmented，位写走 ReadModifyWrite(0x4E)。UDT 读回的 0x02A0 句柄经
/// Template Object 解析成 <see cref="ValueStruct"/>。
///
/// 重连不在这里起线程：流断开后下一次读/写的 <see cref="EnsureSessionAsync"/> 懒重建，
/// 退避与调度由引擎 <c>Uic.Engine.DeviceActor</c> / <c>ScheduleMath.Backoff</c> 统一负责。
/// </summary>
public sealed class EipCipDaq : DaqAbstract<EipCipDaq, EipCipBasics>
{
    public const string TransportUnconnected = "unconnected";
    public const string TransportConnected = "connected";

    private string Protocol => _basics.ProtocolName;

    /// <summary>CIP “带句柄的结构体”类型码：值区前 2 字节是模板句柄，其后是 UDT 字节。</summary>
    private const ushort StructWithHandle = 0x02A0;

    /// <summary>Logix Template Object：UDT 模板从它读取。</summary>
    private const int TemplateClassId = 0x6C;

    private readonly EipCipBasics _basics;
    private readonly CipStructTemplateCache _templates = new();
    private IByteStream? _stream;   // TCP 显式信息（SendRRData / SendUnitData）
    private IByteStream? _udp;      // UDP 裸 CIP（UCMM）
    private uint _sessionHandle;
    private bool _connected;
    private long _roundTrips;

    // 连接传输状态：仅在 transport=connected 且 ForwardOpen 成功后有效。
    private ForwardOpenResult _connection;
    private int _sequence;          // SendUnitData 序号，Interlocked 自增（低 16 位即 wire sequence）
    private int _packetBytes;       // 协商包阈值：批量打包/分片分组的上限

    public EipCipDaq() : this(new EipCipBasics()) { }

    public EipCipDaq(EipCipBasics basics) => _basics = basics ?? new EipCipBasics();

    public long RoundTrips => Interlocked.Read(ref _roundTrips);

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await EnsureSessionAsync(token).ConfigureAwait(false);

            // 探活走 Identity 的 GetAttributesAll：一条真正进 CIP 的读，能同时确认
            // RegisterSession、（连接时）ForwardOpen、封装、CIP 路由与响应拆解都通。
            var reply = await SendAsync(
                CipMessage.BuildGetAttributesAll(1, 1), token).ConfigureAwait(false);
            if (!reply.IsOk)
                throw CipStatus.ToException(reply.Status, "probe");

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
        // Off 幂等：上层关链路、超时清理、重连前都可能各调一次。
        await UnregisterAsync(token).ConfigureAwait(false);
        await CloseStreamAsync().ConfigureAwait(false);
        await CloseUdpAsync().ConfigureAwait(false);
        return SnetData.OperateResult.CreateSuccessResult("off");
    }

    public override Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
        => Task.FromResult(_connected
            ? SnetData.OperateResult.CreateSuccessResult("connected")
            : SnetData.OperateResult.CreateFailureResult("disconnected"));

    // ── 读 ──────────────────────────────────────────────────────────────

    /// <summary>
    /// 一个 MultipleService 批次：组内共享，设备拒绝 0x0A 时整批一起降级单读。
    /// 回包也按批次缓存——同一批的每个组只切自己那一条，整批只发一帧。
    /// </summary>
    private sealed class ReadBatch
    {
        public byte[] Cip { get; set; } = Array.Empty<byte>();
        public bool Rejected { get; set; }
        public IReadOnlyList<EmbeddedReply>? Replies { get; set; }
    }

    /// <summary>一次合并读：同一标签/对象的多个点位共享一条（或一批）请求的结果。</summary>
    private sealed class ReadGroup
    {
        public ReadGroup(EipTarget target, int elements, List<ReadPlan> members)
        {
            Target = target;
            Elements = elements;
            Members = members;
        }

        public EipTarget Target { get; }
        public int Elements { get; }
        public List<ReadPlan> Members { get; }

        /// <summary>非 null 表示本组要并入 MultipleService 批次。</summary>
        public ReadBatch? Batch { get; set; }
        public int BatchIndex { get; set; }

        public ReadResult Result { get; set; }
        public string? Error { get; set; }
        public ErrorKind FailureKind { get; set; } = ErrorKind.Protocol;
        public bool LinkFailure { get; set; }
    }

    public override async Task<SnetData.OperateResult> ReadAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        var points = CollectPoints(address);
        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        if (points.Count == 0)
            return SnetData.OperateResult.CreateSuccessResult("ok", result);

        // 逐点先解析地址与元素数：地址错/超限/类型不可编码的点在发帧前拦下，
        // 逐点标坏，不连累同名好点。
        var plans = new List<ReadPlan>(points.Count);
        foreach (var point in points)
        {
            if (!TryPlan(point, out var plan, out var error))
            {
                result[point.Id] = Bad(point.Id, QualityType.DataTypeError, error);
                continue;
            }

            plans.Add(plan);
        }

        // 同一标签/对象的多点位合并成一次读：不同标签无法合成一条 ReadTag，但重复引用
        // 同一标签（或同一数组的不同前缀）没必要各发一帧——读出最大元素数后各自切片。
        var groups = plans
            .GroupBy(p => GroupKey(p.Target), StringComparer.Ordinal)
            .Select(g =>
            {
                var elements = g.Max(p => p.Elements);
                return new ReadGroup(g.First().Target with { Elements = elements }, elements, g.ToList());
            })
            .ToList();

        if (groups.Count == 0)
            return SnetData.OperateResult.CreateSuccessResult("ok", result);

        // 首次直读（未经 On）也要建会话：会话只在 On/Read/Write 建，漏掉会让「直接 Read
        // 一台新设备」这条最常见的路径永久拿到 Connection 失败。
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

        // 多个不同标签按协商包阈值打进 MultipleService(0x0A)。单个批次只有一组时
        // 走单读：既省一层封装，也保留既有回环语义（从站不必为单标签支持 0x0A）。
        PackBatches(groups);

        foreach (var group in groups)
        {
            try
            {
                group.Result = await ReadGroupDispatchAsync(group, token).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex) when (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
            {
                // 链路级失败：主动拆流，保证下一次读一定重建会话。
                group.LinkFailure = true;
                group.Error = ex.Message;
                group.FailureKind = ex.Kind;
                await CloseStreamAsync().ConfigureAwait(false);
            }
            catch (DriverException ex)
            {
                // 点级失败（CIP status 0x05 → Address 等）：整组 (同一标签) 落对应质量。
                group.Error = ex.Message;
                group.FailureKind = ex.Kind;
            }
            catch (Exception ex)
            {
                group.Error = ex.Message;
                group.FailureKind = ErrorKind.Protocol;
            }
        }

        // 逐组回写点位：结构体以 ValueStruct 原样落到 ResultValue（不塞进标量 DataValue），
        // 标量/数组仍按 DecodePoint 的切片与类型码交叉校验。
        foreach (var group in groups)
        {
            foreach (var plan in group.Members)
            {
                if (group.LinkFailure || group.Result.ValueBytes.IsEmpty)
                {
                    result[plan.Point.Id] = Bad(plan.Point.Id,
                        QualityMap.From(group.FailureKind), group.Error ?? "read failed");
                    continue;
                }

                try
                {
                    if (group.Result.Struct is { } vs)
                    {
                        result[plan.Point.Id] = new SnetData.AddressValue(
                            QualityType.Normal, vs, null, null) { AddressName = plan.Point.Id };
                    }
                    else
                    {
                        result[plan.Point.Id] = ToAddressValue(DecodePoint(plan, group.Result, Protocol));
                    }
                }
                catch (DriverException ex)
                {
                    result[plan.Point.Id] = Bad(plan.Point.Id, QualityMap.From(ex.Kind), ex.Message);
                }
                catch (Exception ex)
                {
                    result[plan.Point.Id] = Bad(plan.Point.Id, QualityType.Exception, ex.Message);
                }
            }
        }

        // 所有分组都栽在链路级：这一轮读根本没发生，返回 Status=false 交上层重试，
        // 而不是把每个点记成坏值（那会污染缓存、误导界面）。
        if (groups.Count > 0 && groups.All(g => g.LinkFailure))
            return SnetData.OperateResult.CreateFailureResult(groups[0].Error ?? "read failed");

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

                // 用这次请求的地址名覆盖 Id：协议地址名会与内部 Id 分家。
                var point = write.Point with { Id = name };

                if (!EipAddress.TryParse(_basics.Dialect, point.AddressName, out var target, out var error))
                    throw DriverException.Address(Protocol, "write", error);

                if (target.Kind == EipKind.Object)
                    throw DriverException.Unsupported(Protocol, "write",
                        $"{point.AddressName}: writing object attributes (SetAttributeSingle) is not supported in v1");

                // 结构体整体写：值直接是 ValueStruct（不经过 ToDataValue），模板从读回的
                // 0x02A0 句柄解析，不猜 UDT 布局。
                if (write.Value is ValueStruct structValue)
                {
                    if (!_basics.SupportsStructTemplates)
                        throw DriverException.Unsupported(Protocol, "write",
                            $"{point.AddressName}: Omron UDT struct write is not supported in v1 " +
                            "(NJ/NX does not expose the Logix template object)");
                    await WriteStructAsync(point, target, structValue, token).ConfigureAwait(false);
                    result[name] = new SnetData.AddressValue(QualityType.Normal, structValue, null, null)
                    {
                        AddressName = name,
                    };
                    continue;
                }

                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                                "write value is empty");

                if (point.DataType.ElementType() == DataType.String)
                    throw DriverException.Unsupported(Protocol, "write",
                        $"CIP STRING is a structure; v1 does not write fixed-width strings ({point.AddressName})");

                if (target.Elements > 1 && point.Elements > 1 && target.Elements != point.Elements)
                    throw DriverException.Address(Protocol, "write",
                        $"{point.AddressName} declares {target.Elements} elements but the point count is " +
                        $"{point.Elements}; they must agree (or drop the [n])");

                var elements = Math.Max(target.Elements, point.Elements);

                // 欧姆龙画像：单标签写字节上限。超限走 WriteTagFragmented（0x53）按字节切块，
                // 每片仍 ≤ 上限——不静默塞进一条超长请求（设备侧会回 0x03/0x06，现场很难定位），
                // 也不直接拒绝（CIP 本来就用 byteOffset 分片写，这是协议内的合法路径）。
                var width = CipTypes.SizeOf(point.DataType.ElementType());
                var payload = EncodeValue(point, value, elements);

                // 位写（Tag.0 / Tag.7）：不能把整个 DINT 覆盖成 0/1，用 0x4E MaskedWrite
                // 只改目标位。宿主按 DINT（4 字节）口径构造 AND/OR 掩码。
                if (point.DataType.ElementType() == DataType.Bool && elements == 1 &&
                    TryBitAddress(target, out var host, out var bit))
                {
                    var andBytes = new byte[4];
                    var orBytes = new byte[4];
                    BinaryPrimitives.WriteUInt32LittleEndian(andBytes, ~(1u << bit));
                    BinaryPrimitives.WriteUInt32LittleEndian(orBytes, value.AsBool() ? (1u << bit) : 0u);

                    var cip = CipMessage.BuildMaskedWrite(host, DataType.Int, andBytes, orBytes);
                    var reply = await SendAsync(cip, token).ConfigureAwait(false);
                    if (!reply.IsOk) throw CipStatus.ToException(reply.Status, "masked_write");
                }
                else if (elements > MaxWriteElementsFor(width))
                {
                    await WriteFragmentedAsync(target, point, payload, elements, token).ConfigureAwait(false);
                }
                else
                {
                    // 元素路径写（Tag.Member）由 CipPath.Symbolic 的点号分段处理，无需特殊分支。
                    var cip = CipMessage.BuildWriteTag(
                        target with { Elements = elements }, point.DataType, payload, elements);
                    var reply = await SendAsync(cip, token).ConfigureAwait(false);
                    if (!reply.IsOk) throw CipStatus.ToException(reply.Status, "write_tag");
                }

                result[name] = new SnetData.AddressValue(QualityType.Normal, value, null, null)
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
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult(
            "ethernet-ip-cip 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ethernet-ip-cip 无底层对象", null));

    // ── UCMM（UDP 裸 CIP）────────────────────────────────────────────────

    /// <summary>
    /// 发一条裸 CIP 报文到 UDP 端口并收裸 CIP 响应（本项目的 UCMM 路径：无 24 字节封装头、
    /// 无会话句柄）。公开给回环用例直接验证「不建会话也能读一点」这条路径。
    /// </summary>
    public async Task<CipReply> SendUcmmAsync(byte[] cip, CancellationToken token = default)
    {
        var stream = await EnsureUdpAsync(token).ConfigureAwait(false);
        await stream.WriteAsync(cip, token).ConfigureAwait(false);

        var buffer = new byte[UdpByteStream.MaxDatagram];
        using var cts = CancellationTokenSource.CreateLinkedTokenSource(token);
        cts.CancelAfter(_basics.ConnectTimeout);

        int n;
        try
        {
            n = await stream.ReadAsync(buffer, cts.Token).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (!token.IsCancellationRequested)
        {
            await CloseUdpAsync().ConfigureAwait(false);
            throw DriverException.Timeout(Protocol, "ucmm",
                $"no UCMM reply within {_basics.ConnectTimeout.TotalMilliseconds:0}ms");
        }

        Interlocked.Increment(ref _roundTrips);
        return CipMessage.ParseReply(buffer.AsSpan(0, n));
    }

    // ── 读分组 ──────────────────────────────────────────────────────────

    private readonly record struct ReadPlan(PointRef Point, EipTarget Target, int Elements);

    /// <summary>
    /// 一条读请求的回包：<see cref="TypeCode"/> 为 null 表示对象属性读——属性回包不带类型码，
    /// 类型由点位声明决定；标签读的回包必带 2 字节类型码。
    /// <see cref="Struct"/> 非 null 表示这是 0x02A0 结构体，值以 <see cref="ValueStruct"/> 承载。
    /// </summary>
    private readonly record struct ReadResult(
        ushort? TypeCode, ReadOnlyMemory<byte> ValueBytes,
        ValueStruct? Struct = null, ushort StructHandle = 0);

    /// <summary>
    /// 逐点规划：解析地址、校验元素数与类型。任何一条不满足都在发帧前落成该点的
    /// address 错——把「点表写错」与「链路故障」分开，是驱动质量码的约定。
    /// </summary>
    private bool TryPlan(PointRef point, out ReadPlan plan, out string error)
    {
        plan = default;

        // 欧姆龙画像：UDT 结构体不走 Logix 模板对象（Class 0x6C），明确拒绝而不是假装能读。
        if (point.DataType == DataType.None && !_basics.SupportsStructTemplates)
        {
            error = $"{point.AddressName}: Omron UDT struct read is not supported in v1 " +
                    "(NJ/NX does not expose the Logix template object)";
            return false;
        }

        if (!EipAddress.TryParse(_basics.Dialect, point.AddressName, out var target, out error))
            return false;

        if (target.Kind == EipKind.Object)
        {
            if (target.Attribute <= 0)
            {
                error = $"{point.AddressName}: an object read needs an attribute " +
                        "(object:<class>:<instance>:<attribute>); GetAttributesAll structs are not decoded in v1";
                return false;
            }

            if (Math.Max(target.Elements, point.Elements) != 1)
            {
                error = $"{point.AddressName}: object attributes are single values; arrays are not supported";
                return false;
            }

            plan = new ReadPlan(point, target with { Elements = 1 }, 1);
            return true;
        }

        // 类型必须在发帧前就能映射成 CIP 类型码：STRING/BCD 之类的点位是配置错，
        // 不该先发一帧再回 0x09。结构体点位（DataType.None）由回包的类型码决定，这里不预映射。
        if (point.DataType != DataType.None && point.DataType.ElementType() != DataType.String)
        {
            try
            {
                CipTypes.CodeFor(point.DataType);
            }
            catch (DriverException ex)
            {
                error = ex.Message;
                return false;
            }
        }

        // 数组元素数两个来源：地址里的 [n] 与点位的 count。两者都给却不一致说明
        // 配置自相矛盾；只有一个给时以它为准。两种写法都读成「从元素 0 起 n 个元素」。
        if (target.Elements > 1 && point.Elements > 1 && target.Elements != point.Elements)
        {
            error = $"{point.AddressName} declares {target.Elements} elements but the point count is " +
                    $"{point.Elements}; they must agree (or drop the [n])";
            return false;
        }

        var elements = Math.Max(target.Elements, point.Elements);

        // 欧姆龙画像：单标签读字节上限。按点位元素类型换算，超限在发帧前拦下、逐点标坏。
        // 读用 ReadTag 不带 byteOffset（无法安全切分），故直接拒绝而非分片。
        if (_basics.MaxReadBytes > 0 && point.DataType != DataType.None &&
            point.DataType.ElementType() != DataType.String)
        {
            var width = CipTypes.SizeOf(point.DataType.ElementType());
            if (elements > MaxReadElementsFor(width))
            {
                error = $"{point.AddressName}: {elements} x {width}B exceeds the Omron single-tag " +
                        $"read limit ({_basics.MaxReadBytes}B)";
                return false;
            }
        }

        plan = new ReadPlan(point, target with { Elements = elements }, elements);
        return true;
    }

    /// <summary>
    /// 单标签读的元素上限：欧姆龙按字节上限（1000B）换算，其余沿用元素上限（500）。
    /// 超限的读在没有 MAX 协商前无法安全切分（ReadTag 不带 byteOffset），故在 <see cref="TryPlan"/>
    /// 里直接拒绝；这里只用于分片读的每片粒度。
    /// </summary>
    private int MaxReadElementsFor(int width)
        => _basics.MaxReadBytes > 0
            ? Math.Max(1, _basics.MaxReadBytes / Math.Max(1, width))
            : EipConstants.MaxReadElements;

    /// <summary>
    /// 单标签写的元素上限：欧姆龙按字节上限（1444B）换算，其余沿用元素上限（500）。
    /// 写可用 byteOffset 分片，故超限不拒绝、而是按此粒度切块发送。
    /// </summary>
    private int MaxWriteElementsFor(int width)
        => _basics.MaxWriteBytes > 0
            ? Math.Max(1, _basics.MaxWriteBytes / Math.Max(1, width))
            : EipConstants.MaxWriteElements;

    /// <summary>按协商包阈值把可打包的标签组切成 MultipleService 批次。</summary>
    private void PackBatches(List<ReadGroup> groups)
    {
        // CIP 报文预算：连接包大小是 CIP 有效载荷口径，MultipleService 自身要占 4B 头 +
        // 每内嵌项 2B byteCount；再留 8B 余量给路径/对齐的偏差。
        var budget = Math.Max(64, _packetBytes - 8);
        List<ReadGroup>? current = null;
        var currentSize = 0;

        foreach (var group in groups)
        {
            if (group.Target.Kind != EipKind.Tag ||
                group.Elements > EipConstants.MaxReadElements ||
                group.Elements <= 0)
                continue; // 对象属性读、超分片读：保持单读

            var embedded = CipMessage.BuildReadTag(group.Target, group.Elements);
            var cost = embedded.Length + 2; // +2 = MultipleService 的 byteCount 字段
            if (cost > budget)
                continue; // 单条就超阈值：单读（必要时由分片路径处理）

            if (current is not null && currentSize + cost + 4 > budget)
            {
                SealBatch(current);
                current = null;
                currentSize = 0;
            }

            current ??= new List<ReadGroup>();
            group.BatchIndex = current.Count;
            current.Add(group);
            currentSize += cost;
        }

        if (current is { Count: > 0 }) SealBatch(current);
    }

    private static void SealBatch(List<ReadGroup> batch)
    {
        if (batch.Count < 2) return; // 单组不打 0x0A：省一层封装、兼容只支持单读的从站

        var embedded = batch.Select(g => (ReadOnlyMemory<byte>)CipMessage.BuildReadTag(g.Target, g.Elements)).ToList();
        var shared = new ReadBatch { Cip = CipMessage.BuildMultipleService(embedded) };
        foreach (var g in batch) g.Batch = shared;
    }

    private async Task<ReadResult> ReadGroupDispatchAsync(ReadGroup group, CancellationToken token)
    {
        if (group.Batch is { } batch && !batch.Rejected)
        {
            IReadOnlyList<EmbeddedReply> replies;
            if (batch.Replies is { } cached)
            {
                // 同一批次的后续组：复用已发出的那一帧，不再重复整批请求。
                replies = cached;
            }
            else
            {
                try
                {
                    var reply = await SendAsync(batch.Cip, token).ConfigureAwait(false);
                    if (!reply.IsOk)
                    {
                        // 设备不支持/拒绝 0x0A：整批降级为逐标签单读，不让批量能力拖垮好点位。
                        batch.Rejected = true;
                        return await ReadGroupDirectAsync(group, token).ConfigureAwait(false);
                    }
                    batch.Replies = CipMessage.ParseMultipleServiceReply(reply.Data);
                }
                catch (DriverException) when (!token.IsCancellationRequested)
                {
                    batch.Rejected = true;
                    return await ReadGroupDirectAsync(group, token).ConfigureAwait(false);
                }
                replies = batch.Replies;
            }

            if (group.BatchIndex >= replies.Count)
                throw DriverException.ProtocolError(Protocol, "multiple_service",
                    $"batch reply has {replies.Count} items, missing index {group.BatchIndex}");

            var embedded = replies[group.BatchIndex];
            if (embedded.Status == 0x06)
            {
                // 0x06 partial transfer：从站拒绝批量，降级为单读（必要时再分片）。
                return await ReadGroupDirectAsync(group, token).ConfigureAwait(false);
            }
            if (embedded.Status != 0)
                throw CipStatus.ToException(embedded.Status, "read_tag");

            return await ToReadResultAsync(
                new CipReply(CipService.ReadTag | CipService.ReplyBit, 0, 0, embedded.Data), token)
                .ConfigureAwait(false);
        }

        return await ReadGroupDirectAsync(group, token).ConfigureAwait(false);
    }

    private async Task<ReadResult> ReadGroupDirectAsync(ReadGroup group, CancellationToken token)
    {
        try
        {
            return await ReadGroupAsync(group.Target, group.Elements, token).ConfigureAwait(false);
        }
        catch (DriverException ex) when (IsPartialTransfer(ex))
        {
            // 单读仍报 0x06：从站缓冲不足，改分片。宽度只在实际分片时才算——
            // 结构体等点位没有固定元素宽度，不该因为降级路径而提前抛错。
            var width = Math.Max(1, ValueCodec.ElementBytes(group.Members[0].Point.DataType));
            return await ReadGroupFragmentedAsync(group.Target, group.Elements, width, token).ConfigureAwait(false);
        }
    }

    private static bool IsPartialTransfer(DriverException ex)
        => ex.Message.Contains("0x06", StringComparison.Ordinal);

    private async Task<ReadResult> ReadGroupAsync(EipTarget target, int elements, CancellationToken token)
    {
        if (target.Kind == EipKind.Object)
        {
            var attribute = await SendAsync(
                CipMessage.BuildGetAttributesSingle(target.Class, target.Instance, target.Attribute),
                token).ConfigureAwait(false);
            if (!attribute.IsOk)
                throw CipStatus.ToException(attribute.Status, "get_attribute_single");
            return new ReadResult(null, attribute.Data);
        }

        var cip = CipMessage.BuildReadTag(target, elements);
        var reply = await SendAsync(cip, token).ConfigureAwait(false);
        if (!reply.IsOk)
            throw CipStatus.ToException(reply.Status, "read_tag");

        return await ToReadResultAsync(reply, token).ConfigureAwait(false);
    }

    /// <summary>分片读：按协商包阈值把元素切成多片，回包的值字节拼成一条再交给解码。</summary>
    private async Task<ReadResult> ReadGroupFragmentedAsync(
        EipTarget target, int elements, int width, CancellationToken token)
    {
        width = Math.Max(1, width);
        var maxElements = MaxReadElementsFor(width);
        var perFragment = Math.Max(1, Math.Min(maxElements, _packetBytes / width));
        var gathered = new List<byte>(elements * width);
        ushort? typeCode = null;
        uint byteOffset = 0;
        var remaining = elements;

        while (remaining > 0)
        {
            var take = Math.Min(perFragment, remaining);
            var cip = CipMessage.BuildReadTagFragmented(target, take, byteOffset);
            var reply = await SendAsync(cip, token).ConfigureAwait(false);
            if (!reply.IsOk)
            {
                if (reply.Status == 0x06 && perFragment > 1)
                {
                    // 从站缓冲仍不足：减半再试，不动已收数据。
                    perFragment = Math.Max(1, perFragment / 2);
                    continue;
                }
                throw CipStatus.ToException(reply.Status, "read_tag_fragmented");
            }

            var r = await ToReadResultAsync(reply, token).ConfigureAwait(false);
            typeCode ??= r.TypeCode;
            var bytes = r.ValueBytes.Span;
            if (bytes.Length == 0) break; // 从站没给数据：停止，避免死循环

            gathered.AddRange(bytes.ToArray());
            byteOffset += (uint)bytes.Length;
            remaining -= Math.Max(1, bytes.Length / width);
        }

        return new ReadResult(typeCode, gathered.ToArray());
    }

    /// <summary>把 ReadTag 回包转成 ReadResult；0x02A0 走句柄→模板→ValueStruct。</summary>
    private async Task<ReadResult> ToReadResultAsync(CipReply reply, CancellationToken token)
    {
        var (typeCode, valueBytes) = CipMessage.SplitReadData(reply.Data);
        if (typeCode != StructWithHandle)
            return new ReadResult(typeCode, valueBytes);

        var span = valueBytes.Span;
        if (span.Length < 2)
            throw DriverException.ProtocolError(Protocol, "read_tag",
                "struct reply (type 0x02A0) carries no 2-byte handle");

        var handle = BinaryPrimitives.ReadUInt16LittleEndian(span[..2]);
        var body = span[2..].ToArray(); // 跨 await 不能持有 Span
        return await DecodeStructAsync(handle, body, token).ConfigureAwait(false);
    }

    private async Task<ReadResult> DecodeStructAsync(ushort handle, byte[] body, CancellationToken token)
    {
        if (!_templates.TryGet(handle, out var template))
        {
            var cip = BuildPaddedInstanceAttributeList(
                TemplateClassId, handle, new ushort[] { 1, 2, 4, 5 });
            var reply = await SendAsync(cip, token).ConfigureAwait(false);
            if (!reply.IsOk)
                throw CipStatus.ToException(reply.Status, "template");

            template = CipStructCodec.ParseTemplate(reply.Data.Span, handle);
            _templates.Put(handle, template);
        }

        var value = CipStructCodec.Decode(body, template);
        return new ReadResult(StructWithHandle, body, value, handle);
    }

    /// <summary>
    /// 0x55 请求私有组帧：对「8-bit class + 16-bit instance」这类组合，CipPath.Logical 产出
    /// 5 字节奇长 EPATH，CipPath.WordSize 会拒绝。这里按 CIP 口径补 0x00 字对齐后再组请求。
    /// 已把签名层对齐缺口报告给 EIP-总领；驱动不越界改 codec 文件。
    /// </summary>
    internal static byte[] BuildPaddedInstanceAttributeList(
        int classId, int instanceId, IReadOnlyList<ushort> attributeIds)
    {
        var path = new List<byte>(CipPath.Logical(classId, instanceId));
        if (path.Count % 2 != 0) path.Add(0x00); // EPATH 字对齐
        var size = (byte)(path.Count / 2);

        var msg = new byte[2 + path.Count + 2 + attributeIds.Count * 2];
        var o = 0;
        msg[o++] = CipService.GetInstanceAttributeList;
        msg[o++] = size;
        foreach (var b in path) msg[o++] = b;
        BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o, 2), (ushort)attributeIds.Count); o += 2;
        foreach (var id in attributeIds)
        {
            BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o, 2), id);
            o += 2;
        }
        return msg;
    }

    /// <summary>结构体整体写：先读一次拿 0x02A0 句柄与模板，再按模板偏移编码整块写回。</summary>
    private async Task WriteStructAsync(PointRef point, EipTarget target, ValueStruct value, CancellationToken token)
    {
        var read = await ReadGroupAsync(target, 1, token).ConfigureAwait(false);
        if (read.TypeCode != StructWithHandle || read.StructHandle == 0)
            throw DriverException.Address(Protocol, "write",
                $"{point.AddressName} is not a UDT tag (type 0x{read.TypeCode:X4})");
        if (!_templates.TryGet(read.StructHandle, out var template))
            throw DriverException.ProtocolError(Protocol, "write", "template missing after struct read");

        var structBytes = CipStructCodec.Encode(value, template);
        var payload = new byte[2 + structBytes.Length];
        BinaryPrimitives.WriteUInt16LittleEndian(payload, read.StructHandle);
        structBytes.CopyTo(payload, 2);

        var cip = BuildWriteTagStruct(target, payload, 1);
        var reply = await SendAsync(cip, token).ConfigureAwait(false);
        if (!reply.IsOk) throw CipStatus.ToException(reply.Status, "write_tag");
    }

    /// <summary>WriteTag 的结构体形态：typeCode 0x02A0 + handle 已由调用方放进 valueBytes。</summary>
    private static byte[] BuildWriteTagStruct(EipTarget target, ReadOnlySpan<byte> valueBytes, int elements)
    {
        var path = CipPath.Symbolic(target.TagPath!);
        var size = CipPath.WordSize(path);
        var msg = new byte[1 + 1 + path.Length + 2 + 2 + valueBytes.Length];
        var o = 0;
        msg[o++] = CipService.WriteTag;
        msg[o++] = size;
        path.CopyTo(msg.AsSpan(o));
        o += path.Length;
        BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), StructWithHandle); o += 2;
        BinaryPrimitives.WriteUInt16LittleEndian(msg.AsSpan(o), (ushort)elements); o += 2;
        valueBytes.CopyTo(msg.AsSpan(o));
        return msg;
    }

    /// <summary>分片写：按协商包阈值切块，每片带自己的 byteOffset。</summary>
    private async Task WriteFragmentedAsync(
        EipTarget target, PointRef point, byte[] payload, int elements, CancellationToken token)
    {
        // 先建会话：分片粒度依赖协商出的包大小（_packetBytes），全新实例上它还是 0——
        // 若不先协商就按 0 算，perFragment 会退化成 1，把一次数组写拆成逐元素的上百帧。
        await EnsureSessionAsync(token).ConfigureAwait(false);

        var width = Math.Max(1, ValueCodec.ElementBytes(point.DataType));
        // 分片粒度取「字节上限换算的元素数」与「协商包容量」的较小者：
        // 欧姆龙写上限 1444B，ethernet-ip-cip 沿用 500 元素。用同一 width 换算，
        // 保证每片字节数 ≤ 上限（bool 在 ValueCodec 里按 2B 计，偏保守但不会越界）。
        var maxElements = MaxWriteElementsFor(width);
        var perFragment = Math.Max(1, Math.Min(maxElements, _packetBytes / width));
        var written = 0;
        while (written < elements)
        {
            var take = Math.Min(perFragment, elements - written);
            var chunk = payload.AsSpan(written * width, take * width);
            var cip = CipMessage.BuildWriteTagFragmented(
                target with { Elements = take }, point.DataType, (uint)(written * width), chunk, take);
            var reply = await SendAsync(cip, token).ConfigureAwait(false);
            if (!reply.IsOk) throw CipStatus.ToException(reply.Status, "write_tag_fragmented");
            written += take;
        }
    }

    /// <summary>把 Tag.7 这类位地址拆成宿主标签 + 位号；宿主按 DINT（4B）处理。</summary>
    private static bool TryBitAddress(EipTarget target, out EipTarget host, out int bit)
    {
        host = target;
        bit = 0;
        var tag = target.TagPath;
        if (target.Kind != EipKind.Tag || string.IsNullOrEmpty(tag)) return false;

        var dot = tag.LastIndexOf('.');
        if (dot < 0 || dot == tag.Length - 1) return false;
        var last = tag[(dot + 1)..];
        if (!last.All(char.IsDigit) || !int.TryParse(last, out bit) || bit is < 0 or > 31) return false;

        host = target with { TagPath = tag[..dot], Elements = 1 };
        return true;
    }

    /// <summary>
    /// 把一个点的切片解成 <see cref="RawSample"/>。
    ///
    /// 用回包里的**真实类型码**与点位声明比：设备说 DINT、点表却写 REAL，必须当场判地址错，
    /// 不能拿 4 字节按 REAL 硬解出一个「看起来正常」的浮点数。比较的是 CIP 类型码而不是
    /// <see cref="DataType"/> 成员——本项目的 40 值枚举里 <c>Int32</c>/<c>Int</c>、
    /// <c>UInt16</c>/<c>Ushort</c> 是同一 CIP 类型的别名，按成员比会把合法点位全判错。
    ///
    /// CIP 值是逐元素小端，故交给 <see cref="ValueCodec"/> 的 DCBA 逐元素反转，
    /// 把每个元素还原成大端后再按类型解释——不写第二份字节序。
    /// </summary>
    private static RawSample DecodePoint(ReadPlan plan, ReadResult read, string protocol)
    {
        var point = plan.Point;
        var expectedCode = CipTypes.CodeFor(point.DataType);

        if (read.Struct is not null)
            throw DriverException.Unsupported(protocol, "read_tag",
                $"{point.AddressName}: UDT value must be read as a struct, not a scalar");

        if (expectedCode == CipTypes.String)
            throw DriverException.Unsupported(protocol, "read_tag",
                $"{point.AddressName}: CIP STRING is a structure; v1 does not decode it");

        if (read.TypeCode is { } actual && actual != expectedCode)
            throw DriverException.Address(protocol, "read_tag",
                $"{point.AddressName}: the device returned CIP type 0x{actual:X2} " +
                $"but the point declares {point.DataType} (0x{expectedCode:X2})");

        var elements = plan.Elements;
        var valueBytes = read.ValueBytes.Span;

        if (expectedCode == CipTypes.Bool)
        {
            if (valueBytes.Length != elements)
                throw DriverException.ProtocolError(protocol, "read_tag",
                    $"{point.AddressName}: CIP BOOL reply carries {valueBytes.Length} bytes, " +
                    $"expected {elements} (one byte per element)");

            if (elements == 1)
                return new RawSample(point.Id, DataValue.Boolean(valueBytes[0] != 0), QualityType.Normal, null);

            var bools = new double[elements];
            for (var i = 0; i < elements; i++) bools[i] = valueBytes[i] != 0 ? 1d : 0d;
            return new RawSample(point.Id, DataValue.Numbers(point.DataType, bools), QualityType.Normal, null);
        }

        var width = ValueCodec.ElementBytes(point.DataType);
        var need = width * elements;

        // 宽度必须**恰好**相等，不能只挡「太短」。对象属性回包不带类型码（见 ReadResult.TypeCode），
        // 这里是唯一的交叉校验：回 32 字节的 product_name 被点表写成 UInt16 时，只截前 2 字节
        // 会得到一个「看起来正常」的数字，比报错难查得多。
        if (valueBytes.Length != need)
            throw DriverException.ProtocolError(protocol, "read_tag",
                $"{point.AddressName}: CIP reply carries {valueBytes.Length} value bytes, " +
                $"expected {need} for {elements} x {point.DataType}");

        var slice = valueBytes[..need].ToArray();
        var value = ValueCodec.Decode(slice, point.DataType, DataFormat.DCBA, elements);
        return new RawSample(point.Id, value, QualityType.Normal, null);
    }

    /// <summary>
    /// 把点位值编码成 CIP 线上的小端元素序列。
    ///
    /// BOOL / USINT 是 1 字节、不遵循「16 位寄存器」口径，故单独处理；其余类型交给
    /// <see cref="ValueCodec"/>（DCBA 把大端逐元素反转成小端）。不使用 <c>ValueCodec</c>
    /// 的寄存器数推导来处理 BOOL/Byte，因为它按 16 位寄存器对齐，会多写一个 0 字节。
    /// </summary>
    private static byte[] EncodeValue(PointRef point, DataValue value, int elements)
    {
        var scalar = point.DataType.ElementType();

        if (scalar == DataType.Bool)
        {
            var bytes = new byte[Math.Max(1, elements)];
            if (value.Array is { } arr)
                for (var i = 0; i < bytes.Length && i < arr.Count; i++) bytes[i] = arr[i] != 0 ? (byte)1 : (byte)0;
            else
                bytes[0] = value.AsBool() ? (byte)1 : (byte)0;
            return bytes;
        }

        if (scalar == DataType.Byte)
        {
            var bytes = new byte[Math.Max(1, elements)];
            if (value.Array is { } arr)
                for (var i = 0; i < bytes.Length && i < arr.Count; i++) bytes[i] = (byte)arr[i];
            else
                bytes[0] = (byte)value.AsNumber();
            return bytes;
        }

        var width = ValueCodec.ElementBytes(point.DataType);
        var registers = (elements * width + 1) / 2;
        return ValueCodec.Encode(value, point.DataType, DataFormat.DCBA, registers);
    }

    private static string GroupKey(EipTarget t) =>
        $"{t.Dialect}|{t.Kind}|{t.TagPath}|{t.Class}|{t.Instance}|{t.Attribute}";

    // ── 会话与收发 ──────────────────────────────────────────────────────

    /// <summary>发一条 CIP 请求并取回 CIP 响应；按配置走 SendRRData 或 SendUnitData。</summary>
    public async Task<CipReply> SendAsync(byte[] cip, CancellationToken token = default)
    {
        await EnsureSessionAsync(token).ConfigureAwait(false);
        return await SendCipCoreAsync(cip, token).ConfigureAwait(false);
    }

    private Task<CipReply> SendCipCoreAsync(byte[] cip, CancellationToken token)
        => string.Equals(_basics.Transport, TransportConnected, StringComparison.Ordinal)
            ? SendUnitDataAsync(cip, token)
            : SendRRDataAsync(cip, token);

    private async Task EnsureSessionAsync(CancellationToken token)
    {
        var connectedTransport = string.Equals(_basics.Transport, TransportConnected, StringComparison.Ordinal);

        // 已有可用流 + 有效句柄（连接传输还要求 ForwardOpen 成功）就复用；
        // 对端关闭后下一次读自动重连，不依赖 TcpClient.Connected。
        if (_stream is { IsOpen: true } && _sessionHandle != 0 &&
            (!connectedTransport || _connection.OToTConnectionId != 0)) return;

        await CloseStreamAsync().ConfigureAwait(false);
        var stream = await ByteStreams.OpenAsync(_basics.ToChannel(), token).ConfigureAwait(false);
        try
        {
            _sessionHandle = await RegisterSessionAsync(stream, token).ConfigureAwait(false);

            if (connectedTransport)
            {
                _connection = await OpenConnectionAsync(stream, token).ConfigureAwait(false);
                // 序号从 ForwardOpen 协商出的起始值继续：自增一次后发出第一帧正好等于起始值。
                Interlocked.Exchange(ref _sequence, unchecked((int)_connection.SequenceNumber) - 1);
                _packetBytes = NegotiatedPacketBytes(_connection.OToTSize);
            }
            else
            {
                _packetBytes = _basics.PacketBytes;
            }
        }
        catch
        {
            _sessionHandle = 0;
            _connection = default;
            try { await stream.DisposeAsync().ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
            throw;
        }

        _stream = stream;
    }

    /// <summary>
    /// 连接建立：Register 之后先 LargeForwardOpen，设备拒绝（status/服务不支持）回退标准
    /// ForwardOpen。连接路径用 Port Segment 经背板到 <c>slot</c>，再接 Message Router 逻辑段。
    /// </summary>
    private async Task<ForwardOpenResult> OpenConnectionAsync(IByteStream stream, CancellationToken token)
    {
        var path = CipPath.SlotPortSegment(_basics.Slot, CipPath.Logical(2, 1));

        ForwardOpenParams Params(uint size) => new(
            Priority: 0,
            TimeTick: 0,
            OToTConnectionId: 0,
            TToOConnectionId: 0,
            OToTSize: size,
            TToOSize: size,
            TimeoutMultiplier: 5,
            TimeoutExponent: 8,
            VendorIdOrPin: 0,
            ConnectionPath: path);

        async Task<ForwardOpenResult> Open(bool large, uint size)
        {
            var frame = EipEncap.BuildForwardOpen(_sessionHandle, senderContext: 0, large, Params(size));
            await stream.WriteAsync(frame, token).ConfigureAwait(false);
            var response = await ReadFrameAsync(stream, token).ConfigureAwait(false);
            Interlocked.Increment(ref _roundTrips);
            return EipEncap.ParseForwardOpenResponse(response);
        }

        if (_basics.LargePacket)
        {
            try
            {
                return await Open(true, EipConstants.LargePacketBytes).ConfigureAwait(false);
            }
            catch (DriverException ex) when (ex.Kind is ErrorKind.Protocol or ErrorKind.Unsupported or ErrorKind.Address)
            {
                // 大包协商失败不是链路故障，按标准帧再试一次；超时/断线直接抛出。
            }
        }

        return await Open(false, EipConstants.DefaultPacketBytes).ConfigureAwait(false);
    }

    private static int NegotiatedPacketBytes(uint negotiated)
    {
        if (negotiated == 0) return EipConstants.DefaultPacketBytes;
        return (int)Math.Clamp(negotiated, 1, EipConstants.MaxPacketBytes);
    }

    private async Task<uint> RegisterSessionAsync(IByteStream stream, CancellationToken token)
    {
        await stream.WriteAsync(EipSession.BuildRegisterRequest(), token).ConfigureAwait(false);
        var frame = await ReadFrameAsync(stream, token).ConfigureAwait(false);
        Interlocked.Increment(ref _roundTrips);

        var reply = EipSession.ParseRegisterResponse(frame);
        if (reply.SessionHandle == 0)
            throw DriverException.ProtocolError(Protocol, "register_session",
                "the device returned session handle 0");

        return reply.SessionHandle;
    }

    /// <summary>发一条 CIP 报文（包进 SendRRData），收回包并取出 CIP 响应。</summary>
    private async Task<CipReply> SendRRDataAsync(byte[] cip, CancellationToken token)
    {
        var stream = _stream ?? throw DriverException.Connection(Protocol, "send_rr_data",
            "connection is not open");
        if (_sessionHandle == 0)
            throw DriverException.Connection(Protocol, "send_rr_data", "no registered session");

        var frame = EipEncap.BuildSendRRData(cip, _sessionHandle, senderContext: 0);
        await stream.WriteAsync(frame, token).ConfigureAwait(false);

        var response = await ReadFrameAsync(stream, token).ConfigureAwait(false);
        Interlocked.Increment(ref _roundTrips);

        return CipMessage.ParseReply(EipEncap.CipPayloadOf(response));
    }

    /// <summary>
    /// Connected 传输：地址项填 ForwardOpen 协商出的真实 O→T CID（走 6 参重载），
    /// 序号 Interlocked 自增；回包序号必须匹配，迟到/错序帧丢弃并在剩余超时内继续等。
    /// </summary>
    private async Task<CipReply> SendUnitDataAsync(byte[] cip, CancellationToken token)
    {
        var stream = _stream ?? throw DriverException.Connection(Protocol, "send_unit_data",
            "connection is not open");
        if (_sessionHandle == 0 || _connection.OToTConnectionId == 0)
            throw DriverException.Connection(Protocol, "send_unit_data", "no ForwardOpen connection");

        // 重连后对端可能还留着上一连接的迟到响应；发帧前先清空接收队列，
        // 否则第一条请求就会读到错位帧。
        stream.DiscardInBuffer();

        var sequence = (ushort)Interlocked.Increment(ref _sequence);
        var frame = EipEncap.BuildSendUnitData(
            _sessionHandle, senderContext: 0, _connection.OToTConnectionId,
            sequence, cip, large: _basics.LargePacket);

        await stream.WriteAsync(frame, token).ConfigureAwait(false);

        using var budget = CancellationTokenSource.CreateLinkedTokenSource(token);
        budget.CancelAfter(_basics.ConnectTimeout);
        try
        {
            while (true)
            {
                var response = await ReadFrameAsync(stream, budget.Token).ConfigureAwait(false);
                Interlocked.Increment(ref _roundTrips);

                if (!EipEncap.TryGetUnitDataSequence(response, out var got))
                    throw DriverException.ProtocolError(Protocol, "send_unit_data",
                        "the reply is not a SendUnitData frame");

                if (got != sequence)
                {
                    // 序号不匹配：丢弃这一帧，在剩余超时内继续等本请求的序号。
                    continue;
                }

                return CipMessage.ParseReply(EipEncap.CipPayloadOf(response, connected: true));
            }
        }
        catch (OperationCanceledException) when (!token.IsCancellationRequested)
        {
            throw DriverException.Timeout(Protocol, "send_unit_data",
                $"no matching reply (seq 0x{sequence:X4}) within {_basics.ConnectTimeout.TotalMilliseconds:0}ms");
        }
        catch (DriverException ex) when (ex.Kind == ErrorKind.Timeout && !token.IsCancellationRequested)
        {
            throw DriverException.Timeout(Protocol, "send_unit_data",
                $"no matching reply (seq 0x{sequence:X4}) within {_basics.ConnectTimeout.TotalMilliseconds:0}ms");
        }
    }

    /// <summary>先读 24B 头，再按头里的 Length 读命令数据；短读由流层按超时失败。</summary>
    private static async Task<byte[]> ReadFrameAsync(IByteStream stream, CancellationToken token)
    {
        var header = new byte[EipConstants.HeaderSize];
        await stream.ReadExactlyAsync(header, token).ConfigureAwait(false);

        var length = EipEncap.DataLength(header);
        var frame = new byte[EipConstants.HeaderSize + length];
        header.CopyTo(frame, 0);
        if (length > 0)
            await stream.ReadExactlyAsync(frame.AsMemory(EipConstants.HeaderSize, length), token).ConfigureAwait(false);

        return frame;
    }

    private async Task UnregisterAsync(CancellationToken token)
    {
        var stream = _stream;
        var handle = _sessionHandle;
        _sessionHandle = 0;
        _connection = default;
        if (stream is null || !stream.IsOpen || handle == 0) return;

        try
        {
            // UnRegisterSession 无响应：只发不等，失败也不该阻塞关闭。
            await stream.WriteAsync(EipSession.BuildUnregisterRequest(handle), token).ConfigureAwait(false);
        }
        catch
        {
            // 关闭期异常忽略：连接已经要拆掉，报错也没有可恢复的动作。
        }
    }

    private async Task CloseStreamAsync()
    {
        _sessionHandle = 0;
        _connection = default;
        var stream = Interlocked.Exchange(ref _stream, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略 */ }
    }

    private async Task<IByteStream> EnsureUdpAsync(CancellationToken token)
    {
        if (_udp is { IsOpen: true }) return _udp;

        await CloseUdpAsync().ConfigureAwait(false);
        _udp = await ByteStreams.OpenAsync(_basics.ToUdpChannel(), token).ConfigureAwait(false);
        return _udp;
    }

    private async Task CloseUdpAsync()
    {
        var stream = Interlocked.Exchange(ref _udp, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略 */ }
    }

    // ── 共用辅助 ────────────────────────────────────────────────────────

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

    private static SnetData.AddressValue ToAddressValue(RawSample sample)
        => new(sample.Quality, sample.Value, null, sample.Error)
        {
            AddressName = sample.PointId,
        };

    private static SnetData.AddressValue Bad(string name, QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };
}
