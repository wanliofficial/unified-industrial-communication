using System.Buffers.Binary;
using System.Text;
using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// ASCII 3E（<c>mitsubishi-mc-3e-ascii</c>）的编码策略。
///
/// 与二进制帧是同一套命令，只是每个字段写成十六进制文本：请求头 18 字符
/// （副头 <c>5000</c> + 网络/PC/I/O/站 + 4 字符数据长度），随后
/// <c>监视定时器(4) + 命令(4) + 子命令(4) + 软元件号(6) + 软元件代码(2) + 点数(4)</c>，
/// 写请求再跟数据字符；响应头同样是 18 字符（副头 <c>D000</c>），随后端码 4 字符。
///
/// 两处长度口径都比二进制更易错：
/// <list type="bullet">
/// <item>请求数据长度从**监视定时器**起算、以**字符**计：<c>24 + 数据字符数</c>；</item>
/// <item>响应数据长度从**端码**起算、以**字符**计：<c>4 + 数据字符数</c>。</item>
/// </list>
///
/// 字数据在 ASCII 里是「每字 4 字符、高位在前」（<c>0x1234</c> → <c>1234</c>），
/// 与二进制线上小端字节（<c>34 12</c>）**表示不同、语义相同**。所以这里统一
/// 转成二进制规范字节再交给驱动：字回小端两字节，位重新按 2 点/字节打包成
/// <c>0x10/0x01</c>。下游 <see cref="McWords"/>/<c>ValueCodec</c> 因此一行都不用改。
/// </summary>
public sealed class McAsciiCodec : IMcCodec
{
    public const string ProtocolName = "mitsubishi-mc-3e-ascii";

    /// <summary>头 18 字符：副头 4 + 网络 2 + PC 2 + I/O 4 + 站 2 + 数据长度 4。</summary>
    public const int AsciiHeaderLength = 18;

    /// <summary>请求里数据（写数据）的起始字符位置：头 18 + 监视定时器 4 + 命令区 20。</summary>
    public const int RequestDataOffset = 42;

    /// <summary>响应里数据（读数据）的起始字符位置：头 18 + 端码 4。</summary>
    public const int ResponseDataOffset = 22;

    public static McAsciiCodec Instance { get; } = new();

    private McAsciiCodec() { }

    public McEncoding Encoding => McEncoding.Ascii;

    public string Protocol => ProtocolName;

    public int HeaderLength => AsciiHeaderLength;

    public int MaxReadWords => McConstants.MaxReadWords;

    public int MaxReadBits => McConstants.MaxReadBits;

    public int MaxWriteWords => McConstants.MaxWriteWords;

    public int MaxWriteBits => McConstants.MaxWriteBits;

    /// <summary>3E ASCII 的数据区是十六进制文本：位每点 1 字符、字每字 4 字符。</summary>
    public int WireDataLength(int count, bool bits) => bits ? count : count * 4;

    // ── 组帧 ────────────────────────────────────────────────────────────

