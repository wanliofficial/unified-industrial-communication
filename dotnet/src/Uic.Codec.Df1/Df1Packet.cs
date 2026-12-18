using Uic.Driver;

namespace Uic.Codec.Df1;

/// <summary>
/// 应用层报文（p.6-3）。命令与响应共用同一个结构，靠 <see cref="Command"/> 的
/// <c>0x40</c> 位区分：
///
/// <code>
/// 请求  DST SRC CMD STS TNS(2) [FNC] 数据
/// 响应  SRC DST CMD|40 STS TNS(2) [EXT STS] 数据
/// </code>
///
/// 只有 <c>0F</c> 命令组带 <c>FNC</c>，且**只在命令里**带：响应用 <c>CMD</c> 区分功能，
/// 不重复 <c>FNC</c>（p.7-17/7-18 的回包图）。
/// <see cref="Transaction"/> 必须原样回显，驱动靠它把响应配到请求上。
/// </summary>
public sealed record Df1Packet
{
    public byte Destination { get; init; }
    public byte Source { get; init; }
    public byte Command { get; init; }
    public byte Status { get; init; }
    public ushort Transaction { get; init; }

    /// <summary>功能码，只有 <c>0F</c> 命令组的**命令**报文才有。</summary>
    public byte? Function { get; init; }

    /// <summary><see cref="Status"/> 为 <c>F0</c> 时才有的扩展状态字节（p.6-6）。</summary>
    public byte? ExtendedStatus { get; init; }

    /// <summary>命令私有字段或响应数据（低字节先）。</summary>
    public byte[] Data { get; init; } = Array.Empty<byte>();

    /// <summary>回包：命令码高位置 1（p.6-5）。</summary>
    public bool IsReply => (Command & Df1Constants.ReplyBit) != 0;

    /// <summary>去掉回包位后的命令组（<c>0F</c> / <c>01</c> / <c>06</c> …）。</summary>
    public byte Group => (byte)(Command & ~Df1Constants.ReplyBit);

    /// <summary>组帧字节（不含链路层的 <c>DLE STX</c> 与校验）。</summary>
    public byte[] Encode()
    {
        var bytes = new List<byte>(Data.Length + 10)
        {
            Destination,
            Source,
            Command,
            Status,
            (byte)(Transaction & 0xFF),
            (byte)(Transaction >> 8),
        };

        if (Function is { } fnc) bytes.Add(fnc);
        if (ExtendedStatus is { } ext) bytes.Add(ext);
        bytes.AddRange(Data);

        return bytes.ToArray();
    }

    /// <summary>
    /// 解析一帧应用层报文。字段布局随「命令 / 响应」与 <c>STS</c> 而变：
    /// 响应没有 <c>FNC</c>；<c>STS = F0</c> 时多一个 <c>EXT STS</c>。
    /// 长度不足按 Protocol 错——不猜缺的字节是什么。
    /// </summary>
    public static Df1Packet Decode(ReadOnlySpan<byte> payload, string protocol, string op)
    {
        if (payload.Length < 6)
            throw DriverException.ProtocolError(protocol, op,
                $"DF1 packet is {payload.Length} bytes, the header alone is 6");

        var command = payload[2];
        var status = payload[3];
        var isReply = (command & Df1Constants.ReplyBit) != 0;
        var group = (byte)(command & ~Df1Constants.ReplyBit);

        var offset = 6;
        byte? function = null;

        // FNC 只出现在 0F 命令组的命令报文里；回包按 CMD 区分功能，没有这个字段。
        if (!isReply && group == Df1Constants.CommandProtected)
        {
            if (payload.Length <= offset)
                throw DriverException.ProtocolError(protocol, op,
                    "protected command packet carries no function code");
            function = payload[offset++];
        }

        byte? extended = null;
        if (status == Df1Constants.StatusExtended)
        {
            if (payload.Length <= offset)
                throw DriverException.ProtocolError(protocol, op,
                    $"STS is 0xF0 but the EXT STS byte is missing (CMD 0x{command:X2})");
            extended = payload[offset++];
        }

        return new Df1Packet
        {
            Destination = payload[0],
            Source = payload[1],
            Command = command,
            Status = status,
            Transaction = (ushort)(payload[4] | (payload[5] << 8)),
            Function = function,
            ExtendedStatus = extended,
            Data = payload[offset..].ToArray(),
        };
    }
}
