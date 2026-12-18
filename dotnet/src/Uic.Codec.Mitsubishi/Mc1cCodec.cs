using System.Buffers.Binary;
using System.Globalization;
using System.Text;
using Uic.Driver;
using TextEncoding = System.Text.Encoding;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 计算机链接 1C 帧的封拆。帧口径见 <see cref="Mc1cConstants"/>：
///
/// <code>
/// 请求  ENQ | 站号 2 | PC 号 2 | 命令 2 | 消息等待 1 | 软元件码 1-2 + 编号 4/3 | 点数 2 | [写数据] | 和校验 2
/// 响应  STX | 站号 2 | PC 号 2 | 数据 | ETX | 和校验 2        （读，正常）
///       ACK | 站号 2 | PC 号 2                              （写，正常，无和校验）
///       NAK | 站号 2 | PC 号 2 | 错误码 2                     （异常，无和校验）
/// </code>
///
/// 上面是**格式 1**。格式 4 在每种报文的和校验之后追加 <c>CR LF</c>（p.32），报文体
/// 与和校验范围不变（<c>CR LF</c> 不在和校验范围内，p.37）。格式由 <see cref="Format"/>
/// 决定，用 <see cref="For"/> 取实例；<see cref="Instance"/> 是格式 1。
///
/// 为什么 <see cref="HeaderLength"/> 是 **1**（控制码）：1C 没有副头也没有长度字段，
/// 整帧长度只能由「控制码 + 请求点数」推。先读 1 字节控制码，再让
/// <see cref="ResponseBodyLength"/> 算剩余——这正好落进驱动既有的
/// 「读头 → 按长度读剩余」模型，3E/1E 的路径一行都不用改。
///
/// 站参数借用 <see cref="McStation"/>：1C 用 <c>Station</c>/<c>Pc</c> 表示站号/PC 号，
/// 用 <c>MonitorTimer</c> 表示**消息等待**（0–15，单位 10 ms，p.345），
/// <c>Network</c> 与 <c>IoModule</c> 必须为 0（1C 没有网络号，p.52）。
///
/// 帧体只此一份：厂商差异全在 <see cref="Table"/>（软元件名、线上码、编号基数、站号上限）。
/// 三菱 ACPU 与汇川 H1U/H2U/H3U 的计算机链接是同一套控制码与和校验，换表即可换厂商。
/// </summary>
public sealed class Mc1cCodec : IMcCodec
{
    private static readonly Mc1cCodec MelsecFormat1 = new(Mc1cFormat.Format1, Mc1cProfiles.Melsec);
    private static readonly Mc1cCodec MelsecFormat4 = new(Mc1cFormat.Format4, Mc1cProfiles.Melsec);

    /// <summary>格式 1 的实例（从站默认 / 向后兼容）。</summary>
    public static Mc1cCodec Instance => MelsecFormat1;

    /// <summary>
    /// 按消息封装格式取实例。格式 1 与格式 4 只差尾部 <c>CR LF</c>，报文体/软元件表/
    /// 和校验范围完全相同，所以是同一个 codec 的两种配置，而不是两个 codec。
    /// </summary>
    public static Mc1cCodec For(Mc1cFormat format) => For(format, Mc1cProfiles.Melsec);

    /// <summary>
    /// 按「消息封装格式 + 厂商 1C 表」取实例。三菱的两个格式是常驻单例（历史调用点按引用
    /// 比较）；其余表每次构造一个——codec 无状态，换来的是「表」这一唯一可变维度不必缓存。
    /// </summary>
    public static Mc1cCodec For(Mc1cFormat format, Mc1cDeviceTable? table)
    {
        table ??= Mc1cProfiles.Melsec;

        if (ReferenceEquals(table, Mc1cProfiles.Melsec))
            return format switch
            {
                Mc1cFormat.Format1 => MelsecFormat1,
                Mc1cFormat.Format4 => MelsecFormat4,
                _ => throw new ArgumentOutOfRangeException(
                    nameof(format), format, "unsupported 1C frame format"),
            };

        GuardFormat(format);
        return new Mc1cCodec(format, table);
    }

