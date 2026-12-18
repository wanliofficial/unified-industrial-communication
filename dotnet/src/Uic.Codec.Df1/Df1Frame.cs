namespace Uic.Codec.Df1;

/// <summary>
/// 链路层组帧：`DLE STX` + 应用层报文（<c>DLE</c> 双写）+ `DLE ETX` + 校验（p.5-3）。
///
/// 两条容易写错、手册专门提醒过的规则（p.5-4）：
/// <list type="bullet">
/// <item>数据里的 <c>10</c> 发成 <c>10 10</c>，但校验只算**一个**；</item>
/// <item>BCC 本身等于 <c>10</c> 时**不**双写（「send it as 10 and not 10 10」）。</item>
/// </list>
/// 第二条正是「数据转义」与「校验转义」的区别：只有报文正文转义。
/// </summary>
public static class Df1Frame
{
    /// <summary>把应用层报文封成完整帧（含校验字节）。</summary>
    public static byte[] Encode(ReadOnlySpan<byte> payload, Df1ChecksumKind kind)
    {
        var frame = new List<byte>(payload.Length + 8) { Df1Constants.Dle, Df1Constants.Stx };

        foreach (var b in payload)
        {
            frame.Add(b);
            if (b == Df1Constants.Dle) frame.Add(Df1Constants.Dle);
        }

        frame.Add(Df1Constants.Dle);
        frame.Add(Df1Constants.Etx);
        frame.AddRange(Df1Checksum.Compute(payload, kind));

        return frame.ToArray();
    }
}

/// <summary>链路层事件。`Frame` 带应用层报文与校验字节，`Error` 带原因。</summary>
public enum Df1LinkEventKind
{
    Ack,
    Nak,
    Enq,
    Eot,
    Frame,
    Error,
}

/// <summary>一次解析产物。只有 <see cref="Df1LinkEventKind.Frame"/> 带报文。</summary>
public readonly record struct Df1LinkEvent(
    Df1LinkEventKind Kind, byte[]? Payload = null, byte[]? Check = null, string? Error = null)
{
    public static Df1LinkEvent Of(Df1LinkEventKind kind) => new(kind);

    public static Df1LinkEvent Fail(string message) => new(Df1LinkEventKind.Error, Error: message);
}

/// <summary>
/// 字节流 → 链路层事件的状态机。
///
/// 为什么不用「扫 <c>DLE ETX</c> 找边界」：`DLE` 在报文里是转义符，`10 10` 是数据
/// `10`，`10 03` 才是帧止；扫描会把含 `10 10 03` 的报文切错。状态机按「帧外/帧内」
/// 两种 <c>DLE</c> 语义走，转义规则只有这一处。
///
/// 帧外的非 <c>DLE</c> 字节一律丢弃（p.4-7：接收方在收到 <c>DLE STX</c> 或
/// <c>DLE ENQ</c> 之前不管任何输入）——串口上电噪声不该被当成协议错。
///
/// 校验方式在构造期固定：BCC 收 1 字节、CRC 收 2 字节。收错长度由
/// <see cref="Df1Checksum.Verify"/> 判负，状态机不替它猜。
/// </summary>
public sealed class Df1LinkParser
{
    private enum State
    {
        Idle,
        Escape,
        Body,
        BodyEscape,
        Tail,
    }

    private readonly Df1ChecksumKind _kind;
    private readonly List<byte> _buffer = new(256);
    private State _state = State.Idle;
    private byte _low;
    private bool _haveLow;

    public Df1LinkParser(Df1ChecksumKind kind) => _kind = kind;

    /// <summary>校验方式（与通道设置一致）。</summary>
    public Df1ChecksumKind Kind => _kind;

    /// <summary>丢弃半截状态。重连、超时清场后调用。</summary>
    public void Reset()
    {
        _state = State.Idle;
        _buffer.Clear();
        _haveLow = false;
    }

    /// <summary>喂一段字节，返回这次喂出来的事件（顺序与字节顺序一致）。</summary>
    public IReadOnlyList<Df1LinkEvent> Feed(ReadOnlySpan<byte> bytes)
    {
        var events = new List<Df1LinkEvent>();

        foreach (var b in bytes)
        {
            switch (_state)
            {
                case State.Idle:
                    // 帧外噪声：手册要求忽略，直到看见 DLE。
                    if (b == Df1Constants.Dle) _state = State.Escape;
                    break;

                case State.Escape:
                    switch (b)
                    {
                        case Df1Constants.Stx:
                            _buffer.Clear();
                            _haveLow = false;
                            _state = State.Body;
                            break;

                        case Df1Constants.Ack:
                            _state = State.Idle;
                            events.Add(Df1LinkEvent.Of(Df1LinkEventKind.Ack));
                            break;

                        case Df1Constants.Nak:
                            _state = State.Idle;
                            events.Add(Df1LinkEvent.Of(Df1LinkEventKind.Nak));
                            break;

                        case Df1Constants.Enq:
                            _state = State.Idle;
                            events.Add(Df1LinkEvent.Of(Df1LinkEventKind.Enq));
                            break;

                        case Df1Constants.Eot:
                            _state = State.Idle;
                            events.Add(Df1LinkEvent.Of(Df1LinkEventKind.Eot));
                            break;

                        case Df1Constants.Dle:
                            _state = State.Idle;
                            events.Add(Df1LinkEvent.Fail("DLE DLE outside a message frame"));
                            break;

                        default:
                            _state = State.Idle;
                            events.Add(Df1LinkEvent.Fail(
                                $"unexpected control byte 0x{b:X2} after DLE"));
                            break;
                    }

                    break;

                case State.Body:
                    if (b == Df1Constants.Dle) _state = State.BodyEscape;
                    else _buffer.Add(b);
                    break;

                case State.BodyEscape:
                    if (b == Df1Constants.Dle)
                    {
                        _buffer.Add(Df1Constants.Dle); // 转义的数据 10
                        _state = State.Body;
                        break;
                    }

                    if (b == Df1Constants.Etx)
                    {
                        _state = State.Tail;
                        _haveLow = false;
                        break;
                    }

                    // 帧内的 DLE 只能跟 DLE 或 ETX；跟别的说明帧已错位，整帧丢弃。
                    _state = State.Idle;
                    _buffer.Clear();
                    events.Add(Df1LinkEvent.Fail($"illegal escape 0x{b:X2} inside a message frame"));
                    break;

                case State.Tail:
                    if (_kind == Df1ChecksumKind.Bcc)
                    {
                        events.Add(Frame(new[] { b }));
                        break;
                    }

                    if (!_haveLow)
                    {
                        _low = b;
                        _haveLow = true;
                        break;
                    }

                    events.Add(Frame(new[] { _low, b }));
                    break;
            }
        }

        return events;

        Df1LinkEvent Frame(byte[] check)
        {
            var payload = _buffer.ToArray();
            _buffer.Clear();
            _state = State.Idle;
            return new Df1LinkEvent(Df1LinkEventKind.Frame, payload, check);
        }
    }
}
