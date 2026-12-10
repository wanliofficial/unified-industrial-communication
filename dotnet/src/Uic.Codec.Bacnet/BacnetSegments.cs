using Uic.Driver;

namespace Uic.Codec.Bacnet;

/// <summary>
/// 分段响应的 SegmentACK 与重组器。
///
/// 设备回包超过它声明的 max-APDU 时会拆成多段 ComplexAck：每段 5 字节头
/// （类型/分段位 | invoke-id | 服务码 | sequence | 窗口）+ 一段服务数据。
/// 把第一段当全值是最危险的静默错值——字符串会被截断、数组只读到开头，而且
/// 质量码仍是 good。所以这一段必须独立于「一问一答」的单包解析器。
///
/// 本实现只做**响应侧**重组：主站发出的请求都很小（RPM 已在驱动侧按 1000 字节
/// 分片），请求分段需要另一套 confirmed-request 窗口状态机，收益低、风险高。
/// </summary>
public static class BacnetSegments
{
    /// <summary>
    /// SegmentACK：PDU 类型 0x40、invoke-id、已收到的 sequence、窗口大小、标志字节。
    /// 标志 bit0 = negative（本端认为对端发错了，要求重发）。
    /// </summary>
    public static byte[] BuildSegmentAck(
        byte invokeId, int sequenceNumber, int windowSize = 1, bool negative = false)
    {
        if (sequenceNumber is < 0 or > 0xFF)
            throw DriverException.Address("bacnet", "encode",
                $"segment sequence number {sequenceNumber} out of range (0..255)");
        if (windowSize is < 1 or > 0xFF)
            throw DriverException.Address("bacnet", "encode",
                $"segment window size {windowSize} out of range (1..255)");

        return new[]
        {
            BacnetConstants.ApduSegmentAck,
            invokeId,
            (byte)sequenceNumber,
            (byte)windowSize,
            (byte)(negative ? 1 : 0),
        };
    }
}

/// <summary>一次 <see cref="BacnetSegmentAssembler.TryAccept"/> 的结果。</summary>
public readonly record struct SegmentStep(
    bool Complete, byte[]? Reassembled, byte[]? AckToSend, string? Error)
{
    public bool Failed => Error is not null;
}

/// <summary>
/// 一条分段 ComplexAck 的重组状态：按 invoke-id + 服务码绑定，sequence 必须从 0 连续。
///
/// 上限默认 1 MiB：不是无限吃内存，也不是替设备猜「合理长度」。超限说明对面在
/// 发一条本端根本不该收的巨型报文，应当明确报错而不是把内存吃光。
/// </summary>
public sealed class BacnetSegmentAssembler
{
    public const int DefaultMaxBytes = 1 << 20;

    private readonly byte _invokeId;
    private readonly byte _service;
    private readonly int _maxBytes;
    private readonly List<byte> _buffer = new();

    private int _nextSequence;

    public BacnetSegmentAssembler(byte invokeId, byte service, int maxBytes = DefaultMaxBytes)
    {
        if (maxBytes <= 0)
            throw DriverException.Address("bacnet", "encode",
                $"segment buffer limit {maxBytes} must be positive");

        _invokeId = invokeId;
        _service = service;
        _maxBytes = maxBytes;
    }

    public byte InvokeId => _invokeId;

    public byte Service => _service;

    /// <summary>已收字节数（不含 5 字节段头）。</summary>
    public int BufferedBytes => _buffer.Count;

    /// <summary>下一次必须收到的 sequence；重试时用 <see cref="Reset"/> 归零。</summary>
    public int NextSequence => _nextSequence;

    public void Reset()
    {
        _buffer.Clear();
        _nextSequence = 0;
    }

    /// <summary>
    /// 接收一段。返回 true 表示这一段被接受（可能还没收完）；false 表示协议错，
    /// 具体原因在 <paramref name="step"/>.<see cref="SegmentStep.Error"/>。
    ///
    /// 每接受一段且 more-follows 仍为 1 时，<see cref="SegmentStep.AckToSend"/> 是一条
    /// 现成的 SegmentACK（窗口 1）；末段的 <see cref="SegmentStep.Reassembled"/> 是
    /// 「去掉分段头、还原成普通 ComplexAck」的完整 APDU，可直接交给现有解析器。
    /// </summary>
    public bool TryAccept(ReadOnlySpan<byte> apdu, out SegmentStep step)
    {
        step = default;

        if (apdu.Length < 5)
            return Fail("segmented complex-ack is shorter than its 5-byte header", out step);

        if ((apdu[0] & 0xF0) != BacnetConstants.ApduComplexAck)
            return Fail($"unexpected APDU type 0x{apdu[0]:x2} for a segmented complex-ack", out step);

        if ((apdu[0] & BacnetConstants.ApduSegmented) == 0)
            return Fail("complex-ack is not segmented", out step);

        if (apdu[1] != _invokeId)
            return Fail(
                $"segment carries invoke-id {apdu[1]} but the assembler is for {_invokeId}", out step);

        if (apdu[2] != _service)
            return Fail(
                $"segment is for service 0x{apdu[2]:x2} but the assembler is for 0x{_service:x2}", out step);

        var sequence = apdu[3];
        if (sequence != _nextSequence)
            return Fail(
                $"segment sequence {sequence} out of order; expected {_nextSequence}", out step);

        var payload = apdu[5..];
        if (_buffer.Count + payload.Length > _maxBytes)
            return Fail(
                $"segmented response exceeds the {_maxBytes}-byte reassembly limit", out step);

        _buffer.AddRange(payload.ToArray());
        _nextSequence++;

        if ((apdu[0] & BacnetConstants.ApduMoreFollows) != 0)
        {
            step = new SegmentStep(
                Complete: false,
                Reassembled: null,
                AckToSend: BacnetSegments.BuildSegmentAck(_invokeId, sequence),
                Error: null);
            return true;
        }

        var reassembled = new byte[3 + _buffer.Count];
        reassembled[0] = BacnetConstants.ApduComplexAck;
        reassembled[1] = _invokeId;
        reassembled[2] = _service;
        _buffer.CopyTo(reassembled, 3);

        step = new SegmentStep(true, reassembled, null, null);
        return true;
    }

    private static bool Fail(string error, out SegmentStep step)
    {
        step = new SegmentStep(false, null, null, error);
        return false;
    }
}