using Uic.Codec.Df1;

namespace Uic.Sim.Df1;

/// <summary>
/// 跑在任意 <see cref="Stream"/> 上的全双工 DF1 从站。
///
/// 链路层流程（p.4-11）：收到完整帧 → 校验 BCC/CRC → 回 <c>DLE ACK</c>（坏帧回
/// <c>DLE NAK</c>）→ 发回包帧 → 等主站 <c>DLE ACK</c>。收到 <c>DLE ENQ</c> 表示主站
/// 没收到上一次响应，重发同一回包帧。
///
/// 为什么用 <see cref="Df1LinkParser"/> 而不是自己扫 <c>DLE ETX</c>：报文里的 <c>10 10</c>
/// 是数据 <c>10</c>，扫描会把含 <c>10 10 03</c> 的帧切错。帧边界的知识只有 codec 一处。
/// </summary>
public sealed class Df1StreamSlave : IAsyncDisposable
{
    private readonly Stream _stream;
    private readonly Df1SlaveModel _model;
    private readonly Df1SlaveHandler _handler;
    private readonly Df1ChecksumKind _checksum;
    private readonly CancellationTokenSource _cts = new();
    private Task? _loop;

    public Df1StreamSlave(Stream stream, Df1SlaveModel model, Df1ChecksumKind checksum = Df1ChecksumKind.Bcc)
    {
        _stream = stream;
        _model = model;
        _handler = new Df1SlaveHandler(model);
        _checksum = checksum;
    }

    public Df1SlaveModel Model => _model;

    public void Start() => _loop = Task.Run(() => RunAsync(_cts.Token));

    private async Task RunAsync(CancellationToken token)
    {
        var parser = new Df1LinkParser(_checksum);
        var pending = new List<Df1LinkEvent>();
        byte[]? lastReply = null;

        try
        {
            while (!token.IsCancellationRequested)
            {
                var ev = await ReadEventAsync(parser, pending, token).ConfigureAwait(false);

                switch (ev.Kind)
                {
                    case Df1LinkEventKind.Frame:
                        if (!Df1Checksum.Verify(ev.Payload!, ev.Check!, _checksum))
                        {
                            await SendAsync(new[] { Df1Constants.Dle, Df1Constants.Nak }, token)
                                .ConfigureAwait(false);
                            continue;
                        }

                        // 先 ACK 再回包（p.4-11 的时序）；两帧连续写，主站按状态机分开。
                        await SendAsync(new[] { Df1Constants.Dle, Df1Constants.Ack }, token)
                            .ConfigureAwait(false);

                        lastReply = _handler.Handle(ev.Payload!);
                        await SendFrameAsync(lastReply, token).ConfigureAwait(false);
                        break;

                    case Df1LinkEventKind.Enq:
                        // 主站没收到上一次响应：原样重发。
                        if (lastReply is not null)
                            await SendFrameAsync(lastReply, token).ConfigureAwait(false);
                        break;

                    case Df1LinkEventKind.Ack:
                    case Df1LinkEventKind.Nak:
                    case Df1LinkEventKind.Eot:
                        break;

                    case Df1LinkEventKind.Error:
                        // 帧内非法转义：整帧已丢，回 NAK 让主站重发。
                        await SendAsync(new[] { Df1Constants.Dle, Df1Constants.Nak }, token)
                            .ConfigureAwait(false);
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
        finally
        {
            parser.Reset();
        }
    }

    private async Task<Df1LinkEvent> ReadEventAsync(
        Df1LinkParser parser, List<Df1LinkEvent> pending, CancellationToken token)
    {
        while (pending.Count == 0)
        {
            var buffer = new byte[256];
            var n = await _stream.ReadAsync(buffer.AsMemory(), token).ConfigureAwait(false);
            if (n == 0) throw new IOException("DF1 master closed the stream");
            pending.AddRange(parser.Feed(buffer.AsSpan(0, n)));
        }

        var first = pending[0];
        pending.RemoveAt(0);
        return first;
    }

    private Task SendFrameAsync(byte[] payload, CancellationToken token)
        => SendAsync(Df1Frame.Encode(payload, _checksum), token);

    private async Task SendAsync(byte[] bytes, CancellationToken token)
    {
        await _stream.WriteAsync(bytes.AsMemory(), token).ConfigureAwait(false);
        await _stream.FlushAsync(token).ConfigureAwait(false);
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