    public byte[] BuildRead(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits, Limit(bits), protocol ?? Protocol);
        McGuards.Guard3eDevice(device, protocol ?? Protocol);
        return Build(station, McConstants.CommandBatchRead, device, offset, count, bits, ReadOnlySpan<char>.Empty);
    }

    public byte[] BuildWrite(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        ReadOnlySpan<byte> data, string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits, Limit(bits), protocol ?? Protocol);
        McGuards.Guard3eDevice(device, protocol ?? Protocol);

        var expected = DataBytes(count, bits);
        if (data.Length != expected)
            throw new DriverException(ErrorKind.Internal, protocol ?? Protocol, "encode",
                $"{device.Name}: write payload is {data.Length} byte(s), {count} point(s) need {expected}");

        return Build(station, McConstants.CommandBatchWrite, device, offset, count, bits,
            DataToText(data, count, bits));
    }

    private static byte[] Build(
        McStation station, ushort command, McDeviceInfo device, int offset, int count, bool bits,
        ReadOnlySpan<char> data)
    {
        // 请求数据长度：监视定时器 4 + 命令 4 + 子命令 4 + 软元件号 6 + 代码 2 + 点数 4 + 数据。
        var length = 24 + data.Length;
        var chars = new char[AsciiHeaderLength + length];

        "5000".CopyTo(chars.AsSpan(0, 4));
        WriteHex(chars.AsSpan(4, 2), station.Network, 2);
        WriteHex(chars.AsSpan(6, 2), station.Pc, 2);
        WriteHex(chars.AsSpan(8, 4), station.IoModule, 4);
        WriteHex(chars.AsSpan(12, 2), station.Station, 2);
        WriteHex(chars.AsSpan(14, 4), length, 4);

        WriteHex(chars.AsSpan(18, 4), station.MonitorTimer, 4);
        WriteHex(chars.AsSpan(22, 4), command, 4);
        WriteHex(chars.AsSpan(26, 4), bits ? McConstants.SubcommandBit : McConstants.SubcommandWord, 4);
        WriteHex(chars.AsSpan(30, 6), offset, 6);
        WriteHex(chars.AsSpan(36, 2), device.Code, 2);
        WriteHex(chars.AsSpan(38, 4), count, 4);
        data.CopyTo(chars.AsSpan(RequestDataOffset));

        return System.Text.Encoding.ASCII.GetBytes(chars);
    }

    // ── 回包 ────────────────────────────────────────────────────────────

    /// <summary>ASCII 头里就有长度字段（以字符计）：原样返回，请求点数只用于后续校验。</summary>
    public int ResponseBodyLength(
        ReadOnlySpan<byte> header, int expectedDataBytes, string? protocol = null)
        => ResponseDataLength(header, protocol);

    public int ResponseDataLength(ReadOnlySpan<byte> header, string? protocol = null)
    {
        protocol ??= Protocol;

        if (header.Length < AsciiHeaderLength)
            throw DriverException.ProtocolError(protocol, "read",
                $"response header is {header.Length} byte(s), expected {AsciiHeaderLength}");

        if (header[0] != (byte)'D' || header[1] != (byte)'0' ||
            header[2] != (byte)'0' || header[3] != (byte)'0')
            throw DriverException.ProtocolError(protocol, "read",
                $"unexpected response subheader \"{Text(header[..4])}\", expected \"D000\"");

        if (!TryParseHex(header.Slice(14, 4), out var length))
            throw DriverException.ProtocolError(protocol, "read",
                $"unparsable response data length \"{Text(header.Slice(14, 4))}\"");

        // 端码 4 字符是下限；上限定在 16 K 字符，避免一个坏长度字段让驱动去等待海量字节。
        if (length < 4 || length > 0x4000)
            throw DriverException.ProtocolError(protocol, "read",
                $"implausible response data length {length}");

        return length;
    }

    public byte[] ParseRead(ReadOnlySpan<byte> frame, int count, bool bits, string? protocol = null)
    {
        GuardFrame(frame, out var endCode, protocol);
        McEndCode.ThrowIfFailed(endCode, "read", protocol ?? Protocol);

        var data = frame[ResponseDataOffset..];
        var expected = bits ? count : count * 4;
        if (data.Length != expected)
            throw DriverException.ProtocolError(protocol ?? Protocol, "read",
                $"response carries {data.Length} data character(s), the request promised {expected}");

        return TextToData(data, count, bits);
    }

    public McEndResult ParseWrite(ReadOnlySpan<byte> frame, string? protocol = null)
    {
        GuardFrame(frame, out var endCode, protocol);

        // 写响应带数据说明对端把读响应错配过来了；当成协议错，不猜。
        var data = frame[ResponseDataOffset..];
        if (data.Length != 0)
            throw DriverException.ProtocolError(protocol ?? Protocol, "write",
                $"response carries {data.Length} data character(s), a write response has none");

        return McEndCode.Classify(endCode);
    }

    /// <summary>校验副头、长度与整帧长度，取出端码。读/写共用。</summary>
    private void GuardFrame(ReadOnlySpan<byte> frame, out ushort endCode, string? protocol = null)
    {
        protocol ??= Protocol;

        var length = ResponseDataLength(frame, protocol);
        if (frame.Length != AsciiHeaderLength + length)
            throw DriverException.ProtocolError(protocol, "read",
                $"frame is {frame.Length} byte(s), the header promised {AsciiHeaderLength + length}");

        if (!TryParseHex(frame.Slice(18, 4), out var code))
            throw DriverException.ProtocolError(protocol, "read",
                $"unparsable end code \"{Text(frame.Slice(18, 4))}\"");

        endCode = (ushort)code;
    }

    // ── 数据表示转换（主站与内置从站共用同一份，避免两边各写一遍 hex 规则）──

    /// <summary>二进制规范字节 → ASCII 数据字符：字每字 4 字符高位在前，位每点 1 字符。</summary>
    public static char[] DataToText(ReadOnlySpan<byte> data, int count, bool bits)
    {
        if (bits)
        {
            var chars = new char[count];
            for (var i = 0; i < count; i++)
                chars[i] = McWords.UnpackBit(data[i / 2], i % 2) ? '1' : '0';
            return chars;
        }
        else
        {
            var chars = new char[count * 4];
            for (var i = 0; i < count; i++)
            {
                var word = BinaryPrimitives.ReadUInt16LittleEndian(data.Slice(i * 2, 2));
                WriteHex(chars.AsSpan(i * 4, 4), word, 4);
            }
            return chars;
        }
    }

    /// <summary>
    /// ASCII 数据字符 → 二进制规范字节（字小端、位 2 点/字节），下游解码零改动。
    /// <paramref name="protocol"/> 让错误消息点名实际通道（1E ASCII 复用它时传自己的名字，
    /// 否则解码失败会误报成 3E ASCII）。
    /// </summary>
    public byte[] TextToData(ReadOnlySpan<byte> text, int count, bool bits, string? protocol = null)
    {
        protocol ??= Protocol;

        var expected = DataBytes(count, bits);
        if (text.Length != (bits ? count : count * 4))
            throw DriverException.ProtocolError(protocol, "read",
                $"data carries {text.Length} character(s), {count} {(bits ? "bit" : "word")} point(s) need " +
                $"{(bits ? count : count * 4)}");

        var data = new byte[expected];
        if (bits)
        {
            for (var i = 0; i < count; i++)
            {
                var c = text[i];
                if (c is not ((byte)'0' or (byte)'1'))
                    throw DriverException.ProtocolError(protocol, "read",
                        $"non-boolean character '{(char)c}' in bit data at offset {i}");
                if (c == (byte)'1')
                    data[i / 2] |= i % 2 == 0 ? (byte)0x10 : (byte)0x01;
            }
        }
        else
        {
            for (var i = 0; i < count; i++)
            {
                if (!TryParseHex(text.Slice(i * 4, 4), out var word))
                    throw DriverException.ProtocolError(protocol, "read",
                        $"non-hex word \"{Text(text.Slice(i * 4, 4))}\" at offset {i}");
                BinaryPrimitives.WriteUInt16LittleEndian(data.AsSpan(i * 2, 2), (ushort)word);
            }
        }

        return data;
    }

    public static int DataBytes(int count, bool bits) => McWords.DataBytes(count, bits);

    private static int Limit(bool bits) => bits ? McConstants.MaxReadBits : McConstants.MaxReadWords;

    // ── hex ─────────────────────────────────────────────────────────────

    /// <summary>解析 1..8 位十六进制文本。<paramref name="ascii"/> 是 ASCII 字节而非 .NET 字符。</summary>
    public static bool TryParseHex(ReadOnlySpan<byte> ascii, out int value)
    {
        value = 0;
        if (ascii.Length is 0 or > 8) return false;

        foreach (var b in ascii)
        {
            var digit = b switch
            {
                >= (byte)'0' and <= (byte)'9' => b - '0',
                >= (byte)'A' and <= (byte)'F' => b - 'A' + 10,
                >= (byte)'a' and <= (byte)'f' => b - 'a' + 10,
                _ => -1,
            };
            if (digit < 0) return false;
            value = (value << 4) | digit;
        }

        return true;
    }

    /// <summary>ASCII 字节 → 消息里可读的文本。只用在错误路径上。</summary>
    private static string Text(ReadOnlySpan<byte> ascii) => System.Text.Encoding.ASCII.GetString(ascii);

    /// <summary>把 <paramref name="value"/> 写成 <paramref name="digits"/> 位大写十六进制（高位在前）。</summary>
    public static void WriteHex(Span<char> destination, int value, int digits)
    {
        for (var i = digits - 1; i >= 0; i--)
        {
            var digit = value & 0xF;
            destination[i] = (char)(digit < 10 ? '0' + digit : 'A' + (digit - 10));
            value >>= 4;
        }
    }
}