    private static void GuardFormat(Mc1cFormat format)
    {
        if (format is not (Mc1cFormat.Format1 or Mc1cFormat.Format4))
            throw new ArgumentOutOfRangeException(nameof(format), format, "unsupported 1C frame format");
    }

    private Mc1cCodec(Mc1cFormat format, Mc1cDeviceTable table)
    {
        Format = format;
        Table = table;
    }

    /// <summary>消息封装格式（格式 1 / 格式 4）。</summary>
    public Mc1cFormat Format { get; }

    /// <summary>厂商 1C 表：软元件名、编号基数、站号上限。</summary>
    public Mc1cDeviceTable Table { get; }

    /// <summary>1C 没有二进制/ASCII 之分；这一维只为让 <see cref="McDialect"/> 有值。</summary>
    public McEncoding Encoding => McEncoding.Binary;

    public string Protocol => Table.Protocol;

    /// <summary>只读控制码 1 字节：回包剩余长度由控制码 + 请求点数决定。</summary>
    public int HeaderLength => 1;

    public int MaxReadBits => Mc1cConstants.MaxReadBits;

    public int MaxWriteBits => Mc1cConstants.MaxWriteBits;

    public int MaxReadWords => Mc1cConstants.MaxReadWords;

    public int MaxWriteWords => Mc1cConstants.MaxWriteWords;

    /// <summary>1C 的数据区是 ASCII 文本：位每点 1 字符、字每字 4 字符。</summary>
    public int WireDataLength(int count, bool bits) => bits ? count : count * 4;

    // ── 组帧 ────────────────────────────────────────────────────────────

    public byte[] BuildRead(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        string? protocol = null)
    {
        protocol ??= Protocol;
        McGuards.GuardRange(device, offset, count, bits,
            Mc1cConstants.MaxPoints(bits, write: false), protocol);

        return Build(station, bits ? Mc1cConstants.CommandReadBits : Mc1cConstants.CommandReadWords,
            device, offset, count, ReadOnlySpan<byte>.Empty, protocol);
    }

    public byte[] BuildWrite(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        ReadOnlySpan<byte> data, string? protocol = null)
    {
        protocol ??= Protocol;
        McGuards.GuardRange(device, offset, count, bits,
            Mc1cConstants.MaxPoints(bits, write: true), protocol);

        var expected = McWords.DataBytes(count, bits);
        if (data.Length != expected)
            throw new DriverException(ErrorKind.Internal, protocol, "encode",
                $"{device.Name}: write payload is {data.Length} byte(s), {count} point(s) need {expected}");

        return Build(station, bits ? Mc1cConstants.CommandWriteBits : Mc1cConstants.CommandWriteWords,
            device, offset, count, data, protocol);
    }

    private byte[] Build(
        McStation station, string command, McDeviceInfo device, int offset, int count,
        ReadOnlySpan<byte> data, string protocol)
    {
        if (station.Network != 0 || station.IoModule != 0 || station.MonitorTimer > Mc1cConstants.MaxMessageWait)
            throw new DriverException(ErrorKind.Internal, protocol, "encode",
                $"1C has no network/I-O number and the message wait is 0..{Mc1cConstants.MaxMessageWait} " +
                $"(10 ms units), got network {station.Network}, I/O {station.IoModule}, " +
                $"wait {station.MonitorTimer}");

        // 站号字段只有 2 位十六进制，但「合法站号」是厂商口径：三菱 00–1F、汇川 00–0F。
        // 越界时写出去的是别人的站号，回包会被当成本站的（1C 没有事务号）。
        if (station.Station > Table.MaxStation)
            throw new DriverException(ErrorKind.Internal, protocol, "encode",
                $"station {station.Station} is outside 0..{Table.MaxStation} " +
                $"({Table.Profile.Name} computer link); the frame has a 2-digit station field, " +
                "but the station must still match the PLC setting");

        var number = NumberFormat(device, protocol);
        var text = new StringBuilder(64);
        var write = Mc1cConstants.IsWriteCommand(command);
        var bits = Mc1cConstants.IsBitCommand(command);

        text.Append(station.Station.ToString("X2", CultureInfo.InvariantCulture));
        text.Append(station.Pc.ToString("X2", CultureInfo.InvariantCulture));
        text.Append(command);
        text.Append(station.MonitorTimer.ToString("X1", CultureInfo.InvariantCulture));
        text.Append(DeviceCodeText(device.Code));
        text.Append(number.Format(offset));
        text.Append(Mc1cConstants.EncodePointCount(count));

        // 只有写请求带数据。读请求的数据区到点数就结束——在这里无条件拼 data
        // 会让「读」按点数去找并不存在的写数据（缓冲区越界）。
        if (write) text.Append(DataToText(data, count, bits));

        // 和校验覆盖「站号起至最后一个请求数据字符」：ENQ 与和校验自身都不计入（p.29）。
        var body = TextEncoding.ASCII.GetBytes(text.ToString());
        var sum = TextEncoding.ASCII.GetBytes(Mc1cConstants.Sum(body));

        // 格式 4 在**和校验之后**追加 CR LF（p.32）；CR LF 不在和校验范围内（p.37）。
        var trailer = Mc1cConstants.TrailerLength(Format);
        var frame = new byte[1 + body.Length + sum.Length + trailer];
        frame[0] = Mc1cConstants.Enq;
        body.CopyTo(frame.AsSpan(1));
        sum.CopyTo(frame.AsSpan(1 + body.Length));

        if (trailer > 0)
        {
            frame[^2] = Mc1cConstants.Cr;
            frame[^1] = Mc1cConstants.Lf;
        }

        return frame;
    }

