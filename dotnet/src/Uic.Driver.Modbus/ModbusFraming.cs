using System.Buffers.Binary;
using System.Diagnostics;
using System.Text;
using Uic.Codec.Modbus;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.Modbus;

/// <summary>分帧层：一次「写 PDU → 读回完整 PDU」的往返。</summary>
public interface IModbusFraming : IAsyncDisposable
{
    Task<byte[]> RoundTripAsync(byte[] pdu, CancellationToken ct);
}

/// <summary>
/// TCP：MBAP 事务号必须匹配，否则视为「迟到的旧响应」直接失败。
///
/// 只依赖 <see cref="Channel"/> + 站号而不是整个设备/通道上下文：串口/回环等链路
/// 与主站共用同一份分帧实现，帧语义不可能悄悄分叉。
/// </summary>
internal sealed class TcpFraming : IModbusFraming
{
    private static int _txCounter;

    private readonly Channel _channel;
    private readonly int _unitId;
    private IByteStream? _stream;

    public TcpFraming(Channel channel, int unitId)
    {
        _channel = channel;
        _unitId = unitId;
    }

    private static ushort NextTransaction() => (ushort)Interlocked.Increment(ref _txCounter);

    public async Task<byte[]> RoundTripAsync(byte[] pdu, CancellationToken ct)
    {
        _stream ??= await ByteStreams.OpenAsync(_channel, ct).ConfigureAwait(false);

        var tx = NextTransaction();
        var adu = ModbusTcpFrame.Build(tx, (byte)_unitId, pdu);

        await _stream.WriteAsync(adu, ct).ConfigureAwait(false);

        var header = new byte[ModbusTcpFrame.MbapLength];
        await _stream.ReadExactlyAsync(header, ct).ConfigureAwait(false);

        var length = BinaryPrimitives.ReadUInt16BigEndian(header.AsSpan(4, 2));
        if (length is < 2 or > ModbusConstants.MaxAdu)
            throw DriverException.ProtocolError("modbus-tcp", "read", $"invalid MBAP length {length}");

        var body = new byte[length - 1];
        await _stream.ReadExactlyAsync(body, ct).ConfigureAwait(false);

        var full = new byte[ModbusTcpFrame.MbapLength + body.Length];
        header.CopyTo(full, 0);
        body.CopyTo(full, ModbusTcpFrame.MbapLength);

        var (gotTx, _, unit, responsePdu) = ModbusTcpFrame.Parse(full);

        // 事务号不匹配说明链路上有别人的响应（或上一次超时的迟到响应），
        // 直接丢弃比「装作成功」安全。
        if (gotTx != tx)
            throw DriverException.ProtocolError("modbus-tcp", "read",
                $"transaction mismatch: got {gotTx}, want {tx}");

        if (unit != (byte)_unitId && unit != 0)
            throw DriverException.ProtocolError("modbus-tcp", "read",
                $"unit mismatch: got {unit}, want {_unitId}");

        return responsePdu;
    }

    public async ValueTask DisposeAsync()
    {
        if (_stream is not null) await _stream.DisposeAsync().ConfigureAwait(false);
        _stream = null;
    }
}

/// <summary>
/// UDP：一条数据报即一整帧。MBAP 头与 PDU 都在同一条数据报里，所以不能像 TCP 那样
/// 「先读 7 字节头、再按长度读 body」——UDP 是无边界消息，<c>ReadAsync</c> 一次就把整条
/// 数据报交出来，拆成两次定长读必然长度对不上。事务号/单元号校验与 TCP 一致。
/// </summary>
internal sealed class UdpFraming : IModbusFraming
{
    private static int _txCounter;

    private readonly Channel _channel;
    private readonly int _unitId;
    private IByteStream? _stream;

    public UdpFraming(Channel channel, int unitId)
    {
        _channel = channel;
        _unitId = unitId;
    }

    private static ushort NextTransaction() => (ushort)Interlocked.Increment(ref _txCounter);

