using Uic.Codec.Ppi;
using Uic.Driver;
using Uic.Sim.S7;

namespace Uic.Sim.Ppi;

/// <summary>
/// 跑在任意 <see cref="Stream"/> 上的 PPI 从站（pty / 串口服务器 TCP 都行）。
///
/// 两段式事务（spec §1.2）：
/// <code>作业帧 → E5 → 确认 10 DA SA 5C FCS 16 → 数据帧（读）/ E5（写）</code>
///
/// <see cref="TwoPhase"/> 置 false 时走「一阶段」变体：收到作业帧直接回数据帧 / <c>E5</c>。
/// 现场两种从站都存在，主站必须都兼容，从站用例也各测一条。
///
/// 帧边界由 PPI 的 LE 字段决定（长度前缀），所以这里不需要状态机：先读首字节判形态，
/// 再按长度读满。坏帧（FCS/ED 不对）静默丢弃，让主站按超时重发——这与真实从站在
/// 半双工总线噪声下的行为一致。
/// </summary>
public sealed class PpiStreamSlave : IAsyncDisposable
{
    private readonly Stream _stream;
    private readonly S7SlaveModel _model;
    private readonly byte _station;
    private readonly CancellationTokenSource _cts = new();
    private Task? _loop;

    public PpiStreamSlave(Stream stream, S7SlaveModel model, byte station = PpiConstants.DefaultStation, bool twoPhase = true)
    {
        _stream = stream;
        _model = model;
        _station = station;
        TwoPhase = twoPhase;
    }

    public S7SlaveModel Model => _model;

    /// <summary>true = 标准两段式（先 E5、再确认）；false = 一阶段（直接回数据帧）。</summary>
    public bool TwoPhase { get; }

    public void Start() => _loop = Task.Run(() => RunAsync(_cts.Token));

    private async Task RunAsync(CancellationToken token)
    {
        byte[]? pending = null;

        try
        {
            while (!token.IsCancellationRequested)
            {
                var message = await ReadMessageAsync(token).ConfigureAwait(false);

                switch (message.Kind)
                {
                    case PpiMessageKind.Data:
                    {
                        var decoded = PpiFrame.Decode(message.Frame);
                        if (decoded.Error is not null || decoded.Da != _station)
                            continue; // 坏帧 / 不是发给本站：主站超时后会重发

                        if (!TwoPhase)
                        {
                            await SendResponseAsync(message.Frame, token).ConfigureAwait(false);
                            break;
                        }

                        await SendAsync(PpiSlaveHandler.Ack(), token).ConfigureAwait(false);
                        pending = message.Frame;
                        break;
                    }

                    case PpiMessageKind.Confirm:
                    {
                        if (pending is null) break;

                        // 确认帧必须是发给本站的（DA = 本站号、FCS 自洽）。不校验就等于
                        // 「谁的确认都算数」：主站把 DA/SA 写反了也照样通过。
                        var confirm = PpiFrame.Decode(message.Frame);
                        if (confirm.Error is not null ||
                            confirm.Kind != PpiFrameKind.Confirm ||
                            confirm.Da != _station)
                        {
                            break;
                        }

                        await SendResponseAsync(pending, token).ConfigureAwait(false);
                        pending = null;
                        break;
                    }

                    case PpiMessageKind.Ack:
                        break;
                }
            }
        }
        catch (OperationCanceledException)
        {
            // 正常关闭。
        }
        catch (IOException)
        {
            // 对端（pty/TCP）关闭：循环结束。
        }
    }

    /// <summary>
    /// 执行一个作业并把结果发回。写作业的「回什么」由返回码决定：全部接受回 <c>E5</c>
    /// （真实从站的写确认就是单字节），有被拒的项则回带返回码的数据帧，让主站能报出
    /// 「这一项被拒」而不是假装写成功。读作业一律回数据帧。
    /// </summary>
    private async Task SendResponseAsync(byte[] request, CancellationToken token)
    {
        byte[] response;
        try
        {
            response = PpiSlaveHandler.Handle(_model, request);
        }
        catch (DriverException)
        {
            // 无法解析的作业：从站不回答（主站按超时处理），与真实 CPU 对坏请求的沉默一致。
            return;
        }

        var bytes = PpiSlaveHandler.IsWrite(request) && PpiSlaveHandler.WriteAccepted(response)
            ? PpiSlaveHandler.Ack()
            : response;

        await SendAsync(bytes, token).ConfigureAwait(false);
    }

    private async Task SendAsync(byte[] bytes, CancellationToken token)
    {
        await _stream.WriteAsync(bytes.AsMemory(), token).ConfigureAwait(false);
        await _stream.FlushAsync(token).ConfigureAwait(false);
    }

    // ── 流式分帧 ────────────────────────────────────────────────────────

    private enum PpiMessageKind
    {
        Data,
        Confirm,
        Ack,
    }

    private readonly record struct PpiMessage(PpiMessageKind Kind, byte[] Frame);

    private async Task<PpiMessage> ReadMessageAsync(CancellationToken token)
    {
        var head = new byte[1];
        await ReadExactlyAsync(head, token).ConfigureAwait(false);

        switch (head[0])
        {
            case PpiConstants.Ack:
            case PpiConstants.AckAlt:
                return new PpiMessage(PpiMessageKind.Ack, head);

            case PpiConstants.Sd1:
            {
                var frame = new byte[6];
                frame[0] = head[0];
                await ReadExactlyAsync(frame.AsMemory(1, 5), token).ConfigureAwait(false);
                return new PpiMessage(PpiMessageKind.Confirm, frame);
            }

            case PpiConstants.Sd:
            {
                var header = new byte[3]; // LE LER SD2
                await ReadExactlyAsync(header, token).ConfigureAwait(false);
                if (header[2] != PpiConstants.Sd)
                    throw new IOException($"second start delimiter 0x{header[2]:x2} != 0x68");

                var le = header[0];
                var body = new byte[le + 2]; // DA..末数据字节(le) + FCS + ED
                await ReadExactlyAsync(body, token).ConfigureAwait(false);

                var frame = new byte[4 + body.Length];
                frame[0] = head[0];
                header.CopyTo(frame, 1);
                body.CopyTo(frame, 4);
                return new PpiMessage(PpiMessageKind.Data, frame);
            }

            default:
                throw new IOException(
                    $"unexpected PPI start byte 0x{head[0]:x2} (expected 0x68, 0x10, 0xE5, or 0xF9)");
        }
    }

    private async Task ReadExactlyAsync(Memory<byte> buffer, CancellationToken token)
    {
        var read = 0;
        while (read < buffer.Length)
        {
            var n = await _stream.ReadAsync(buffer[read..], token).ConfigureAwait(false);
            if (n == 0) throw new IOException("PPI master closed the stream");
            read += n;
        }
    }

    public async ValueTask DisposeAsync()
    {
        _cts.Cancel();
        if (_loop is not null)
        {
            try { await _loop.ConfigureAwait(false); }
            catch { /* 关闭期异常忽略 */ }
        }

        _cts.Dispose();
    }
}
