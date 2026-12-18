using System.Buffers.Binary;
using System.Globalization;
using System.Text;
using Uic.Codec.HostLink;

namespace Uic.Sim.HostLink;

/// <summary>
/// 把一条 Host Link 请求变成响应。纯函数：给定请求行与内存模型返回响应行，不碰套接字。
///
/// 同时覆盖两种负载：
/// - <c>FA</c>：正文是 ASCII 化的 FINS 帧，FINS 头是**直连**的四字节（ICF/DA2/SA2/SID）。
/// - C-mode：<c>RR/RD/WR/WD</c>，地址与字数都是四位十进制。
///
/// 主站组帧与从站解析刻意各自独立：从站若复用主站的编码器去「反解」，
/// 同一处布局错误会在两边同时出现并互相抵消，回环测试就永远抓不到它。
/// </summary>
public static class HostLinkSlaveHandler
{
    private const char StartCode = '@';
    private const char Terminator = '*';
    private const byte FinsMainMemoryArea = 0x01;
    private const byte FinsSubRead = 0x01;
    private const byte FinsSubWrite = 0x02;

    private const int DirectHeaderLength = 4;

    /// <summary>处理一条请求（不含结尾 CR）。返回完整响应（含结尾 CR）；返回 null 表示沉默。</summary>
    public static string? Handle(HostLinkSlaveModel model, string line)
    {
        Interlocked.Increment(ref model.RequestCount);

        if (line.Length < 7 || line[0] != StartCode || line[^1] != Terminator)
            return null;

        var body = line[..^3];
        var fcsText = line.AsSpan(line.Length - 3, 2);

        byte advertised;
        try
        {
            advertised = HostLinkFcs.Parse(fcsText);
        }
        catch
        {
            return null;
        }

        if (HostLinkFcs.Compute(body) != advertised)
            return null;

        var unitText = body[1..3];
        if (!byte.TryParse(unitText, NumberStyles.None, CultureInfo.InvariantCulture, out var unit))
            return null;

        // 总线上挂着多台 PLC 时，别的单元号的帧不该由本从站应答。
        if (unit != model.Unit)
            return null;

        var headerCode = body[3..5];
        var text = body[5..];

        if (model.ForcedEndCode is { } forced)
            return BuildError(model, unitText, headerCode, forced);

        if (model.DropNextResponses > 0)
        {
            Interlocked.Decrement(ref model.DropNextResponses);
            return null;
        }

        try
        {
            return headerCode == HostLinkConstants.HeaderCodeFins
                ? HandleFins(model, unitText, text)
                : HandleCMode(model, unitText, headerCode, text);
        }
        catch
        {
            // 组帧失败按协议错误回应，而不是让从站线程崩掉。
            return BuildError(model, unitText, headerCode, 0x14);
        }
    }

    // ── FA（FINS over Host Link）──────────────────────────────────────

    private static string? HandleFins(HostLinkSlaveModel model, string unitText, string text)
    {
        // 请求正文 = 响应等待时间（1 字符）+ FINS 十六进制串。
        if (text.Length < 1)
            return null;

        var finsHex = text[1..];
        if (finsHex.Length == 0 || finsHex.Length % 2 != 0)
            return BuildFinsResponse(model, unitText, 0x1004, ReadOnlySpan<byte>.Empty);

        var request = Convert.FromHexString(finsHex);
        if (request.Length < DirectHeaderLength + 2)
            return BuildFinsResponse(model, unitText, 0x1004, ReadOnlySpan<byte>.Empty);

        var sid = request[3];
        var mrc = request[4];
        var src = request[5];

        if (mrc != FinsMainMemoryArea || src is not (FinsSubRead or FinsSubWrite))
            return BuildFinsResponse(model, unitText, 0x0401, ReadOnlySpan<byte>.Empty, sid, mrc, src);

        // 4 字节直连头 + MRC/SRC(2) + area(1) + word(2) + bit(1) + count(2)
        const int fixedLength = DirectHeaderLength + 2 + 1 + 2 + 1 + 2;
        if (request.Length < fixedLength)
            return BuildFinsResponse(model, unitText, 0x1004, ReadOnlySpan<byte>.Empty, sid, mrc, src);

        var areaCode = request[6];
        var wordAddress = BinaryPrimitives.ReadUInt16BigEndian(request.AsSpan(7, 2));
        var bit = request[9];
        var count = BinaryPrimitives.ReadUInt16BigEndian(request.AsSpan(10, 2));

        if (count == 0)
            return BuildFinsResponse(model, unitText, 0x1003, ReadOnlySpan<byte>.Empty, sid, mrc, src);

        var areaName = AreaName(areaCode);
        var isBit = IsBitCode(areaCode);

        if (isBit)
        {
            if (bit > 15)
                return BuildFinsResponse(model, unitText, 0x1101, ReadOnlySpan<byte>.Empty, sid, mrc, src);

            if (src == FinsSubRead)
            {
                var data = new byte[count];
                for (var i = 0; i < count; i++)
                    data[i] = model.BitAt(areaName, wordAddress, bit) ? (byte)1 : (byte)0;

                return BuildFinsResponse(model, unitText, 0, data, sid, mrc, src);
            }

            var payloadBits = request[fixedLength..];
            if (payloadBits.Length != count)
                return BuildFinsResponse(model, unitText, 0x1003, ReadOnlySpan<byte>.Empty, sid, mrc, src);

            for (var i = 0; i < count; i++)
                model.SetBit(areaName, wordAddress, bit, payloadBits[i] != 0);

            return BuildFinsResponse(model, unitText, 0, ReadOnlySpan<byte>.Empty, sid, mrc, src);
        }

        if (src == FinsSubRead)
        {
            var data = new byte[count * 2];
            for (var i = 0; i < count; i++)
                BinaryPrimitives.WriteUInt16BigEndian(
                    data.AsSpan(i * 2, 2), model.WordAt(areaName, wordAddress + i));

            return BuildFinsResponse(model, unitText, 0, data, sid, mrc, src);
        }

        var payload = request[fixedLength..];
        if (payload.Length != count * 2)
            return BuildFinsResponse(model, unitText, 0x1003, ReadOnlySpan<byte>.Empty, sid, mrc, src);

        for (var i = 0; i < count; i++)
            model.SetWord(areaName, wordAddress + i, BinaryPrimitives.ReadUInt16BigEndian(payload.AsSpan(i * 2, 2)));

        return BuildFinsResponse(model, unitText, 0, ReadOnlySpan<byte>.Empty, sid, mrc, src);
    }

