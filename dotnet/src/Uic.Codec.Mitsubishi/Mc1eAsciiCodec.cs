using System.Text;
using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// A 兼容 1E ASCII（<c>mitsubishi-a1e-ascii</c>）的编码策略。
///
/// 与 1E 二进制是同一套命令、软元件码、点数上限，只是每个字段写成十六进制文本：
/// 请求头 **24 字符**（副头 2 + PC 号 2 + 监视定时器 4 + 软元件代码 4 + 软元件号 8 +
/// 点数 2 + 固定值 2），响应头 **4 字符**（副头 2 + 结束码 2）。
/// **没有长度字段、没有 STX/ETX、没有校验和**——手册 §18.1 的「Header」是 TCP/IP 头
/// （E71 自动加），不是 ASCII 控制码。
///
/// 与 3E ASCII（<see cref="McAsciiCodec"/>）的两处硬差别，决定了它不能照抄：
/// <list type="bullet">
/// <item>1E ASCII 头 24 字符、软元件**代码在号之前**；3E ASCII 头 18 字符、码 2 字符、号 6 字符；</item>
/// <item>3E ASCII 头里有长度字段；1E ASCII 一个都没有，收帧只能按结束码 + 请求点数推。</item>
/// </list>
/// 数据表示（字每字 4 hex 大端、位每点 1 字符）与 3E ASCII **完全相同**，所以复用
/// <see cref="McAsciiCodec.DataToText"/>/<see cref="McAsciiCodec.TextToData"/>/
/// <see cref="McAsciiCodec.WriteHex"/>/<see cref="McAsciiCodec.TryParseHex"/>。
/// </summary>
public sealed class Mc1eAsciiCodec : IMcCodec
{
    public const string ProtocolName = McProtocols.MitsubishiA1eAscii;

    /// <summary>请求头 24 字符：副头 2 + PC 2 + 定时器 4 + 码 4 + 号 8 + 点数 2 + 固定 2。</summary>
    public const int RequestHeaderLength = 24;

    /// <summary>响应头 4 字符：副头 2 + 结束码 2。**没有长度字段**。</summary>
    public const int ResponseHeaderLength = 4;

    public static Mc1eAsciiCodec Instance { get; } = new();

    private Mc1eAsciiCodec() { }

    public McEncoding Encoding => McEncoding.Ascii;

    public string Protocol => ProtocolName;

    /// <summary>响应头只有 4 字符：副头 2 + 结束码 2。</summary>
    public int HeaderLength => ResponseHeaderLength;

    public int MaxReadWords => Mc1eConstants.MaxPoints;

    public int MaxReadBits => Mc1eConstants.MaxPoints;

    public int MaxWriteWords => Mc1eConstants.MaxPoints;

    public int MaxWriteBits => Mc1eConstants.MaxPoints;

    /// <summary>
    /// 一次请求在线上占的数据字符数：位 <c>⌈n/2⌉×2</c>（**含奇数点补齐**，正好等于读响应
    /// 字符数；手册 p.403 明写奇数点位读回会补 1 个 dummy <c>'0'</c>），字 <c>4n</c>。
    /// 二进制规范字节数是它的一半。
    /// </summary>
    public int WireDataLength(int count, bool bits) => 2 * McWords.DataBytes(count, bits);

    // ── 组帧 ────────────────────────────────────────────────────────────

    public byte[] BuildRead(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits, Mc1eConstants.MaxPoints, protocol ?? Protocol);