    public async Task<byte[]> RoundTripAsync(byte[] pdu, CancellationToken ct)
    {
        _stream ??= await ByteStreams.OpenAsync(_channel, ct).ConfigureAwait(false);

        var tx = NextTransaction();
        await _stream.WriteAsync(ModbusTcpFrame.Build(tx, (byte)_unitId, pdu), ct).ConfigureAwait(false);

        // 缓冲按单条 ADU 上限开：一条数据报装的正好是一整帧，多出的字节由 Parse 忽略。
        var buffer = new byte[ModbusConstants.MaxAdu];
        var received = await _stream.ReadAsync(buffer, ct).ConfigureAwait(false);

        if (received == 0)
            throw DriverException.ProtocolError("modbus-udp", "read", "empty datagram");

        var (gotTx, _, unit, responsePdu) = ModbusTcpFrame.Parse(buffer.AsSpan(0, received));

        // UDP 无连接、无重传：事务号不匹配说明收到的是迟到/别人的报文，直接判失败。
        if (gotTx != tx)
            throw DriverException.ProtocolError("modbus-udp", "read",
                $"transaction mismatch: got {gotTx}, want {tx}");

        if (unit != (byte)_unitId && unit != 0)
            throw DriverException.ProtocolError("modbus-udp", "read",
                $"unit mismatch: got {unit}, want {_unitId}");

        return responsePdu;
    }

    public async ValueTask DisposeAsync()
    {
        if (_stream is not null) await _stream.DisposeAsync().ConfigureAwait(false);
        _stream = null;
    }
}

/// <summary>
/// 分帧层的字节通道抽象：把「怎么收发一帧」从「帧长什么样」里拆出来。
///
/// RTU/ASCII 帧逻辑只依赖它，于是同一份代码既能跑串口（<see cref="SerialFramingChannel"/>，
/// 带总线互斥与 3.5 字符静默），也能跑 TCP（<see cref="StreamFramingChannel"/>，可靠有序、
/// 无需静默）。这就是 `modbus-rtu-over-tcp` / `modbus-ascii-over-tcp` 的全部差异所在——
/// 帧格式不变，只是字节来源从串口换成 TCP 流。
/// </summary>
internal interface IFramingChannel : IAsyncDisposable
{
    Task WriteAsync(ReadOnlyMemory<byte> data, CancellationToken ct);
    Task ReadExactlyAsync(Memory<byte> buffer, CancellationToken ct);
    void DiscardInBuffer();

    /// <summary>进入一次事务。串口：拿总线互斥；TCP：无操作。</summary>
    Task EnterAsync(CancellationToken ct);

    /// <summary>离开一次事务（与 <see cref="EnterAsync"/> 配对）。</summary>
    void Exit();

    /// <summary>帧间静默。串口：≥3.5 字符；TCP：立即返回。</summary>
    Task WaitFrameGapAsync(CancellationToken ct);

    /// <summary>标记一次事务结束（作为下一帧静默起点）。串口有意义；TCP 无操作。</summary>
    void MarkFrameEnd();
}

/// <summary>串口通道：按路径复用一条物理串口（见 <see cref="SerialPortTable"/>），带总线互斥与帧间静默。</summary>
internal sealed class SerialFramingChannel : IFramingChannel
{
    private readonly Channel _channel;
    private SerialLease? _lease;

    public SerialFramingChannel(Channel channel) => _channel = channel;

    private async Task<SerialLease> LeaseAsync(CancellationToken ct)
        => _lease ??= await SerialPortTable.AcquireAsync(_channel).ConfigureAwait(false);

    public async Task EnterAsync(CancellationToken ct)
    {
        var lease = await LeaseAsync(ct).ConfigureAwait(false);
        await lease.Mutex.WaitAsync(ct).ConfigureAwait(false);
    }

    public void Exit() => _lease!.Mutex.Release();
    public Task WaitFrameGapAsync(CancellationToken ct) => _lease!.WaitFrameGapAsync(ct);
    public Task WriteAsync(ReadOnlyMemory<byte> data, CancellationToken ct) => _lease!.Stream.WriteAsync(data, ct);
    public Task ReadExactlyAsync(Memory<byte> buffer, CancellationToken ct) => _lease!.Stream.ReadExactlyAsync(buffer, ct);
    public void DiscardInBuffer() => _lease!.Stream.DiscardInBuffer();
    public void MarkFrameEnd() => _lease!.MarkFrameEnd();