    private static string BuildFinsResponse(
        HostLinkSlaveModel model, string unitText, ushort endCode, ReadOnlySpan<byte> data,
        byte sid = 0, byte mrc = FinsMainMemoryArea, byte src = FinsSubRead)
    {
        var frame = new byte[DirectHeaderLength + 2 + 2 + data.Length];
        frame[0] = 0x40;          // 响应位、直连（不使用网关）
        frame[1] = 0x00;          // DA2
        frame[2] = 0x00;          // SA2
        frame[3] = sid;
        frame[4] = mrc;
        frame[5] = src;
        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(6, 2), endCode);
        data.CopyTo(frame.AsSpan(8));

        // 响应比请求多一段两位等待时间回显（W342 §3-5-5）。
        var body = string.Concat(StartCode.ToString(), unitText, HostLinkConstants.HeaderCodeFins, "00",
            Convert.ToHexString(frame));
        return HostLinkFrame.Build(body);
    }

    // ── C-mode ────────────────────────────────────────────────────────

    private static string? HandleCMode(
        HostLinkSlaveModel model, string unitText, string headerCode, string text)
    {
        var read = headerCode is "RR" or "RD";
        var write = headerCode is "WR" or "WD";
        if (!read && !write)
            return BuildError(model, unitText, headerCode, 0x14);

        var area = headerCode is "RR" or "WR" ? "CIO" : "DM";

        if (text.Length < 4 || !TryParseDecimal(text.AsSpan(0, 4), out var startWord))
            return BuildError(model, unitText, headerCode, 0x14);

        if (read)
        {
            if (text.Length < 8 || !TryParseDecimal(text.AsSpan(4, 4), out var count) || count == 0)
                return BuildError(model, unitText, headerCode, 0x14);

            var builder = new StringBuilder(8 + count * 4);
            for (var i = 0; i < count; i++)
                builder.Append(model.WordAt(area, startWord + i).ToString("X4", CultureInfo.InvariantCulture));

            return BuildCModeResponse(model, unitText, headerCode, 0, builder.ToString());
        }

        var data = text[4..];
        if (data.Length == 0 || data.Length % 4 != 0)
            return BuildError(model, unitText, headerCode, 0x14);

        var words = data.Length / 4;
        for (var i = 0; i < words; i++)
        {
            if (!ushort.TryParse(data.AsSpan(i * 4, 4), NumberStyles.HexNumber,
                    CultureInfo.InvariantCulture, out var value))
                return BuildError(model, unitText, headerCode, 0x14);

            model.SetWord(area, startWord + i, value);
        }

        return BuildCModeResponse(model, unitText, headerCode, 0, string.Empty);
    }

    private static string BuildCModeResponse(
        HostLinkSlaveModel model, string unitText, string headerCode, byte endCode, string data)
        => HostLinkFrame.Build(string.Concat(
            StartCode.ToString(), unitText, headerCode, endCode.ToString("X2", CultureInfo.InvariantCulture), data));

    private static string BuildError(
        HostLinkSlaveModel model, string unitText, string headerCode, ushort endCode)
    {
        if (headerCode == HostLinkConstants.HeaderCodeFins)
            return BuildFinsResponse(model, unitText, endCode, ReadOnlySpan<byte>.Empty);

        return BuildCModeResponse(model, unitText, headerCode, (byte)endCode, string.Empty);
    }

    // ── area 代码 ──────────────────────────────────────────────────────

    private static bool IsBitCode(byte code) => code is
        0x30 or 0x31 or 0x32 or 0x33 or 0x02 ||
        code is >= 0x20 and <= 0x2C;

    private static string AreaName(byte code) => code switch
    {
        0xB0 or 0x30 => "CIO",
        0xB1 or 0x31 => "WR",
        0xB2 or 0x32 => "HR",
        0xB3 or 0x33 => "AR",
        0x82 or 0x02 => "DM",
        >= 0xA0 and <= 0xAC => $"EM{code - 0xA0}",
        >= 0x20 and <= 0x2C => $"EM{code - 0x20}",
        _ => throw new ArgumentOutOfRangeException(nameof(code), $"unknown FINS area code 0x{code:X2}"),
    };

    private static bool TryParseDecimal(ReadOnlySpan<char> text, out int value)
        => int.TryParse(text, NumberStyles.None, CultureInfo.InvariantCulture, out value);
}
