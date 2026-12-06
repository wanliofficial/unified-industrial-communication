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
/// 只依赖 <see cref="Channel"/> + 站号而不是整个 <c>OpenContext</c>：旧 <c>IDriver</c>
/// 路径与新 <c>IDaq</c> 路径共用同一份分帧实现，两条链路的帧语义不可能悄悄分叉。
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
/// RTU：半双工。请求前清空接收缓冲，按功能码推算响应长度，
/// 这样不会把下一帧的字节当成当前帧的尾巴读走。
/// </summary>
internal sealed class RtuFraming : IModbusFraming
{
    private readonly Channel _channel;
    private readonly int _unitId;
    private SerialLease? _lease;

    public RtuFraming(Channel channel, int unitId)
    {
        _channel = channel;
        _unitId = unitId;
    }

    public async Task<byte[]> RoundTripAsync(byte[] pdu, CancellationToken ct)
    {
        _lease ??= await SerialPortTable.AcquireAsync(_channel).ConfigureAwait(false);

        await _lease.Mutex.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            // Modbus over Serial Line 要求帧间至少 3.5 个字符时间。共享端口上
            // 多台从站交替发请求，缺了这段静默，部分仪表会直接丢帧。
            await _lease.WaitFrameGapAsync(ct).ConfigureAwait(false);

            _lease.Stream.DiscardInBuffer();

            var frame = ModbusRtuFrame.Build((byte)_unitId, pdu);
            await _lease.Stream.WriteAsync(frame, ct).ConfigureAwait(false);

            // 站号 + 功能码
            var head = new byte[2];
            await _lease.Stream.ReadExactlyAsync(head, ct).ConfigureAwait(false);

            var fc = head[1];
            byte[] rest;

            if ((fc & 0x80) != 0)
            {
                rest = new byte[3]; // 异常码 + CRC
                await _lease.Stream.ReadExactlyAsync(rest, ct).ConfigureAwait(false);
            }
            else if (fc is >= ModbusConstants.FcReadCoils and <= ModbusConstants.FcReadInputRegs
                     or ModbusConstants.FcReadFileRecord)
            {
                // FC1..4 与 FC20 的响应都是「功能码 + 后续字节数 + 数据」，
                // 字节数就是剩余长度（不含本字节与 CRC）。FC20 不单列一个分支会落到
                // 下面的「固定 6 字节」读法，把文件记录数据读成帧错位。
                var bc = new byte[1];
                await _lease.Stream.ReadExactlyAsync(bc, ct).ConfigureAwait(false);

                if (bc[0] == 0 || bc[0] > 250)
                    throw DriverException.ProtocolError("modbus-rtu", "read",
                        $"invalid byte count {bc[0]} in response");

                rest = new byte[1 + bc[0] + 2];
                rest[0] = bc[0];
                await _lease.Stream.ReadExactlyAsync(rest.AsMemory(1), ct).ConfigureAwait(false);
            }
            else if (fc == ModbusConstants.FcWriteFileRecord)
            {
                // FC21 的响应把整个请求回显回来：帧 = 站号(1) + PDU + CRC(2)，
                // head 已读掉站号与功能码 2 字节，剩余 pdu.Length + 1 字节。
                rest = new byte[pdu.Length + 1];
                await _lease.Stream.ReadExactlyAsync(rest, ct).ConfigureAwait(false);
            }
            else
            {
                rest = new byte[6]; // addr(2) + value/qty(2) + CRC(2)
                await _lease.Stream.ReadExactlyAsync(rest, ct).ConfigureAwait(false);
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
            _lease.MarkFrameEnd();
            _lease.Mutex.Release();
        }
    }

    public async ValueTask DisposeAsync()
    {
        if (_lease is not null) await SerialPortTable.ReleaseAsync(_lease).ConfigureAwait(false);
        _lease = null;
    }
}

/// <summary>ASCII：以 CRLF 为帧尾，逐字节读到边界为止。</summary>
internal sealed class AsciiFraming : IModbusFraming
{
    private readonly Channel _channel;
    private readonly int _unitId;
    private SerialLease? _lease;

    public AsciiFraming(Channel channel, int unitId)
    {
        _channel = channel;
        _unitId = unitId;
    }

    public async Task<byte[]> RoundTripAsync(byte[] pdu, CancellationToken ct)
    {
        _lease ??= await SerialPortTable.AcquireAsync(_channel).ConfigureAwait(false);

        await _lease.Mutex.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            // ASCII 同样按帧间隔发送：总线上混挂 RTU/ASCII 仪表时，
            // 静默时间由物理层决定，与封装格式无关。
            await _lease.WaitFrameGapAsync(ct).ConfigureAwait(false);

            _lease.Stream.DiscardInBuffer();

            var frame = ModbusAsciiFrame.Build((byte)_unitId, pdu);
            await _lease.Stream.WriteAsync(Encoding.ASCII.GetBytes(frame), ct).ConfigureAwait(false);

            var bytes = new List<byte>(64);
            var one = new byte[1];

            // 先等起始冒号，再读到 CRLF：串口上可能先收到噪声字节。
            while (bytes.Count == 0)
            {
                await _lease.Stream.ReadExactlyAsync(one, ct).ConfigureAwait(false);
                if (one[0] == ModbusAsciiFrame.Start) bytes.Add(one[0]);
            }

            while (true)
            {
                await _lease.Stream.ReadExactlyAsync(one, ct).ConfigureAwait(false);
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
            _lease.MarkFrameEnd();
            _lease.Mutex.Release();
        }
    }

    public async ValueTask DisposeAsync()
    {
        if (_lease is not null) await SerialPortTable.ReleaseAsync(_lease).ConfigureAwait(false);
        _lease = null;
    }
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