    public async ValueTask DisposeAsync()
    {
        if (_lease is not null) await SerialPortTable.ReleaseAsync(_lease).ConfigureAwait(false);
        _lease = null;
    }
}

/// <summary>
/// TCP 通道：一条可靠有序的字节流。不需要总线互斥（每设备一条流，DaqSession 已串行化），
/// 也不需要帧间静默（那是 RS-485 半双工的概念）。RTU/ASCII-over-TCP 共用它。
/// </summary>
internal sealed class StreamFramingChannel : IFramingChannel
{
    private readonly Channel? _channel;
    private IByteStream? _stream;

    /// <summary>生产路径：首次收发时按通道配置打开 TCP 流。</summary>
    public StreamFramingChannel(Channel channel) => _channel = channel;

    /// <summary>测试路径：直接注入一条字节流（如 <see cref="LoopbackStream"/>）。</summary>
    internal StreamFramingChannel(IByteStream stream) => _stream = stream;

    private async Task<IByteStream> StreamAsync(CancellationToken ct)
        => _stream ??= await ByteStreams.OpenAsync(
            _channel ?? throw new InvalidOperationException("stream was neither injected nor configured"), ct)
            .ConfigureAwait(false);

    public Task EnterAsync(CancellationToken ct) => Task.CompletedTask;
    public void Exit() { }
    public Task WaitFrameGapAsync(CancellationToken ct) => Task.CompletedTask;
    public void MarkFrameEnd() { }

    public async Task WriteAsync(ReadOnlyMemory<byte> data, CancellationToken ct)
        => await (await StreamAsync(ct).ConfigureAwait(false)).WriteAsync(data, ct).ConfigureAwait(false);

    public async Task ReadExactlyAsync(Memory<byte> buffer, CancellationToken ct)
        => await (await StreamAsync(ct).ConfigureAwait(false)).ReadExactlyAsync(buffer, ct).ConfigureAwait(false);

    // 尚未打开时无残留可丢；打开后把迟到响应清掉，避免撞进下一次读。
    public void DiscardInBuffer() => _stream?.DiscardInBuffer();

    public async ValueTask DisposeAsync()
    {
        if (_stream is not null) await _stream.DisposeAsync().ConfigureAwait(false);
        _stream = null;
    }
}

/// <summary>
/// RTU：半双工。请求前清空接收缓冲，按功能码推算响应长度，
/// 这样不会把下一帧的字节当成当前帧的尾巴读走。
/// 帧逻辑与链路无关，字节来源由 <see cref="IFramingChannel"/> 决定（串口或 TCP）。
/// </summary>
internal sealed class RtuFraming : IModbusFraming
{
    private readonly IFramingChannel _channel;
    private readonly int _unitId;

    public RtuFraming(IFramingChannel channel, int unitId)
    {
        _channel = channel;
        _unitId = unitId;
    }

