using System.Buffers.Binary;
using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Fins;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.Fins;

/// <summary>
/// OMRON FINS 主站驱动（Snet <c>IDaq</c> 形态），同一份命令体同时支持 FINS/TCP 与 FINS/UDP。
///
/// 两种传输的差别只在最外一层：UDP 一个 datagram 就是一条完整 FINS frame，
/// TCP 在 FINS frame 外再套 16 字节 FINS/TCP 头，并且连接建立后必须先做一次
/// W421 节点地址握手。<see cref="RoundTripAsync"/> 之后的解析完全共用：
/// 同一套 area code、SID 配对、结束码映射与值编解码。
///
/// 为什么握手结果只放连接状态、不回写 <see cref="FinsBasics"/>：Basics 是单例池的键，
/// 它一旦被运行期改写，「同一份配置」就会漂移成另一个键，下一次取实例等于换了一条连接。
///
/// 不做自动重试写：FINS 写没有幂等标记，同一帧重发可能把「ON 再 ON」变成两次副作用。
/// 读在 TCP 上重试一次是安全的——对端关闭后第一次写可能成功、读才失败，
/// 不重试就表现为「一次偶发读失败」。
/// </summary>
public sealed class FinsDaq : DaqAbstract<FinsDaq, FinsBasics>
{
    private const string Protocol = "fins";

    /// <summary>FINS/TCP 外层头长度：magic(4) + length(4) + command(4) + error(4)。</summary>
    private const int TcpHeaderLength = 16;

    /// <summary>length 字段之前的固定 8 字节（magic + length），它不计入 length。</summary>
    private const int TcpLengthPrefix = 8;

    private readonly FinsBasics _basics;
    private IByteStream? _stream;

    /// <summary>实际写入 SA1 的源节点：UDP 取配置，TCP 取握手分配值。</summary>
    private byte _sourceNode;

    private int _sid;
    private bool _connected;

    public FinsDaq() : this(new FinsBasics()) { }

    public FinsDaq(FinsBasics basics) => _basics = basics ?? new FinsBasics();

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            // 探活读 CIO:0 一个字：只探读不探写——写探活会改动产线设备状态，不可接受。
            // 读一个点即确认整条路径（握手 + 分帧 + 结束码 + 值解码）都通。
            await ReadPointAsync(ProbePoint, token).ConfigureAwait(false);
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
        var linkFailures = 0;
        string? linkError = null;

        foreach (var point in points)
        {
            try
            {
                result[point.Id] = ToAddressValue(await ReadPointWithReconnectAsync(point, token)
                    .ConfigureAwait(false));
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
                result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (DriverException ex)
            {
                // 点级失败（地址/结束码/协议）：只坏这一个点，不拆链路。
                result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                result[point.Id] = Bad(point.Id, QualityType.Exception, ex.Message);
            }
        }

        // 全部点都栽在链路级：这一轮读根本没发生，返回 Status=false 交上层重试，
        // 而不是把每个点记成坏值（那会污染缓存、误导界面）。
        if (linkFailures == points.Count)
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

                // 用这次请求的地址名覆盖 Id：位配置的协议地址名会与内部 Id 分家。
                var point = write.Point with { Id = name };
                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                                "write value is empty");

