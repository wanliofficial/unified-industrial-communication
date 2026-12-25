using Uic.Codec.Df1;

namespace Uic.Sim.Df1;

/// <summary>
/// 把 <c>0F/A2</c>（读）与 <c>0F/AA</c>（写）请求变成回包。纯函数：不碰流，
/// 用例可直接比对字节。
///
/// 错误码只用手册里语义明确的三个：<c>10</c> 非法命令/格式、<c>50</c> 寻址问题；
/// 其余一律按 <c>50</c> 处理（地址字段错、越界、Size 不是偶数都归「这条命令服务不了」）。
/// 不编手册之外的状态码——现场据此对表，编一个只会让人查错方向。
/// </summary>
public sealed class Df1SlaveHandler
{
    private const string Protocol = Df1Constants.ProtocolName;

    private readonly Df1SlaveModel _model;

    public Df1SlaveHandler(Df1SlaveModel model) => _model = model;

    /// <summary>请求报文 → 回包报文。回包 <c>CMD = 请求 CMD | 0x40</c>，<c>TNS</c> 原样回显。</summary>
    public byte[] Handle(ReadOnlySpan<byte> request)
    {
        var packet = Df1Packet.Decode(request, Protocol, "slave");

        if (packet.IsReply)
            return Error(packet, Df1Constants.StatusOk, "a reply cannot be a command");

        if (packet.Command != Df1Constants.CommandProtected)
            return Error(packet, 0x10, "only the 0F protected command group is supported");

        var data = packet.Data;

        switch (packet.Function)
        {
            case Df1Constants.FunctionRead:
                return Read(packet, data);

            case Df1Constants.FunctionWrite:
                return Write(packet, data);

            default:
                return Error(packet, 0x10,
                    $"function 0x{packet.Function?.ToString("X2") ?? "??"} is not supported");
        }
    }

    private byte[] Read(Df1Packet request, byte[] data)
    {
        if (!TryParseAddress(data, out var size, out var kind, out var file, out var wordOffset, out var rest)
            || rest != 0)
            return Error(request, 0x50, "malformed typed-read request");

        if (size < 2 || size % 2 != 0)
            return Error(request, 0x50, $"read size {size} is not a positive even byte count");

        var count = size / 2;
        if (!InRange(kind, file, wordOffset, count))
            return Error(request, 0x50, $"address {kind} file {file} word {wordOffset}+{count} is out of range");

        Interlocked.Increment(ref _model.RequestCount);

        var words = _model.ReadWords(kind, file, wordOffset, count);
        var payload = new byte[size];
        for (var i = 0; i < count; i++)
        {
            payload[i * 2] = (byte)(words[i] & 0xFF);
            payload[i * 2 + 1] = (byte)(words[i] >> 8);
        }

        return Reply(request, payload);
    }

    private byte[] Write(Df1Packet request, byte[] data)
    {
        if (!TryParseAddress(data, out var size, out var kind, out var file, out var wordOffset, out var rest))
            return Error(request, 0x50, "malformed typed-write request");

        if (size < 2 || size % 2 != 0)
            return Error(request, 0x50, $"write size {size} is not a positive even byte count");

        if (rest != size)
            return Error(request, 0x50, $"write data is {rest} bytes, Size says {size}");

        var count = size / 2;
        if (!InRange(kind, file, wordOffset, count))
            return Error(request, 0x50, $"address {kind} file {file} word {wordOffset}+{count} is out of range");

        Interlocked.Increment(ref _model.RequestCount);

        var words = new ushort[count];
        for (var i = 0; i < count; i++)
            words[i] = (ushort)(data[data.Length - rest + i * 2] | (data[data.Length - rest + i * 2 + 1] << 8));

        _model.WriteWords(kind, file, wordOffset, words);
        return Reply(request, Array.Empty<byte>());
    }

    /// <summary>
    /// 解析 <c>Size FileNo FileType EleNo SubEle [DATA]</c>。<paramref name="rest"/> 是地址字段
    /// 之后剩下的字节数（读请求应为 0，写请求应等于 Size）。
    /// </summary>
    private static bool TryParseAddress(
        byte[] data, out int size, out Df1FileKind kind, out int file, out int wordOffset, out int rest)
    {
        size = 0;
        kind = default;
        file = 0;
        wordOffset = 0;
        rest = 0;

        if (data.Length < 1) return false;

        var pos = 0;
        size = data[pos++];

        if (!TryField(data, ref pos, out file)) return false;
        if (pos >= data.Length) return false;

        if (!TryKind(data[pos++], out kind)) return false;
        if (!TryField(data, ref pos, out var element)) return false;
        if (!TryField(data, ref pos, out var subElement)) return false;

        wordOffset = element * Df1SlaveModel.WordsPerElement(kind) + subElement;
        rest = data.Length - pos;
        return true;
    }

    /// <summary>地址字段：0..254 一字节；<c>FF</c> 后跟 2 字节低字节先（p.7-17）。</summary>
    private static bool TryField(byte[] data, ref int pos, out int value)
    {
        value = 0;
        if (pos >= data.Length) return false;

        var first = data[pos++];
        if (first != Df1Constants.ExpandedIndex)
        {
            value = first;
            return true;
        }

        if (pos + 2 > data.Length) return false;
        value = data[pos] | (data[pos + 1] << 8);
        pos += 2;
        return true;
    }

    private static bool TryKind(byte code, out Df1FileKind kind)
    {
        switch (code)
        {
            case 0x89: kind = Df1FileKind.Integer; return true;
            case 0x85: kind = Df1FileKind.Bit; return true;
            case 0x8A: kind = Df1FileKind.Float; return true;
            case 0x86: kind = Df1FileKind.Timer; return true;
            case 0x87: kind = Df1FileKind.Counter; return true;
            default: kind = default; return false;
        }
    }

    /// <summary>越界一律拒绝：从站不替主站截断或补零。</summary>
    private bool InRange(Df1FileKind kind, int file, int wordOffset, int count)
    {
        if (wordOffset < 0 || count <= 0) return false;
        var words = _model.File(kind, file);
        return wordOffset + count <= words.Length;
    }

    private static byte[] Reply(Df1Packet request, byte[] data)
        => new Df1Packet
        {
            Destination = request.Source,
            Source = request.Destination,
            Command = (byte)(request.Command | Df1Constants.ReplyBit),
            Status = Df1Constants.StatusOk,
            Transaction = request.Transaction,
            Data = data,
        }.Encode();

    private static byte[] Error(Df1Packet request, byte status, string _)
        => new Df1Packet
        {
            Destination = request.Source,
            Source = request.Destination,
            Command = (byte)(request.Command | Df1Constants.ReplyBit),
            Status = status,
            Transaction = request.Transaction,
        }.Encode();
}