    public async Task<byte[]> RoundTripAsync(byte[] pdu, CancellationToken ct)
    {
        await _channel.EnterAsync(ct).ConfigureAwait(false);
        try
        {
            // 串口链路要求帧间至少 3.5 个字符时间；TCP 链路此调用立即返回。
            await _channel.WaitFrameGapAsync(ct).ConfigureAwait(false);

            _channel.DiscardInBuffer();

            var frame = ModbusRtuFrame.Build((byte)_unitId, pdu);
            await _channel.WriteAsync(frame, ct).ConfigureAwait(false);

            // 站号 + 功能码
            var head = new byte[2];
            await _channel.ReadExactlyAsync(head, ct).ConfigureAwait(false);

            var fc = head[1];
            byte[] rest;

            if ((fc & 0x80) != 0)
            {
                rest = new byte[3]; // 异常码 + CRC
                await _channel.ReadExactlyAsync(rest, ct).ConfigureAwait(false);
            }
            else if (fc is >= ModbusConstants.FcReadCoils and <= ModbusConstants.FcReadInputRegs
                     or ModbusConstants.FcReadFileRecord)
            {
                // FC1..4 与 FC20 的响应都是「功能码 + 后续字节数 + 数据」，
                // 字节数就是剩余长度（不含本字节与 CRC）。FC20 不单列一个分支会落到
                // 下面的「固定 6 字节」读法，把文件记录数据读成帧错位。
                var bc = new byte[1];
                await _channel.ReadExactlyAsync(bc, ct).ConfigureAwait(false);

                if (bc[0] == 0 || bc[0] > 250)
                    throw DriverException.ProtocolError("modbus-rtu", "read",
                        $"invalid byte count {bc[0]} in response");

                rest = new byte[1 + bc[0] + 2];
                rest[0] = bc[0];
                await _channel.ReadExactlyAsync(rest.AsMemory(1), ct).ConfigureAwait(false);
            }
            else if (fc == ModbusConstants.FcWriteFileRecord)
            {
                // FC21 的响应把整个请求回显回来：帧 = 站号(1) + PDU + CRC(2)，
                // head 已读掉站号与功能码 2 字节，剩余 pdu.Length + 1 字节。
                rest = new byte[pdu.Length + 1];
                await _channel.ReadExactlyAsync(rest, ct).ConfigureAwait(false);
            }
            else
            {
                rest = new byte[6]; // addr(2) + value/qty(2) + CRC(2)
                await _channel.ReadExactlyAsync(rest, ct).ConfigureAwait(false);
            }

            var full = new byte[2 + rest.Length];
            head.CopyTo(full, 0);
            rest.CopyTo(full, 2);

            var (unit, responsePdu) = ModbusRtuFrame.Parse(full);

            if (unit != (byte)_unitId)
                throw DriverException.ProtocolError("modbus-rtu", "read",
                    $"unit mismatch: got {unit}, want {_unitId}");

            return responsePdu;
        }
        finally
        {
            // 事务无论成功还是超时，都从「最后一次总线活动」重新计时：
            // 超时后马上重发会把上一帧的迟到响应撞进新事务。
            _channel.MarkFrameEnd();
            _channel.Exit();
        }
    }

    /// <summary>测试用：暴露底层通道，便于断言变体接的是流还是串口。</summary>
    internal IFramingChannel Channel => _channel;

    public ValueTask DisposeAsync() => _channel.DisposeAsync();
}

/// <summary>ASCII：以 CRLF 为帧尾，逐字节读到边界为止。同样与链路无关（串口或 TCP）。</summary>
internal sealed class AsciiFraming : IModbusFraming
{
    private readonly IFramingChannel _channel;
    private readonly int _unitId;

    public AsciiFraming(IFramingChannel channel, int unitId)
    {
        _channel = channel;
        _unitId = unitId;
    }

    public async Task<byte[]> RoundTripAsync(byte[] pdu, CancellationToken ct)
    {
        await _channel.EnterAsync(ct).ConfigureAwait(false);
        try
        {
            // ASCII 同样按帧间隔发送：串口链路上静默时间由物理层决定，与封装格式无关；
            // TCP 链路此调用立即返回。
            await _channel.WaitFrameGapAsync(ct).ConfigureAwait(false);

            _channel.DiscardInBuffer();

            var frame = ModbusAsciiFrame.Build((byte)_unitId, pdu);
            await _channel.WriteAsync(Encoding.ASCII.GetBytes(frame), ct).ConfigureAwait(false);

            var bytes = new List<byte>(64);
            var one = new byte[1];

            // 先等起始冒号，再读到 CRLF：串口上可能先收到噪声字节。
            while (bytes.Count == 0)
            {
                await _channel.ReadExactlyAsync(one, ct).ConfigureAwait(false);
                if (one[0] == ModbusAsciiFrame.Start) bytes.Add(one[0]);
            }

            while (true)
            {
                await _channel.ReadExactlyAsync(one, ct).ConfigureAwait(false);
                bytes.Add(one[0]);

                if (bytes.Count >= 2 && bytes[^2] == (byte)'\r' && bytes[^1] == (byte)'\n') break;

                if (bytes.Count > ModbusAsciiFrame.MaxFrameBytes)
                    throw DriverException.ProtocolError("modbus-ascii", "read",
                        $"frame exceeds {ModbusAsciiFrame.MaxFrameBytes} bytes");
            }

            var (unit, responsePdu) = ModbusAsciiFrame.Parse(Encoding.ASCII.GetString(bytes.ToArray()));

            if (unit != (byte)_unitId)
                throw DriverException.ProtocolError("modbus-ascii", "read",
                    $"unit mismatch: got {unit}, want {_unitId}");

            return responsePdu;
        }
        finally
        {
            _channel.MarkFrameEnd();
            _channel.Exit();
        }
    }