                await WritePointAsync(point, value, token).ConfigureAwait(false);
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
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("fins 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("fins 无底层对象", null));

    // ── 单点读写 ────────────────────────────────────────────────────────

    private static readonly PointRef ProbePoint =
        new("probe", "CIO:0", DataType.UInt16, DataFormat.ABCD, 1);

    /// <summary>
    /// 读单点；TCP 上遇到链路断开时重建一次再试。
    ///
    /// 只重试 <see cref="ErrorKind.Connection"/>：对端关闭后第一次写通常仍会成功
    /// （数据进了内核缓冲），真正失败发生在读，所以不在这一层重试就表现为
    /// 「偶发一次读失败、下一轮又正常」。超时不重试——重发只会把一次超时拖成两次。
    /// </summary>
    private async Task<RawSample> ReadPointWithReconnectAsync(PointRef point, CancellationToken token)
    {
        try
        {
            return await ReadPointAsync(point, token).ConfigureAwait(false);
        }
        catch (DriverException ex) when (ex.Kind == ErrorKind.Connection && !token.IsCancellationRequested)
        {
            // 死流已在 ExchangeAsync 里拆掉；这里只负责「同一次读再试一次」。
            return await ReadPointAsync(point, token).ConfigureAwait(false);
        }
    }

    private async Task<RawSample> ReadPointAsync(PointRef point, CancellationToken token)
    {
        var address = ResolveAccess(point, "read");

        if (address.IsBit)
        {
            var data = await ExchangeAsync(
                FinsConstants.SubRequestMemoryAreaRead,
                sid => FinsMessage.BuildMemoryAreaRead(
                    sid, _basics.TargetNode, _sourceNode, address, count: 1),
                expectedDataLength: 1, token).ConfigureAwait(false);

            if (data[0] > 1)
                throw DriverException.ProtocolError(Protocol, "read",
                    $"{point.AddressName}: FINS bit read returned 0x{data[0]:X2}; only 0x00/0x01 are valid");

            return new RawSample(point.Id, DataValue.Boolean(data[0] == 0x01), QualityType.Normal, null);
        }

        var words = WordCount(point, "read");
        var bytes = await ExchangeAsync(
            FinsConstants.SubRequestMemoryAreaRead,
            sid => FinsMessage.BuildMemoryAreaRead(
                sid, _basics.TargetNode, _sourceNode, address, (ushort)words),
            expectedDataLength: words * 2, token).ConfigureAwait(false);

        var value = ValueCodec.Decode(bytes, point.DataType, point.ByteOrder, point.Elements);
        return new RawSample(point.Id, value, QualityType.Normal, null);
    }

    private async Task WritePointAsync(PointRef point, DataValue value, CancellationToken token)
    {
        var address = ResolveAccess(point, "write");

        if (address.IsBit)
        {
            var on = value.Bool ?? throw DriverException.Address(Protocol, "write",
                $"{point.AddressName}: a FINS bit write needs a boolean value, got {value.Type}");
            var payload = new[] { on ? (byte)0x01 : (byte)0x00 };

            await ExchangeAsync(
                FinsConstants.SubRequestMemoryAreaWrite,
                sid => FinsMessage.BuildMemoryAreaWrite(
                    sid, _basics.TargetNode, _sourceNode, address, count: 1, payload),
                expectedDataLength: 0, token).ConfigureAwait(false);
            return;
        }

        var words = WordCount(point, "write");
        var bytes = ValueCodec.Encode(value, point.DataType, point.ByteOrder, words);

        await ExchangeAsync(
            FinsConstants.SubRequestMemoryAreaWrite,
            sid => FinsMessage.BuildMemoryAreaWrite(
                sid, _basics.TargetNode, _sourceNode, address, (ushort)words, bytes),
            expectedDataLength: 0, token).ConfigureAwait(false);
    }

    /// <summary>
    /// 按地址 + 声明类型决定 word/bit 访问形态。
    ///
    /// 位地址（<c>area:word.bit</c>）在 FINS 里是独立 area code，只能读写一个 bit，
    /// 所以只接受 <c>Bool</c> 标量；word 区上的 <c>Bool</c> 必须带 <c>.bit</c>，
    /// 否则「读一个字再当布尔用」会得到一个恒为 true 的值（非 0 即真）——
    /// 这种错误在现场表现为「点位永远是 ON」，比直接报错难查得多。
    /// </summary>
    private static FinsAddress ResolveAccess(PointRef point, string op)
    {
        var address = FinsAddress.From(point.Address);

        if (address.IsBit)
        {
            if (point.DataType != DataType.Bool)
                throw DriverException.Address(Protocol, op,
                    $"{point.AddressName}: bit address {address.AreaName}:{address.WordAddress}.{address.BitAddress} " +
                    $"must be bool, got {point.DataType}");

            if (point.Elements != 1)
                throw DriverException.Address(Protocol, op,
                    $"{point.AddressName}: a bit address is a single bit; arrays are not supported");
        }
        else if (point.DataType == DataType.Bool)
        {
            throw DriverException.Address(Protocol, op,
                $"{point.AddressName}: bool on word area {address.AreaName} requires a .bit suffix " +
                $"(e.g. {address.AreaName}:{address.WordAddress}.0)");
        }

        return address;
    }

    /// <summary>word 访问占用多少个 16 位字：元素字节数 × 元素数 ÷ 2。</summary>
    private int WordCount(PointRef point, string op)
    {
        int words;
        try
        {
            words = ValueCodec.ElementBytes(point.DataType) * point.Elements / 2;
        }
        catch (NotSupportedException ex)
        {
            throw DriverException.Address(Protocol, op,
                $"{point.AddressName}: type {point.DataType} has no fixed FINS word width ({ex.Message})");
        }

        if (words < 1 || words > FinsConstants.MaxReadWords)
            throw DriverException.Address(Protocol, op,
                $"{point.AddressName}: {words} word(s) is outside 1..{FinsConstants.MaxReadWords} " +
                "for a single FINS 0101/0102 request");

        return words;
    }

    // ── 会话与分帧 ──────────────────────────────────────────────────────

    /// <summary>
    /// 建链：UDP 打开 datagram 流；TCP 建流后立即做一次 W421 节点握手，
    /// 并把服务端分配的 client node 记为后续 SA1。
    /// </summary>
    private async Task EnsureLinkAsync(CancellationToken token)
    {
        // 已有可用流就复用；对端关闭后由读路径的 Connection 分支负责重建。
        if (_stream is { IsOpen: true }) return;

        await CloseStreamAsync().ConfigureAwait(false);

        var stream = await ByteStreams.OpenAsync(_basics.ToChannel(), token).ConfigureAwait(false);
        try
        {
            _sourceNode = _basics.Transport == "tcp"
                ? await HandshakeAsync(stream, token).ConfigureAwait(false)
                : _basics.SourceNode;

            _stream = stream;
        }
        catch
        {
            // 握手失败不能留下半开连接：半开的流会被下一次 IsOpen 判成「可用」。
            try { await stream.DisposeAsync().ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
            throw;
        }
    }

    /// <summary>
    /// W421 Node Address Data Send 握手。
    ///
    /// <c>sourceNode=0</c> 表示请服务端分配；1..254 表示客户端指定。服务端回的
    /// 两个节点号都必须落在 1..254——把 0 或越界值当成有效节点，后续每一帧都会
    /// 以错误的 SA1 发出去，现象是「握手成功但所有点位超时」。
    /// </summary>
    private async Task<byte> HandshakeAsync(IByteStream stream, CancellationToken token)
    {
        await stream.WriteAsync(FinsTcpFrame.BuildNodeAddressSend(_basics.SourceNode), token)
            .ConfigureAwait(false);

        var packet = await ReadTcpPacketAsync(stream, token).ConfigureAwait(false);
        if (packet.Command != FinsTcpFrame.CommandNodeAddressSendServer || packet.ErrorCode != 0)
            throw DriverException.ProtocolError(Protocol, "handshake",
                $"FINS/TCP node address response carries command 0x{packet.Command:X8} " +
                $"and error 0x{packet.ErrorCode:X8}");

        var payloadLength = packet.Payload.Length;
        if (payloadLength != 8)
            throw DriverException.ProtocolError(Protocol, "handshake",
                $"FINS/TCP node address response payload is {payloadLength} bytes; expected 8");

        var clientNode = BinaryPrimitives.ReadUInt32BigEndian(packet.Payload.AsSpan(0, 4));
        var serverNode = BinaryPrimitives.ReadUInt32BigEndian(packet.Payload.AsSpan(4, 4));

        if (clientNode is < 1 or > 254)
            throw DriverException.ProtocolError(Protocol, "handshake",
                $"FINS/TCP server allocated client node {clientNode}; expected 1..254");

        if (serverNode is < 1 or > 254)
            throw DriverException.ProtocolError(Protocol, "handshake",
                $"FINS/TCP server reported node {serverNode}; expected 1..254");

        return (byte)clientNode;
    }

    /// <summary>
    /// 发一帧收一帧。
    ///
    /// 超时预算按 <see cref="FinsBasics.Timeout"/> 挂在整次交换上：UDP 流层不做
    /// 超时（它只有「一条 datagram」的概念，没有请求边界），不在这里兜住就会一直等到
    /// 上层取消；TCP 流层虽有超时，但握手 + 写 + 读分三段，逐段各算一次会把总时延
    /// 放大到三倍。
    /// </summary>
    private async Task<byte[]> ExchangeAsync(
        byte subRequest, Func<byte, byte[]> build, int expectedDataLength, CancellationToken token)
    {
        if (_stream is not { IsOpen: true })
            await EnsureLinkAsync(token).ConfigureAwait(false);

        var stream = _stream ?? throw DriverException.Connection(Protocol, "write", "connection is not open");
        var sid = NextSid();
        var request = build(sid);

        using var cts = CancellationTokenSource.CreateLinkedTokenSource(token);
        cts.CancelAfter(_basics.Timeout);

        try
        {
            byte[] responseFrame;
            if (_basics.Transport == "tcp")
            {
                await stream.WriteAsync(
                    FinsTcpFrame.Build(FinsTcpFrame.CommandFrameSend, 0, request), cts.Token).ConfigureAwait(false);

                var packet = await ReadTcpPacketAsync(stream, cts.Token).ConfigureAwait(false);
                if (packet.Command == FinsTcpFrame.CommandFrameSendError)
                    throw DriverException.ProtocolError(Protocol, "read",
                        $"FINS/TCP frame send error 0x{packet.ErrorCode:X8}");

                if (packet.Command != FinsTcpFrame.CommandFrameSend || packet.ErrorCode != 0)
                    throw DriverException.ProtocolError(Protocol, "read",
                        $"unexpected FINS/TCP frame: command 0x{packet.Command:X8}, error 0x{packet.ErrorCode:X8}");

                responseFrame = packet.Payload;
            }
            else
            {
                await stream.WriteAsync(request, cts.Token).ConfigureAwait(false);
                responseFrame = await ReadDatagramAsync(stream, cts.Token).ConfigureAwait(false);
            }

            var response = FinsMessage.ParseResponse(
                responseFrame, sid, FinsConstants.MainRequestMemoryArea, subRequest, expectedDataLength);

            if (response.EndCode != 0)
                throw new DriverException(
                    FinsEndCode.Classify(response.EndCode), Protocol,
                    subRequest == FinsConstants.SubRequestMemoryAreaRead ? "read" : "write",
                    FinsEndCode.Describe(response.EndCode));

            return response.Data;
        }
        catch (OperationCanceledException) when (!token.IsCancellationRequested)
        {
            throw DriverException.Timeout(Protocol, "read",
                $"no FINS response from node {_basics.TargetNode} within {_basics.Timeout.TotalMilliseconds:0}ms");
        }
        catch (DriverException ex) when (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
        {
            await CloseStreamAsync().ConfigureAwait(false);
            throw;
        }
    }

    /// <summary>按 16 字节外层头里的 length 字段精确读一整包（分片写/分片回都能拼回）。</summary>
    private static async Task<FinsTcpPacket> ReadTcpPacketAsync(IByteStream stream, CancellationToken token)
    {
        var header = new byte[TcpHeaderLength];
        await stream.ReadExactlyAsync(header, token).ConfigureAwait(false);

        // length 计的是 command+error+payload；最长的合法内容是「最大 FINS frame」。
        var limit = TcpLengthPrefix + FinsConstants.MaxMessageBytes;
        var length = BinaryPrimitives.ReadUInt32BigEndian(header.AsSpan(4));
        if (length < 8 || length > limit)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS/TCP length field says {length} bytes; expected 8..{limit}");

        var frame = new byte[TcpLengthPrefix + (int)length];
        header.CopyTo(frame, 0);
        await stream.ReadExactlyAsync(frame.AsMemory(TcpHeaderLength), token).ConfigureAwait(false);
        return FinsTcpFrame.Parse(frame);
    }

    /// <summary>
    /// 收一条完整 UDP datagram 再切片。
    ///
    /// 不用 <c>ReadExactlyAsync</c>：它要求缓冲区长度恰好等于数据报长度，而 FINS
    /// 响应长度随点数变化；预读定长缓冲会要么截断、要么报错。
    /// </summary>
    private static async Task<byte[]> ReadDatagramAsync(IByteStream stream, CancellationToken token)
    {
        var buffer = new byte[UdpByteStream.MaxDatagram];
        var received = await stream.ReadAsync(buffer, token).ConfigureAwait(false);
        if (received == 0)
            throw DriverException.ProtocolError(Protocol, "read", "empty FINS datagram");

        return buffer[..received];
    }

    private byte NextSid() => (byte)(Interlocked.Increment(ref _sid) & 0xFF);

    private async Task CloseStreamAsync()
    {
        var stream = Interlocked.Exchange(ref _stream, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }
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