        return Build(
            station,
            bits ? Mc1eConstants.CommandReadBits : Mc1eConstants.CommandReadWords,
            device, offset, count, ReadOnlySpan<char>.Empty);
    }

    public byte[] BuildWrite(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        ReadOnlySpan<byte> data, string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits, Mc1eConstants.MaxPoints, protocol ?? Protocol);

        var expected = DataBytes(count, bits);
        if (data.Length != expected)
            throw new DriverException(ErrorKind.Internal, protocol ?? Protocol, "encode",
                $"{device.Name}: write payload is {data.Length} byte(s), {count} point(s) need {expected}");

        return Build(
            station,
            bits ? Mc1eConstants.CommandWriteBits : Mc1eConstants.CommandWriteWords,
            device, offset, count, McAsciiCodec.DataToText(data, count, bits));
    }

    private static byte[] Build(
        McStation station, byte command, McDeviceInfo device, int offset, int count,
        ReadOnlySpan<char> data)
    {
        var chars = new char[RequestHeaderLength + data.Length];

        McAsciiCodec.WriteHex(chars.AsSpan(0, 2), command, 2);
        McAsciiCodec.WriteHex(chars.AsSpan(2, 2), station.Pc, 2);
        McAsciiCodec.WriteHex(chars.AsSpan(4, 4), station.MonitorTimer, 4);

        // 软元件代码在号之前（手册 p.397：ASCII 与二进制的「data order」相反）。
        McAsciiCodec.WriteHex(chars.AsSpan(8, 4), device.Code, 4);
        McAsciiCodec.WriteHex(chars.AsSpan(12, 8), offset, 8);

        // 点数 2 字符；256 编码成 "00"（与二进制 00H 同义）。
        McAsciiCodec.WriteHex(chars.AsSpan(20, 2), Mc1eConstants.EncodePoints(count), 2);
        McAsciiCodec.WriteHex(chars.AsSpan(22, 2), Mc1eConstants.FixedValue, 2);

        data.CopyTo(chars.AsSpan(RequestHeaderLength));

        return System.Text.Encoding.ASCII.GetBytes(chars);
    }

    // ── 收帧 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 1E ASCII 的收帧计划。头里没有长度字段，只能按「结束码 + 请求点数」推：
    /// 结束码 <c>00</c> → 按请求该有多少字符；<c>5B</c> → 2 字符异常码；其余 → 0。
    /// 公式写错的表现是「把结束码当长度」，一次就会把字节流全部错位。
    /// </summary>
    public int ResponseBodyLength(
        ReadOnlySpan<byte> header, int expectedDataBytes, string? protocol = null)
    {
        protocol ??= Protocol;

        if (header.Length < ResponseHeaderLength)
            throw DriverException.ProtocolError(protocol, "read",
                $"response header is {header.Length} byte(s), expected {ResponseHeaderLength}");

        if (!McAsciiCodec.TryParseHex(header[..2], out var subheader) ||
            subheader < Mc1eConstants.ResponseOffset || subheader > Mc1eConstants.ResponseOffset + 3)
            throw DriverException.ProtocolError(protocol, "read",
                $"unexpected response subheader \"{Text(header[..2])}\", expected \"80\"..\"83\" " +
                "(is the port really A-compatible 1E ASCII?)");

        if (!McAsciiCodec.TryParseHex(header.Slice(2, 2), out var endCode))
            throw DriverException.ProtocolError(protocol, "read",
                $"unparsable end code \"{Text(header.Slice(2, 2))}\"");

        if (endCode == Mc1eConstants.EndCodeNormal) return expectedDataBytes;

        return endCode == Mc1eConstants.EndCodeAbnormal ? 2 : 0;
    }

    public byte[] ParseRead(ReadOnlySpan<byte> frame, int count, bool bits, string? protocol = null)
    {
        protocol ??= Protocol;

        var expectedSubheader = (byte)(
            (bits ? Mc1eConstants.CommandReadBits : Mc1eConstants.CommandReadWords) + Mc1eConstants.ResponseOffset);

        var parsed = Parse(frame, expectedSubheader, "read", protocol);
        Mc1eEndCode.ThrowIfFailed(parsed.EndCode, parsed.Abnormal, "read", protocol);

        var expectedChars = WireDataLength(count, bits);
        if (parsed.Data.Length != expectedChars)
            throw DriverException.ProtocolError(protocol, "read",
                $"response carries {parsed.Data.Length} data character(s), the request promised {expectedChars}");

        // 位读奇数点会补 1 个 dummy '0'：只取前 count 个字符。
        var text = bits ? parsed.Data.AsSpan(0, count) : parsed.Data;
        return McAsciiCodec.Instance.TextToData(text, count, bits, protocol);
    }

    public McEndResult ParseWrite(ReadOnlySpan<byte> frame, string? protocol = null)
    {
        protocol ??= Protocol;

        var parsed = Parse(frame, expectedSubheader: null, "write", protocol);

        // 位写回 "82"、字写回 "83"；接口这一层没有「写的是位还是字」的入参，
        // 所以只要求落在写命令的两支里——读响应被错配过来时仍然会当场失败。
        var subheader = parsed.Subheader;
        if (subheader != Mc1eConstants.CommandWriteBits + Mc1eConstants.ResponseOffset &&
            subheader != Mc1eConstants.CommandWriteWords + Mc1eConstants.ResponseOffset)
            throw DriverException.ProtocolError(protocol, "write",
                $"unexpected response subheader 0x{subheader:X2}, expected 0x82 or 0x83");

        // 写响应不带数据：带了说明对端把读响应错配过来了，当协议错，不猜。
        if (parsed.Data.Length != 0)
            throw DriverException.ProtocolError(protocol, "write",
                $"response carries {parsed.Data.Length} data character(s), a write response has none");

        var result = Mc1eEndCode.Classify(parsed.EndCode, parsed.Abnormal);
        return new McEndResult(result.Ok, result.Kind, result.Description);
    }

    /// <summary>一次读请求的响应数据**字符**数（位含奇数点补齐、字 4 字符/点）。</summary>
    public static int DataChars(int count, bool bits) => bits ? (count + 1) / 2 * 2 : count * 4;

    private static int DataBytes(int count, bool bits) => McWords.DataBytes(count, bits);

    private readonly record struct Parsed(byte Subheader, byte EndCode, byte? Abnormal, byte[] Data);

    /// <summary>
    /// 拆 <c>副头(2) | 结束码(2) [| 异常码(2)] | 数据字符</c>。
    /// <paramref name="expectedSubheader"/> 为 <c>null</c> 时由调用方自己判副头（写命令有两支）。
    /// </summary>
    private static Parsed Parse(
        ReadOnlySpan<byte> frame, byte? expectedSubheader, string op, string protocol)
    {
        if (frame.Length < ResponseHeaderLength)
            throw DriverException.ProtocolError(protocol, op,
                $"response is {frame.Length} byte(s), expected at least {ResponseHeaderLength}");

        if (!McAsciiCodec.TryParseHex(frame[..2], out var subheader))
            throw DriverException.ProtocolError(protocol, op,
                $"unparsable response subheader \"{Text(frame[..2])}\"");

        if (expectedSubheader is { } expected && subheader != expected)
            throw DriverException.ProtocolError(protocol, op,
                $"unexpected response subheader 0x{subheader:X2}, expected 0x{expected:X2}");

        if (!McAsciiCodec.TryParseHex(frame.Slice(2, 2), out var endCode))
            throw DriverException.ProtocolError(protocol, op,
                $"unparsable end code \"{Text(frame.Slice(2, 2))}\"");

        var offset = ResponseHeaderLength;

        // 结束码非零时设备不发数据；5B 例外，后面紧跟 2 字符异常码。
        byte? abnormal = null;
        if (endCode != Mc1eConstants.EndCodeNormal)
        {
            if (endCode == Mc1eConstants.EndCodeAbnormal && frame.Length > offset)
            {
                if (!McAsciiCodec.TryParseHex(frame.Slice(offset, 2), out var ab))
                    throw DriverException.ProtocolError(protocol, op,
                        $"unparsable abnormal code \"{Text(frame.Slice(offset, 2))}\"");
                abnormal = (byte)ab;
                offset += 2;
            }

            return new Parsed((byte)subheader, (byte)endCode, abnormal, frame[offset..].ToArray());
        }

        return new Parsed((byte)subheader, (byte)endCode, null, frame[offset..].ToArray());
    }

    /// <summary>ASCII 字节 → 消息里可读的文本。只用在错误路径上。</summary>
    private static string Text(ReadOnlySpan<byte> ascii) => System.Text.Encoding.ASCII.GetString(ascii);
}

/// <summary>
/// 1E 内部的 codec 选择：镜像 <see cref="McCodecs.For"/>，但按 1E 自己的两种实现分。
///
/// 为什么不让 1E 落到 <see cref="McCodecs.For"/>：那会把 1E ASCII 错选成 3E ASCII
/// （<see cref="McAsciiCodec"/>，18 字符头、有长度字段），收帧方式完全不同。
/// </summary>
public static class Mc1eCodecs
{
    public static IMcCodec For(McEncoding encoding) => encoding == McEncoding.Ascii
        ? Mc1eAsciiCodec.Instance
        : Mc1eCodec.Instance;
}