    /// <summary>测试用：暴露底层通道，便于断言变体接的是流还是串口。</summary>
    internal IFramingChannel Channel => _channel;

    public ValueTask DisposeAsync() => _channel.DisposeAsync();
}

/// <summary>
/// 物理串口复用表。
///
/// 一条 RS-485 总线上通常挂多台从站，每台在配置里是独立设备。如果每个设备
/// 各自打开同一个 /dev/ttyUSB0，Linux 上两个 fd 同时读一个 tty 会互相偷字节，
/// 表现是「单台跑得通，多台就随机超时」。因此按路径引用计数复用，事务串行化
/// 交给每个端口自己的一把锁。
/// </summary>
internal static class SerialPortTable
{
    private static readonly Dictionary<string, SerialBus> Ports = new(StringComparer.Ordinal);
    private static readonly SemaphoreSlim Gate = new(1, 1);

    public static async Task<SerialLease> AcquireAsync(Channel channel)
    {
        var options = channel.Serial ?? throw new ArgumentException("channel.serial is required");

        await Gate.WaitAsync().ConfigureAwait(false);
        try
        {
            if (!Ports.TryGetValue(options.Port, out var bus))
            {
                bus = new SerialBus
                {
                    Port = options.Port,
                    Stream = SerialByteStream.Open(options),
                    Mutex = new SemaphoreSlim(1, 1),
                };
                Ports[options.Port] = bus;
            }

            bus.Refs++;
            return new SerialLease(bus, ModbusSerialTiming.FrameGap(options.Baud));
        }
        finally
        {
            Gate.Release();
        }
    }

    public static async Task ReleaseAsync(SerialLease lease)
    {
        await Gate.WaitAsync().ConfigureAwait(false);
        try
        {
            if (!Ports.TryGetValue(lease.Port, out var bus)) return;

            bus.Refs--;
            if (bus.Refs > 0) return;

            Ports.Remove(lease.Port);

            // 先关端口：关闭会让阻塞中的读立刻失败返回，而那个读的 finally
            // 还要再 Release 一次，所以信号量不能在这里 Dispose。
            // SemaphoreSlim 除 AvailableWaitHandle 外不持有非托管资源，
            // 交给 GC 即可。
            await bus.Stream.DisposeAsync().ConfigureAwait(false);
        }
        finally
        {
            Gate.Release();
        }
    }
}

/// <summary>
/// 一条物理串口总线。帧间隔的计时必须挂在总线上而不是设备上：
/// 同一根 RS-485 上多台从站轮流发请求，静默时间是全总线共享的。
/// </summary>
internal sealed class SerialBus
{
    public required string Port { get; init; }
    public required SerialByteStream Stream { get; init; }
    public required SemaphoreSlim Mutex { get; init; }
    public int Refs;

    private long _lastFrameEnd;

    /// <summary>一次事务结束（成功或超时）时调用，作为下一帧静默的起点。</summary>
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

/// <summary>Modbus over Serial Line 的帧间静默。</summary>
internal static class ModbusSerialTiming
{
    /// <summary>
    /// 3.5 个字符时间（每字符按 11 位：1 起始 + 8 数据 + 1 校验 + 1 停止）。
    /// 规范对 &gt;19200 bps 的链路规定固定 1.75 ms，不再按波特率缩放；
    /// 低速链路必须按实际波特率算，9600 bps 时约 4 ms。
    /// </summary>
    public static TimeSpan FrameGap(int baud)
    {
        if (baud <= 0) return TimeSpan.FromMilliseconds(1.75);
        if (baud > 19200) return TimeSpan.FromMilliseconds(1.75);
        return TimeSpan.FromMilliseconds(3.5 * 11d * 1000d / baud);
    }
}

internal sealed class SerialLease
{
    private readonly SerialBus _bus;

    public SerialLease(SerialBus bus, TimeSpan frameGap)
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