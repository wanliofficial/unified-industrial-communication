namespace Uic.Tests;

/// <summary>
/// 把 <see cref="PtyPair"/> 的 master fd 包成 <see cref="Stream"/>，给只认
/// <see cref="Stream"/> 的从站（<c>Mc1cStreamSlave</c>）用。
///
/// 读按 50 ms 切片轮询，好让关闭时能及时退出（pty 上的阻塞读只有内核关闭 fd 才会被打断）；
/// <see cref="ReadAsync"/> 必须在这里看取消令牌，否则从站 dispose 会永远等在那个读上。
///
/// 两个 1C 回环（三菱格式 4、汇川）共用这一份适配，避免各写一遍 pty 生命周期。
/// </summary>
internal sealed class PtyMasterStream : Stream
{
    private readonly PtyPair _pty;

    public PtyMasterStream(PtyPair pty) => _pty = pty;

    public override bool CanRead => true;
    public override bool CanSeek => false;
    public override bool CanWrite => true;
    public override long Length => throw new NotSupportedException();

    public override long Position
    {
        get => throw new NotSupportedException();
        set => throw new NotSupportedException();
    }

    public override void Flush() { }

    public override int Read(byte[] buffer, int offset, int count)
        => Read(buffer.AsSpan(offset, count));

    public override int Read(Span<byte> buffer)
    {
        while (true)
        {
            var n = _pty.Read(buffer, TimeSpan.FromMilliseconds(50));
            if (n > 0) return n;
            if (n < 0) return 0; // 对端关闭：当 EOF，让从站循环退出
        }
    }

    public override ValueTask<int> ReadAsync(Memory<byte> buffer, CancellationToken ct = default)
    {
        while (true)
        {
            ct.ThrowIfCancellationRequested();

            var n = _pty.Read(buffer.Span, TimeSpan.FromMilliseconds(50));
            if (n > 0) return new ValueTask<int>(n);
            if (n < 0) return new ValueTask<int>(0); // 对端关闭：当 EOF
        }
    }

    public override void Write(byte[] buffer, int offset, int count)
        => _pty.Write(buffer.AsSpan(offset, count));

    public override void Write(ReadOnlySpan<byte> buffer) => _pty.Write(buffer);

    public override ValueTask WriteAsync(ReadOnlyMemory<byte> buffer, CancellationToken ct = default)
    {
        _pty.Write(buffer.Span);
        return ValueTask.CompletedTask;
    }

    public override long Seek(long offset, SeekOrigin origin) => throw new NotSupportedException();

    public override void SetLength(long value) => throw new NotSupportedException();
}
