using System.Diagnostics;
using Uic.Domain;
using Uic.Transport;

namespace Uic.Driver.Df1;

/// <summary>
/// 物理串口复用表（DF1 用）。
///
/// 与 MC 的 <c>McSerialBusTable</c> 同构：一条 RS-485/RS-232 总线上通常挂多台从站，
/// 各自在配置里是独立设备，若各自打开同一个 <c>/dev/ttyUSB0</c>，两个 fd 同时读一个 tty
/// 会互相偷字节，表现为「单台跑得通、多台就随机超时」。因此按路径引用计数复用，
/// 事务串行化与帧间隔都挂在这条串口自己的锁上。
///
/// 为什么与 MC 那张表各自独立、不抽公共实现：那张表已在现场验证过，动它的收益是「少一份
/// 几十行的表」，代价是「两种协议的串口行为可能被一次重构同时改坏」。这一版选保守。
/// 代价：**同一个物理口不能同时挂 MC 与 DF1**——配置上按口独占，文档写明。
/// </summary>
internal static class Df1SerialBusTable
{
    private static readonly Dictionary<string, Df1SerialBus> Ports = new(StringComparer.Ordinal);
    private static readonly SemaphoreSlim Gate = new(1, 1);

    public static async Task<Df1SerialBusLease> AcquireAsync(Channel channel)
    {
        var options = channel.Serial ?? throw new ArgumentException("channel.serial is required");

        await Gate.WaitAsync().ConfigureAwait(false);
        try
        {
            if (!Ports.TryGetValue(options.Port, out var bus))
            {
                bus = new Df1SerialBus
                {
                    Port = options.Port,
                    Stream = SerialByteStream.Open(options),
                    Mutex = new SemaphoreSlim(1, 1),
                };
                Ports[options.Port] = bus;
            }

            bus.Refs++;
            return new Df1SerialBusLease(bus, FrameGap(options.Baud));
        }
        finally
        {
            Gate.Release();
        }
    }

    public static async Task ReleaseAsync(Df1SerialBusLease lease)
    {
        await Gate.WaitAsync().ConfigureAwait(false);
        try
        {
            if (!Ports.TryGetValue(lease.Port, out var bus)) return;

            bus.Refs--;
            if (bus.Refs > 0) return;

            Ports.Remove(lease.Port);

            // 先关端口：关闭会让阻塞中的读立刻失败返回，而那个读的 finally 还要再
            // Release 一次，所以信号量不能在这里 Dispose。
            await bus.Stream.DisposeAsync().ConfigureAwait(false);
        }
        finally
        {
            Gate.Release();
        }
    }

    /// <summary>
    /// 帧间隔取串行链路通用的 3.5 字符（每字符按 11 位），DF1 手册没规定帧间隔；
    /// &gt;19200 bps 固定 1.75 ms 不再缩放。它只给全双工从站留转身时间，不是协议要求。
    /// </summary>
    private static TimeSpan FrameGap(int baud)
    {
        if (baud <= 0 || baud > 19200) return TimeSpan.FromMilliseconds(1.75);
        return TimeSpan.FromMilliseconds(3.5 * 11d * 1000d / baud);
    }
}

/// <summary>一条物理串口总线。帧间隔计时挂在总线上而非设备上。</summary>
internal sealed class Df1SerialBus
{
    public required string Port { get; init; }
    public required SerialByteStream Stream { get; init; }
    public required SemaphoreSlim Mutex { get; init; }
    public int Refs;

    private long _lastFrameEnd;

    /// <summary>一次事务结束时调用，作为下一帧静默的起点。</summary>
    public void MarkFrameEnd() => Volatile.Write(ref _lastFrameEnd, Stopwatch.GetTimestamp());

    public async Task WaitFrameGapAsync(TimeSpan gap, CancellationToken ct)
    {
        var last = Volatile.Read(ref _lastFrameEnd);
        if (last == 0 || gap <= TimeSpan.Zero) return;

        var remaining = gap - Stopwatch.GetElapsedTime(last);
        if (remaining <= TimeSpan.Zero) return;

        await Task.Delay(remaining, ct).ConfigureAwait(false);
    }
}

/// <summary>一次串口占用。释放前必须离开事务（<c>Mutex.Release</c>）。</summary>
internal sealed class Df1SerialBusLease
{
    private readonly Df1SerialBus _bus;

    public Df1SerialBusLease(Df1SerialBus bus, TimeSpan frameGap)
    {
        _bus = bus;
        FrameGap = frameGap;
    }

    public string Port => _bus.Port;
    public IByteStream Stream => _bus.Stream;
    public SemaphoreSlim Mutex => _bus.Mutex;
    public TimeSpan FrameGap { get; }

    public void MarkFrameEnd() => _bus.MarkFrameEnd();

    public Task WaitFrameGapAsync(CancellationToken ct) => _bus.WaitFrameGapAsync(FrameGap, ct);
}
