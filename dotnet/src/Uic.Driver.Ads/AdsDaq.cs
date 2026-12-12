using System.Buffers.Binary;
using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Ads;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.Ads;

/// <summary>
/// Beckhoff TwinCAT ADS 主站驱动（Snet <c>IDaq</c> 形态），走 AMS over TCP。
///
/// ADS 的会话不是「连上就能读写某个地址」，而是两步：先 <c>GET_SYMHANDLE_BYNAME</c>
/// 用符号名换一个 32 位句柄，再按句柄读/写。句柄是每点一次额外往返，所以驱动按
/// <c>AddressName</c> 缓存句柄；一旦 PLC 在线变更（0x711），旧句柄失效，驱动释放后重建。
///
/// 一条 TCP 连接串行承载整个设备会话：ADS 没有请求内嵌的请求号之外的并发语义，
/// 一条连接上一问一答最简单也最不容易串响应。响应配对靠 AMS 头 <c>InvokeId</c>：
/// 迟到的、别的请求的响应一律丢弃，绝不把它的数据当成当前点的值。
///
/// 值字节序：ADS 在线上是 PLC 原生小端，点位需声明 <c>byteOrder=DCBA</c>（整段反转）
/// 才能让 <see cref="ValueCodec"/> 按大端解释；字符串/字节流不受影响。
/// </summary>
public sealed class AdsDaq : DaqAbstract<AdsDaq, AdsBasics>
{
    private const string Protocol = "ads";

    private readonly AdsBasics _basics;
    private IByteStream? _stream;

    /// <summary>句柄缓存：symbol name → handle。键天然按设备隔离（单例池按 Basics 分实例）。</summary>
    private readonly ConcurrentDictionary<string, uint> _handles = new(StringComparer.Ordinal);

    /// <summary>请求/响应串行闸：一条连接上不允许两问交叉。</summary>
    private readonly SemaphoreSlim _gate = new(1, 1);

    private uint _nextInvoke = AdsConstants.InvokeIdStart;

    public AdsDaq() : this(new AdsBasics()) { }

    public AdsDaq(AdsBasics basics) => _basics = basics ?? new AdsBasics();

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await EnsureLinkAsync(token).ConfigureAwait(false);
            // 探活读状态：比 Read Device Info 轻，且能反映 PLC 是否在 RUN。
            var state = await ReadStateAsync(token).ConfigureAwait(false);
            return SnetData.OperateResult.CreateSuccessResult(
                $"on (adsState={state.AdsState}, deviceState={state.DeviceState})");
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            await CloseStreamAsync().ConfigureAwait(false);
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    public override async Task<SnetData.OperateResult> OffAsync(
        bool hardClose = false, CancellationToken token = default)
    {
        // Off 幂等：上层关链路、超时清理、重连前都可能各调一次。
        await CloseStreamAsync().ConfigureAwait(false);
        return SnetData.OperateResult.CreateSuccessResult("off");
    }