    /// <summary>软元件码 → 线上字符：单字符码 1 位，定时器/计数器 2 位（p.351）。</summary>
    private static string DeviceCodeText(ushort code) => code > 0xFF
        ? new string(new[] { (char)(code >> 8), (char)(code & 0xFF) })
        : ((char)code).ToString();

    private Mc1cNumber NumberFormat(McDeviceInfo device, string protocol)
        => Table.TryGetNumber(device.Name, out var number)
            ? number
            : throw new DriverException(ErrorKind.Internal, protocol, "encode",
                $"{device.Name}: the {Table.Profile.Name} computer link table has no number format " +
                "for this device");

    /// <summary>
    /// 二进制规范字节 → ASCII 数据字符：字每字 4 字符高位在前，位每点 1 字符。
    /// 主站组帧与内置从站组响应共用这一份，避免两边各写一遍十六进制规则。
    /// </summary>
    public static string DataToText(ReadOnlySpan<byte> data, int count, bool bits)
    {
        var chars = new char[bits ? count : count * 4];

        if (bits)
        {
            for (var i = 0; i < count; i++)
                chars[i] = McWords.UnpackBit(data[i / 2], i % 2) ? '1' : '0';
        }
        else
        {
            for (var i = 0; i < count; i++)
            {
                // 规范字节是「MC 线上小端」：低字节在前。十六进制文本要的是数值本身。
                var value = BinaryPrimitives.ReadUInt16LittleEndian(data.Slice(i * 2, 2));
                value.TryFormat(chars.AsSpan(i * 4, 4), out _, "X4", CultureInfo.InvariantCulture);
            }
        }

        return new string(chars);
    }

    /// <summary>ASCII 数据字符 → 二进制规范字节（字按 MC 线上小端，位 2 点/字节）。</summary>
    public static byte[] TextToData(ReadOnlySpan<byte> text, int count, bool bits, string protocol, string op)
    {
        if (bits)
        {
            var data = new byte[McWords.DataBytes(count, bits)];
            for (var i = 0; i < count; i++)
            {
                var on = text[i] switch
                {
                    (byte)'1' => true,
                    (byte)'0' => false,
                    _ => throw DriverException.ProtocolError(protocol, op,
                        $"bit data '{text[i]:X2}' at advance {i} is not '0' or '1'"),
                };

                if (on) data[i / 2] |= (byte)(i % 2 == 0 ? 0x10 : 0x01);
            }

            return data;
        }

        var words = new byte[count * 2];
        for (var i = 0; i < count; i++)
        {
            if (!ushort.TryParse(text.Slice(i * 4, 4), NumberStyles.AllowHexSpecifier,
                    CultureInfo.InvariantCulture, out var value))
                throw DriverException.ProtocolError(protocol, op,
                    $"word data '{TextEncoding.ASCII.GetString(text.Slice(i * 4, 4))}' at advance {i} " +
                    "is not four hexadecimal characters");

            BinaryPrimitives.WriteUInt16LittleEndian(words.AsSpan(i * 2, 2), value);
        }

        return words;
    }

