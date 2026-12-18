using Uic.Driver;

namespace Uic.Codec.Df1;

/// <summary>
/// <c>0F/A2</c>（protected typed logical read with three address fields）与
/// <c>0F/AA</c>（同上的写）的组帧与解帧。
///
/// 两条命令的字段布局（p.7-17/7-18）：
/// <code>
/// 请求  CMD=0F STS=00 TNS(2) FNC=Size FileNo FileType EleNo SubEle [DATA]
/// 响应  CMD=4F STS     TNS(2) [EXT STS] [DATA]
/// </code>
/// <see cref="Size"/> 是**数据字节数**，不含地址字段；文件号/元素号/子元素号 ≥255 时
/// 该字段写 <c>FF</c> 再跟 2 字节低字节先（p.7-17）。数据本身也是低字节先（p.7-31）。
/// </summary>
public static class Df1Commands
{
    /// <summary>地址字段最多 3 字节（<c>FF</c> + 低 + 高）。</summary>
    public const int MaxAddressField = 3;

    /// <summary>读请求的固定开销：DST SRC CMD STS TNS(2) FNC Size + 三个地址字段（各至少 1 字节）。</summary>
    public const int ReadOverhead = 6 + 1 + 1 + 3;

    /// <summary>写请求比读请求多出数据区。</summary>
    public static int WriteOverhead => ReadOverhead;

    /// <summary>
    /// 组 <c>0F/A2</c> 请求。地址字段按 <see cref="Df1Address"/> 展开，
    /// <paramref name="byteCount"/> 是这一窗要读的字节数。
    /// </summary>
    public static byte[] BuildRead(
        byte destination, byte source, ushort transaction, Df1Address address, int byteCount, string protocol)
    {
        if (byteCount is < 1 or > Df1Constants.MaxPayload)
            throw DriverException.ProtocolError(protocol, "read",
                $"read size {byteCount} is outside 1..{Df1Constants.MaxPayload} bytes (the Size field is one byte)");

        var data = new List<byte>(ReadOverhead) { (byte)byteCount };
        AppendAddress(data, address, protocol);

        return new Df1Packet
        {
            Destination = destination,
            Source = source,
            Command = Df1Constants.CommandProtected,
            Status = Df1Constants.StatusOk,
            Transaction = transaction,
            Function = Df1Constants.FunctionRead,
            Data = data.ToArray(),
        }.Encode();
    }

    /// <summary>组 <c>0F/AA</c> 请求。数据按线上顺序（低字节先）原样传入。</summary>
    public static byte[] BuildWrite(
        byte destination, byte source, ushort transaction, Df1Address address,
        ReadOnlySpan<byte> data, string protocol)
    {
        if (data.Length is < 2 or > Df1Constants.MaxPayload)
            throw DriverException.ProtocolError(protocol, "write",
                $"write size {data.Length} is outside 2..{Df1Constants.MaxPayload} bytes");

        if (data.Length % 2 != 0)
            throw DriverException.ProtocolError(protocol, "write",
                $"write size {data.Length} is odd; SLC files are word-oriented");

        var body = new List<byte>(ReadOverhead + data.Length) { (byte)data.Length };
        AppendAddress(data: body, address, protocol);
        body.AddRange(data.ToArray());

        return new Df1Packet
        {
            Destination = destination,
            Source = source,
            Command = Df1Constants.CommandProtected,
            Status = Df1Constants.StatusOk,
            Transaction = transaction,
            Function = Df1Constants.FunctionWrite,
            Data = body.ToArray(),
        }.Encode();
    }

    /// <summary>
    /// 解析 <c>0F/A2</c> 回包：校验 <c>CMD=4F</c>、<c>TNS</c> 回显、<c>STS=0</c>，
    /// 返回数据区。任何一项不符都按对应分类抛 <see cref="DriverException"/>。
    /// </summary>
    public static byte[] ParseRead(
        ReadOnlySpan<byte> payload, ushort transaction, int expectedBytes, string protocol)
    {
        var packet = ExpectReply(payload, transaction, protocol, "read");

        if (packet.Data.Length < expectedBytes)
            throw DriverException.ProtocolError(protocol, "read",
                $"reply carries {packet.Data.Length} data bytes, the window needs {expectedBytes}");

        return packet.Data.Length == expectedBytes ? packet.Data : packet.Data[..expectedBytes];
    }

    /// <summary>解析 <c>0F/AA</c> 回包。写响应没有数据区。</summary>
    public static void ParseWrite(ReadOnlySpan<byte> payload, ushort transaction, string protocol)
    {
        var packet = ExpectReply(payload, transaction, protocol, "write");

        if (packet.Data.Length != 0)
            throw DriverException.ProtocolError(protocol, "write",
                $"write reply carries {packet.Data.Length} unexpected data bytes");
    }

    private static Df1Packet ExpectReply(
        ReadOnlySpan<byte> payload, ushort transaction, string protocol, string op)
    {
        var packet = Df1Packet.Decode(payload, protocol, op);

        if (!packet.IsReply || packet.Group != Df1Constants.CommandProtected)
            throw DriverException.ProtocolError(protocol, op,
                $"expected a 0F reply (CMD 0x4F), got CMD 0x{packet.Command:X2}");

        if (packet.Transaction != transaction)
            throw DriverException.ProtocolError(protocol, op,
                $"reply TNS 0x{packet.Transaction:X4} does not echo the request TNS 0x{transaction:X4}");

        Df1Status.ThrowIfFailed(packet, protocol, op);
        return packet;
    }

    /// <summary>
    /// 展开一个地址字段：0..254 直接 1 字节；≥255 写 <c>FF</c> + 低字节 + 高字节（p.7-17）。
    /// </summary>
    public static void AppendAddressField(List<byte> target, int value, string protocol, string op)
    {
        if (value is < 0 or > 0xFFFF)
            throw DriverException.Address(protocol, op,
                $"address field {value} is outside 0..65535");

        if (value < Df1Constants.ExpandedIndex)
        {
            target.Add((byte)value);
            return;
        }

        target.Add(Df1Constants.ExpandedIndex);
        target.Add((byte)(value & 0xFF));
        target.Add((byte)(value >> 8));
    }

    private static void AppendAddress(List<byte> data, Df1Address address, string protocol)
    {
        AppendAddressField(data, address.FileNumber, protocol, "encode");
        data.Add(address.FileTypeCode);
        AppendAddressField(data, address.Element, protocol, "encode");
        AppendAddressField(data, address.WordInElement, protocol, "encode");
    }
}