    public override async Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
    {
        try
        {
            var state = await ReadStateAsync(token).ConfigureAwait(false);
            return SnetData.OperateResult.CreateSuccessResult(
                $"connected (adsState={state.AdsState}, deviceState={state.DeviceState})",
                state.AdsState);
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

    public override async Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
    {
        try
        {
            var info = await ReadDeviceInfoAsync(token).ConfigureAwait(false);
            return SnetData.OperateResult.CreateSuccessResult(
                $"device {info.DeviceName} {info.Major}.{info.Minor} build {info.Build}", info);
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

    // ── 读 ──────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> ReadAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        var points = CollectPoints(address);
        if (points.Count == 0)
            return SnetData.OperateResult.CreateSuccessResult(
                "ok", new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal));

        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        var linkFailures = 0;

        foreach (var point in points)
        {
            try
            {
                var value = await ReadSymbolAsync(point, token).ConfigureAwait(false);
                result[point.Id] = new SnetData.AddressValue(QualityType.Normal, value, null, null)
                {
                    AddressName = point.Id,
                };
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex) when (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
            {
                linkFailures++;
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

        // 全部点都栽在链路级：这一轮读根本没发生，交上层重试，而不是把点记成坏值。
        if (points.Count > 0 && linkFailures == points.Count)
            return SnetData.OperateResult.CreateFailureResult("ads read failed: link not available");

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

                var point = write.Point with { Id = name };
                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                                "write value is empty");

                await WriteSymbolAsync(point, value, token).ConfigureAwait(false);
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
            "ads 不支持订阅（暂不实现 AddNotification，轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok"));

    // ── 单点原语（供 IDaq 循环与测试直接调用） ──────────────────────────

    /// <summary>按符号名读一个点：取句柄 → Read → 解码。0x711 时重建句柄并重读一次。</summary>
    internal async Task<DataValue> ReadSymbolAsync(PointRef point, CancellationToken token)
    {
        var length = ReadLength(point);
        var handle = await GetHandleAsync(point.AddressName, token).ConfigureAwait(false);
        var response = await ReadByHandleAsync(handle, length, token).ConfigureAwait(false);

        // 0x711：PLC 在线变更导致符号版本失效，旧句柄不可用。释放 → 重取 → 重读一次，
        // 不在这一轮把点记成坏值。只重试一次：再失败交给上层（句柄/符号配置本身有问题）。
        if (AdsErrorCode.IsSymbolVersionInvalid(AdsCommands.ResultOf(response)))
        {
            handle = await RebuildHandleAsync(point.AddressName, handle, token).ConfigureAwait(false);
            response = await ReadByHandleAsync(handle, length, token).ConfigureAwait(false);
        }

        var parsed = AdsCommands.ParseRead(response);
        if (parsed.Data.Length < length)
            throw DriverException.ProtocolError(Protocol, "read",
                $"symbol '{point.AddressName}' returned {parsed.Data.Length} bytes, expected {length}");
        return Decode(parsed.Data, point, length);
    }

    /// <summary>按符号名写一个点：取句柄 → 编码 → Write。</summary>
    internal async Task WriteSymbolAsync(PointRef point, DataValue value, CancellationToken token)
    {
        var handle = await GetHandleAsync(point.AddressName, token).ConfigureAwait(false);
        var order = ResolveOrder(point);
        var bytes = ValueCodec.Encode(value, point.DataType, order, Math.Max(1, point.Length));
        var body = AdsSymbolAddress.BuildWriteByHandle(handle, bytes);
        var response = await ExchangeAsync(AdsConstants.CmdWrite, body, "write", token).ConfigureAwait(false);
        AdsCommands.ParseWrite(response);
    }

    /// <summary>按符号名先写后读（命令字 + 回读状态类点）。返回解码后的读回值。</summary>
    internal async Task<DataValue> ReadWriteSymbolAsync(
        PointRef point, byte[] writeData, uint readLength, CancellationToken token)
    {
        var handle = await GetHandleAsync(point.AddressName, token).ConfigureAwait(false);
        var body = AdsSymbolAddress.BuildReadWriteByHandle(handle, readLength, writeData);
        var response = await ExchangeAsync(AdsConstants.CmdReadWrite, body, "readwrite", token).ConfigureAwait(false);
        var parsed = AdsCommands.ParseReadWrite(response);
        if (parsed.Data.Length < readLength)
            throw DriverException.ProtocolError(Protocol, "readwrite",
                $"symbol '{point.AddressName}' returned {parsed.Data.Length} bytes, expected {readLength}");
        return Decode(parsed.Data, point, (int)readLength);
    }

    /// <summary>测试注入：直接挂一条已就绪的字节流，绕过真实 TCP 连接。</summary>
    internal void AttachStream(IByteStream stream)
    {
        _stream = stream;
    }

    // ── 会话与分帧 ───────────────────────────────────────────────────────

    /// <summary>AMS/TCP 无握手：建好流即可发请求。</summary>
    private async Task EnsureLinkAsync(CancellationToken token)
    {
        if (_stream is { IsOpen: true }) return;

        await CloseStreamAsync().ConfigureAwait(false);
        _stream = await ByteStreams.OpenAsync(_basics.ToChannel(), token).ConfigureAwait(false);
    }

    private async Task<AdsReadStateResult> ReadStateAsync(CancellationToken token)
    {
        var response = await ExchangeAsync(
            AdsConstants.CmdReadState, Array.Empty<byte>(), "read state", token).ConfigureAwait(false);
        return AdsCommands.ParseReadState(response);
    }

    private async Task<AdsDeviceInfoResult> ReadDeviceInfoAsync(CancellationToken token)
    {
        var response = await ExchangeAsync(
            AdsConstants.CmdReadDeviceInfo, Array.Empty<byte>(), "device info", token).ConfigureAwait(false);
        return AdsCommands.ParseDeviceInfo(response);
    }

    private async Task<uint> GetHandleAsync(string name, CancellationToken token)
        => await GetHandleAsync(name, force: false, token).ConfigureAwait(false);

    /// <summary>取符号句柄。<paramref name="force"/> 为真时跳过缓存，重新向 PLC 请求。</summary>
    private async Task<uint> GetHandleAsync(string name, bool force, CancellationToken token)
    {
        if (!force && _handles.TryGetValue(name, out var cached)) return cached;

        var body = AdsSymbolAddress.BuildGetHandleByName(name);
        var response = await ExchangeAsync(AdsConstants.CmdReadWrite, body, "symhandle", token)
            .ConfigureAwait(false);
        var handle = AdsSymbolAddress.ParseHandleResponse(response);
        _handles[name] = handle;
        return handle;
    }

    private Task<byte[]> ReadByHandleAsync(uint handle, int length, CancellationToken token)
        => ExchangeAsync(
            AdsConstants.CmdRead,
            AdsSymbolAddress.BuildReadByHandle(handle, (uint)length),
            "read",
            token);

    /// <summary>
    /// 0x711 自愈：先释放旧句柄（best-effort），再从缓存移除并按名字重取。
    /// 释放失败不阻断——旧句柄在 PLC 侧本来已失效，重取才是关键动作。
    /// </summary>
    private async Task<uint> RebuildHandleAsync(string name, uint stale, CancellationToken token)
    {
        _handles.TryRemove(name, out _);

        try
        {
            var body = AdsSymbolAddress.BuildReleaseHandle(stale);
            var response = await ExchangeAsync(AdsConstants.CmdWrite, body, "release", token)
                .ConfigureAwait(false);
            AdsCommands.ParseWrite(response);
        }
        catch (DriverException)
        {
            // 旧句柄释放失败可以忽略：真正的恢复动作是重新取句柄。
        }

        return await GetHandleAsync(name, force: true, token).ConfigureAwait(false);
    }

    /// <summary>
    /// 发一条 AMS 请求、收一条匹配的响应。
    ///
    /// InvokeId 单调递增；读回的帧若 InvokeId 不匹配（迟到/串包），丢弃并继续读下一帧，
    /// 直到拿到本次的响应。AMS 头 ErrorCode 非 0 属于路由/传输层错误（如目标端口未开），
    /// 映射成对应 ErrorKind 上抛。
    /// </summary>
    private async Task<byte[]> ExchangeAsync(
        ushort commandId, byte[] adsBody, string op, CancellationToken token)
    {
        await EnsureLinkAsync(token).ConfigureAwait(false);
        var stream = _stream ?? throw DriverException.Connection(Protocol, op, "connection is not open");

        await _gate.WaitAsync(token).ConfigureAwait(false);
        try
        {
            var invokeId = _nextInvoke++;
            var ams = AdsAmsHeader.BuildRequest(
                _basics.TargetNetId, _basics.TargetPort,
                _basics.SourceNetId, _basics.SourcePort,
                commandId, invokeId, adsBody);

            using var cts = CancellationTokenSource.CreateLinkedTokenSource(token);
            cts.CancelAfter(_basics.Timeout);

            await stream.WriteAsync(WrapAmsTcp(ams), cts.Token).ConfigureAwait(false);

            var limit = AdsConstants.AmsHeaderLength + AdsConstants.MaxReadBytes + 16;
            while (true)
            {
                var header = new byte[AdsConstants.AmsTcpHeaderLength];
                await stream.ReadExactlyAsync(header, cts.Token).ConfigureAwait(false);
                var reserved = BinaryPrimitives.ReadUInt16LittleEndian(header);
                if (reserved != 0)
                    throw DriverException.ProtocolError(Protocol, "decode",
                        $"AMS/TCP reserved field must be 0, got {reserved}");

                var length = BinaryPrimitives.ReadUInt32LittleEndian(header.AsSpan(2, 4));
                if (length < AdsConstants.AmsHeaderLength || length > limit)
                    throw DriverException.ProtocolError(Protocol, "decode",
                        $"AMS/TCP length field says {length} bytes; expected {AdsConstants.AmsHeaderLength}..{limit}");

                var frame = new byte[(int)length];
                await stream.ReadExactlyAsync(frame, cts.Token).ConfigureAwait(false);
                var parsed = AdsAmsHeader.Parse(frame);
                if (!parsed.IsResponse)
                    throw DriverException.ProtocolError(Protocol, "decode",
                        "AMS frame is missing the response bit");

                if (parsed.InvokeId != invokeId)
                    continue; // 不是本次请求的响应：丢弃，继续读下一条

                if (parsed.ErrorCode != 0)
                    throw AdsErrorCode.ExceptionFor(parsed.ErrorCode, op);

                return frame.AsSpan(AdsConstants.AmsHeaderLength).ToArray();
            }
        }
        catch (OperationCanceledException) when (!token.IsCancellationRequested)
        {
            await CloseStreamAsync().ConfigureAwait(false);
            throw DriverException.Timeout(Protocol, op,
                $"no ADS response within {_basics.Timeout.TotalMilliseconds:0}ms");
        }
        catch (DriverException ex) when (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
        {
            await CloseStreamAsync().ConfigureAwait(false);
            throw;
        }
        finally
        {
            _gate.Release();
        }
    }

    private static byte[] WrapAmsTcp(byte[] ams)
    {
        var tcp = new byte[AdsConstants.AmsTcpHeaderLength + ams.Length];
        // reserved(2) 保持 0；length(4) = AMS 头 + ADS 数据，不含前 6 字节。
        BinaryPrimitives.WriteUInt32LittleEndian(tcp.AsSpan(2, 4), (uint)ams.Length);
        ams.CopyTo(tcp, AdsConstants.AmsTcpHeaderLength);
        return tcp;
    }

    // ── 值编解码 ─────────────────────────────────────────────────────────

    /// <summary>一次读的字节数：数值 = 元素宽度 × 元素数；字符串/字节流 = 寄存器数 × 2。</summary>
    internal static int ReadLength(PointRef point)
    {
        var type = point.DataType;
        if (type.ElementType() is DataType.String or DataType.ByteArray)
            return Math.Max(1, point.Length) * 2;

        var elements = point.Count > 1 ? point.Count : 1;
        return ValueCodec.ElementBytes(type) * elements;
    }

    /// <summary>ADS 线上是 PLC 原生小端，默认整段反转（DCBA）；点位显式声明时以其为准。</summary>
    internal static DataFormat ResolveOrder(PointRef point) => point.ByteOrder;

    private static DataValue Decode(byte[] raw, PointRef point, int length)
    {
        var order = ResolveOrder(point);
        var count = point.Count > 1 ? point.Count : 1;
        return ValueCodec.Decode(raw.AsSpan(0, length), point.DataType, order, count);
    }

    // ── 共用辅助 ────────────────────────────────────────────────────────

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

    private static SnetData.AddressValue Bad(string name, QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };

    private async Task CloseStreamAsync()
    {
        var stream = Interlocked.Exchange(ref _stream, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已拆，报错也没有可恢复动作 */ }
    }
}