    // ── 收帧 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 回包剩余长度。**控制码决定一切**：<c>ACK</c> 定长 4，<c>NAK</c> 定长 6，
    /// <c>STX</c> 是 <c>4 + 数据 + ETX + 和校验</c>。绝不扫描 <c>ETX</c> 找边界——
    /// 数据区是 ASCII 十六进制，<c>03H</c> 不会出现在里面，但按请求算长度能同时校验
    /// 「对端是不是按我说的点数回的」。格式 4 在三种回包上各多 2 字节 <c>CR LF</c>。
    /// </summary>
    public int ResponseBodyLength(
        ReadOnlySpan<byte> header, int expectedDataBytes, string? protocol = null)
    {
        protocol ??= Protocol;

        if (header.Length < HeaderLength)
            throw DriverException.ProtocolError(protocol, "read",
                $"response header is {header.Length} byte(s), expected {HeaderLength}");

        // 站号 4 字符（站号 2 + PC 号 2）三种回包都有。
        const int route = Mc1cConstants.StationLength + Mc1cConstants.PcLength;
        var trailer = Mc1cConstants.TrailerLength(Format);

        return header[0] switch
        {
            Mc1cConstants.Ack => route + trailer,
            Mc1cConstants.Nak => route + Mc1cConstants.SumLength + trailer,
            Mc1cConstants.Stx => route + expectedDataBytes + 1 + Mc1cConstants.SumLength + trailer,
            _ => throw DriverException.ProtocolError(protocol, "read",
                $"unexpected control code 0x{header[0]:X2}, expected STX (02), ACK (06), or NAK (15); " +
                "is the port really computer link 1C?"),
        };
    }

    public byte[] ParseRead(ReadOnlySpan<byte> frame, int count, bool bits, string? protocol = null)
    {
        protocol ??= Protocol;

        var data = GuardFrame(frame, "read", protocol, out var control);

        if (control != Mc1cConstants.Stx)
            throw DriverException.ProtocolError(protocol, "read",
                $"device returned ACK (0x{Mc1cConstants.Ack:X2}) where a data response (STX) was expected; " +
                "a write acknowledgement carries no data");

        McGuards.GuardLength("read", data.Length, WireDataLength(count, bits), protocol);
        return TextToData(data, count, bits, protocol, "read");
    }

    public McEndResult ParseWrite(ReadOnlySpan<byte> frame, string? protocol = null)
    {
        protocol ??= Protocol;

        // GuardFrame 只在 ACK 上返回「无数据」；NAK 已抛，STX 会带着数据区回来。
        GuardFrame(frame, "write", protocol, out var control);

        if (control != Mc1cConstants.Ack)
            throw DriverException.ProtocolError(protocol, "write",
                $"device returned control code 0x{control:X2} where a write acknowledgement " +
                $"(ACK, {Mc1cConstants.Ack:X2}) was expected; a write response carries no data");

        return new McEndResult(true, ErrorKind.Internal,
            $"1C control code 0x{control:X2} (normal completion, no response data)");
    }

