using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Iec104;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.Iec104;

/// <summary>
/// IEC 60870-5-104 主站驱动（Snet <c>IDaq</c> 形态）。
///
/// APDU 直接承载于 TCP 字节流：TCP 建链后第一件事是 STARTDT act，等从站回 STARTDT con
/// 才认为数据传输启动；随后发一次总召唤（C_IC_NA_1）做探活——只探读不探写，写探活会
/// 改动产线设备状态，不可接受。连接存活在单例里（<c>Iec104Factory</c> 经
/// <c>InstanceAsync</c> 取回同一实例），断线由读路径的 Connection 分支重连并重做 STARTDT，
/// 序号归零。本轮只落连接生命周期；逐点读/写在后续任务实现。
///
/// 序号（N(S)/N(R)）是 15 位模 32768：发 I 帧自增 N(S)，收 I 帧更新 N(R)。探活收齐快照后
/// 回一个 S 帧把 N(R) 带给从站——这既是协议要求的确认，也让「驱动到底读到了几个 I 帧」
/// 变成可从从站侧观测的事实，漏读一个就对不上。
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
        await EnsureLinkAsync(token).ConfigureAwait(false);
        await StartDataTransferAsync(token).ConfigureAwait(false);
        await ProbeInterrogationAsync(token).ConfigureAwait(false);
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

    /// <summary>
    /// 发一次总召唤并收完整站快照。收齐判定：收到 S 帧（从站的「无更多数据」结束标记）
    /// 或 U 帧；若从站只发数据不发结束标记，则在已收到 I 帧后读空闲超时收尾。
    /// 一条 I 帧都没收到就超时，则如实抛出——空快照不能当成探活成功。
    /// </summary>
    private async Task ProbeInterrogationAsync(CancellationToken token)
    {
        var request = Iec104Asdu.BuildInterrogation(
            DefaultCommonAddress, ioa: 0, Iec104Constants.InterrogationStation);
        await SendIFrameAsync(request, token).ConfigureAwait(false);

        var receivedIFrame = false;
        while (true)
        {
            Iec104Apci.ApciFrame apci;
            try
            {
                (apci, _) = await ReadApduAsync(token).ConfigureAwait(false);
            }
            catch (DriverException ex) when (ex.Kind == ErrorKind.Timeout && receivedIFrame)
            {
                break;
            }

            if (apci.Format == Iec104Apci.Format.I)
            {
                // ReadApduAsync 已把 N(R) 前移到「下一个期望的 I 帧」。
                receivedIFrame = true;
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
    }

    // ── 读 / 写（后续任务实现） ─────────────────────────────────────────

    public override Task<SnetData.OperateResult> ReadAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("iec104: 读取尚未实现（下个任务）"));

    public override Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
        CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("iec104: 写入尚未实现（后续任务）"));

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
        var stream = Interlocked.Exchange(ref _stream, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }
    }
}