    /// <summary>
    /// 校验控制码、<c>ETX</c>、和校验，取出数据区（已切好，未解码）。
    /// <c>ACK</c> 返回空数据区（写正常完成）；<c>NAK</c> 走这里直接抛：错误码原样
    /// 保留两位十六进制，不做语义映射——手册 p.348 把码表推给「所用通信模块的手册」，
    /// 本仓没有那份手册。
    /// </summary>
    private ReadOnlySpan<byte> GuardFrame(
        ReadOnlySpan<byte> frame, string op, string protocol, out byte control)
    {
        const int route = Mc1cConstants.StationLength + Mc1cConstants.PcLength;
        var trailer = Mc1cConstants.TrailerLength(Format);
        var ackLength = 1 + route + trailer;
        var nakLength = ackLength + Mc1cConstants.SumLength;
        var stxMinimum = ackLength + 1 + Mc1cConstants.SumLength;

        if (frame.Length < 1)
            throw DriverException.ProtocolError(protocol, op, "response is empty");

        control = frame[0];

        if (control == Mc1cConstants.Nak)
        {
            if (frame.Length < nakLength)
                throw DriverException.ProtocolError(protocol, op,
                    $"NAK response is {frame.Length} byte(s), expected {nakLength}");

            GuardTrailer(frame, op, protocol);
            throw DriverException.ProtocolError(protocol, op,
                $"device returned NAK with error code '{Text(frame[^(2 + trailer)..^trailer])}'; " +
                "the code table is in the manual of the serial communication module in use");
        }

        if (control == Mc1cConstants.Ack)
        {
            if (frame.Length != ackLength)
                throw DriverException.ProtocolError(protocol, op,
                    $"ACK response is {frame.Length} byte(s), expected {ackLength}");

            GuardTrailer(frame, op, protocol);
            return ReadOnlySpan<byte>.Empty;
        }

        if (control != Mc1cConstants.Stx)
            throw DriverException.ProtocolError(protocol, op,
                $"unexpected control code 0x{control:X2}, expected STX (02), ACK (06), or NAK (15)");

        if (frame.Length < stxMinimum)
            throw DriverException.ProtocolError(protocol, op,
                $"response is {frame.Length} byte(s), a 1C data response needs at least {stxMinimum}");

        GuardTrailer(frame, op, protocol);

        if (frame[^(3 + trailer)] != Mc1cConstants.Etx)
            throw DriverException.ProtocolError(protocol, op,
                $"response has 0x{frame[^(3 + trailer)]:X2} where ETX (03) should be; the frame length is off");

        var expected = Mc1cConstants.Sum(frame[1..^(2 + trailer)]);
        var actual = Text(frame[^(2 + trailer)..^trailer]);
        if (!string.Equals(expected, actual, StringComparison.Ordinal))
            throw DriverException.ProtocolError(protocol, op,
                $"sum check mismatch: computed '{expected}', the frame carries '{actual}'");

        return frame.Slice(1 + route, frame.Length - stxMinimum);
    }

    /// <summary>
    /// 格式 4 的报文尾必须是 <c>CR LF</c>（p.32）；格式 1 没有尾部，直接通过。
    /// 尾部错位说明对端格式与本端不一致——这是现场最常见的「模块设了格式 4、主站按格式 1 发」。
    /// </summary>
    private void GuardTrailer(ReadOnlySpan<byte> frame, string op, string protocol)
    {
        if (Format != Mc1cFormat.Format4) return;

        if (frame[^2] != Mc1cConstants.Cr || frame[^1] != Mc1cConstants.Lf)
            throw DriverException.ProtocolError(protocol, op,
                $"format 4 response must end with CR LF (0D 0A), got " +
                $"0x{frame[^2]:X2} 0x{frame[^1]:X2}");
    }

    /// <summary>
    /// 站号/PC 号回显校验。多站总线上「回包是不是我的」只能靠它——
    /// 1C 没有事务号，串错一次就会把别人的数据当成自己的。
    /// </summary>
    public static void GuardEcho(ReadOnlySpan<byte> frame, McStation station, string? op = null, string? protocol = null)
    {
        protocol ??= McProtocols.Mitsubishi1c;
        op ??= "read";

        const int route = Mc1cConstants.StationLength + Mc1cConstants.PcLength;
        if (frame.Length < 1 + route)
            throw DriverException.ProtocolError(protocol, op,
                $"response is {frame.Length} byte(s), too short to carry a station route");

        var expected = station.Station.ToString("X2", CultureInfo.InvariantCulture) +
                       station.Pc.ToString("X2", CultureInfo.InvariantCulture);
        var actual = Text(frame.Slice(1, route));

        if (!string.Equals(expected, actual, StringComparison.Ordinal))
            throw DriverException.ProtocolError(protocol, op,
                $"station/PC echo is '{actual}', expected '{expected}'");
    }

    private static string Text(ReadOnlySpan<byte> bytes) => TextEncoding.ASCII.GetString(bytes);
}
