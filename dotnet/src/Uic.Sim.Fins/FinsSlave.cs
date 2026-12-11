using System.Buffers.Binary;
using System.Collections.Concurrent;
using Uic.Codec.Fins;

namespace Uic.Sim.Fins;

/// <summary>
/// FINS 从站内存模型：按「字区代码 + 字地址」保存 16-bit word，位访问读写同一块 word 的某一位。
///
/// 为什么位区代码要归一到字区代码：FINS 的字访问与位访问用不同 area code
/// （CIO 字 0xB0 / 位 0x30），但现场就是同一片 I/O 内存。如果按原始 code 分开存，
/// 「先写 CIO:100.3、再读 CIO:100」会得到两个互不相干的值，回环测试就失去意义。
/// </summary>
public sealed class FinsSlaveModel
{
    private readonly ConcurrentDictionary<(byte Area, int Word), ushort> _words = new();

    /// <summary>FINS 节点地址，TCP 握手与 UDP 响应头共用。默认 1。</summary>
    public byte NodeAddress { get; set; } = 1;

    /// <summary>已处理的请求数。用例用它断言「确实发过帧 / 切了几窗」。</summary>
    public int RequestCount;

    // ---- 故障注入点（只被从站服务器读取，纯函数 handler 只消费前两个） ----

    /// <summary>非空时所有响应都返回该 MRES/SRES 且不带数据。</summary>
    public ushort? ForcedEndCode { get; set; }

    /// <summary>响应 SID 覆盖值；为空时回显请求 SID。</summary>
    public byte? ReplySidOverride { get; set; }

    /// <summary>接下来 N 条请求不回响应（模拟丢包）。</summary>
    public int DropNextResponses { get; set; }

    /// <summary>回完下一条响应后主动断开 TCP 连接。</summary>
    public bool CloseTcpAfterNextResponse { get; set; }

    /// <summary>TCP 响应按该字节数分块写出；0 表示一次写完。</summary>
    public int TcpResponseChunkBytes { get; set; }

    public void SeedWord(FinsAddress address, ushort value)
    {
        EnsureWord(address.WordAddress);
        _words[(WordAreaCode(address.AreaCode), address.WordAddress)] = value;
    }

    public void SeedBit(FinsAddress address, bool value)
    {
        if (!address.IsBit)
            throw new ArgumentException("SeedBit needs a bit address (area:word.bit)", nameof(address));
        EnsureBit(address.BitAddress);
        SetBit(address.AreaCode, address.WordAddress, address.BitAddress, value);
    }

    public ushort WordAt(FinsAddress address) => WordAt(address.AreaCode, address.WordAddress);

    public bool BitAt(FinsAddress address) => BitAt(address.AreaCode, address.WordAddress, address.BitAddress);

    internal ushort WordAt(byte areaCode, int wordAddress) =>
        _words.TryGetValue((WordAreaCode(areaCode), wordAddress), out var value) ? value : (ushort)0;

    internal void SetWord(byte areaCode, int wordAddress, ushort value) =>
        _words[(WordAreaCode(areaCode), wordAddress)] = value;

    internal bool BitAt(byte areaCode, int wordAddress, int bit) =>
        (WordAt(areaCode, wordAddress) & (1 << bit)) != 0;

    internal void SetBit(byte areaCode, int wordAddress, int bit, bool value)
    {
        var key = (WordAreaCode(areaCode), wordAddress);
        var mask = (ushort)(1 << bit);
        _words.AddOrUpdate(
            key,
            _ => value ? mask : (ushort)0,
            (_, current) => value ? (ushort)(current | mask) : (ushort)(current & ~mask));
    }

    /// <summary>把 bit area code 归一成对应 word area code；已是 word code 时原样返回。</summary>
    private static byte WordAreaCode(byte code) => code switch
    {
        0x30 => 0xB0,
        0x31 => 0xB1,
        0x32 => 0xB2,
        0x33 => 0xB3,
        0x02 => 0x82,
        >= 0x20 and <= 0x2C => (byte)(0xA0 + (code - 0x20)),
        _ => code,
    };

    private static void EnsureWord(int wordAddress)
    {
        if ((uint)wordAddress > 0xFFFF)
            throw new ArgumentOutOfRangeException(nameof(wordAddress), "word address must be 0..65535");
    }

    private static void EnsureBit(int bit)
    {
        if (bit is < 0 or > 15)
            throw new ArgumentOutOfRangeException(nameof(bit), "bit must be 0..15");
    }
}

/// <summary>
/// 把 FINS 0101/0102 请求变成响应。纯函数：给定请求与内存模型返回响应字节，不碰套接字。
///
/// 请求按 W342 的固定布局解析（10 字节头 + MRC/SRC + area/word/bit/count）；
/// 任何长度、area code、地址范围或写载荷不符都回 MRES/SRES，绝不自动补齐或截短——
/// 从站「猜着接受」会让主站的窗口规划错误在回环里永远发现不了。
/// </summary>
public static class FinsSlaveHandler
{
    private const int CommandOffset = 10;
    private const int AreaOffset = 12;
    private const int DataOffset = 18;
    private const int ResponseHeaderLength = 14;

    private const byte ResponseIcf = 0xC0;

    public static byte[] Handle(FinsSlaveModel model, ReadOnlySpan<byte> request)
    {
        Interlocked.Increment(ref model.RequestCount);

        if (request.Length < CommandOffset + 2)
            return Response(model, request, 0x1004, ReadOnlySpan<byte>.Empty);

        var mrc = request[CommandOffset];
        var src = request[CommandOffset + 1];
        if (mrc != FinsConstants.MainRequestMemoryArea ||
            src is not (FinsConstants.SubRequestMemoryAreaRead or FinsConstants.SubRequestMemoryAreaWrite))
        {
            return Response(model, request, 0x0401, ReadOnlySpan<byte>.Empty);
        }

        if (request.Length < DataOffset)
            return Response(model, request, 0x1004, ReadOnlySpan<byte>.Empty);

        var areaCode = request[AreaOffset];
        var wordAddress = BinaryPrimitives.ReadUInt16BigEndian(request.Slice(AreaOffset + 1, 2));
        var bit = request[AreaOffset + 3];
        var count = BinaryPrimitives.ReadUInt16BigEndian(request.Slice(AreaOffset + 4, 2));

        if (AreaKind(areaCode) is not bool isBit)
            return Response(model, request, 0x1101, ReadOnlySpan<byte>.Empty);

        // word 访问的 bit 字段必须为 0；bit 访问的 bit 只有 4 位。
        if (isBit ? bit > 15 : bit != 0)
            return Response(model, request, 0x1102, ReadOnlySpan<byte>.Empty);

        if (count == 0)
            return Response(model, request, 0x1003, ReadOnlySpan<byte>.Empty);

        if (ExceedsAddressSpace(wordAddress, bit, count, isBit))
            return Response(model, request, 0x1104, ReadOnlySpan<byte>.Empty);

        if (model.ForcedEndCode is { } forced)
            return Response(model, request, forced, ReadOnlySpan<byte>.Empty);

        return src == FinsConstants.SubRequestMemoryAreaRead
            ? Read(model, request, areaCode, wordAddress, bit, count, isBit)
            : Write(model, request, areaCode, wordAddress, bit, count, isBit);
    }

    private static byte[] Read(
        FinsSlaveModel model, ReadOnlySpan<byte> request,
        byte areaCode, int wordAddress, int bit, int count, bool isBit)
    {
        var data = new byte[isBit ? count : count * 2];

        if (isBit)
        {
            for (var i = 0; i < count; i++)
            {
                var absolute = (long)wordAddress * 16 + bit + i;
                data[i] = model.BitAt(areaCode, (int)(absolute / 16), (int)(absolute % 16))
                    ? (byte)0x01
                    : (byte)0x00;
            }
        }
        else
        {
            for (var i = 0; i < count; i++)
                BinaryPrimitives.WriteUInt16BigEndian(data.AsSpan(i * 2), model.WordAt(areaCode, wordAddress + i));
        }

        return Response(model, request, 0x0000, data);
    }

    private static byte[] Write(
        FinsSlaveModel model, ReadOnlySpan<byte> request,
        byte areaCode, int wordAddress, int bit, int count, bool isBit)
    {
        var payload = request[DataOffset..];
        var expected = isBit ? count : count * 2;
        if (payload.Length != expected)
            return Response(model, request, 0x1003, ReadOnlySpan<byte>.Empty);

        if (isBit)
        {
            // 先校验全部位值再写入：一半写进去、一半报错会让从站停在中间状态。
            for (var i = 0; i < count; i++)
            {
                if (payload[i] is not (0x00 or 0x01))
                    return Response(model, request, 0x1102, ReadOnlySpan<byte>.Empty);
            }

            for (var i = 0; i < count; i++)
            {
                var absolute = (long)wordAddress * 16 + bit + i;
                model.SetBit(areaCode, (int)(absolute / 16), (int)(absolute % 16), payload[i] == 0x01);
            }
        }
        else
        {
            for (var i = 0; i < count; i++)
            {
                model.SetWord(
                    areaCode, wordAddress + i,
                    BinaryPrimitives.ReadUInt16BigEndian(payload.Slice(i * 2, 2)));
            }
        }

        return Response(model, request, 0x0000, ReadOnlySpan<byte>.Empty);
    }

    /// <summary>area code → 访问单位；null 表示未知区。</summary>
    private static bool? AreaKind(byte code) => code switch
    {
        0xB0 or 0xB1 or 0xB2 or 0xB3 or 0x82 => false,
        >= 0xA0 and <= 0xAC => false,
        0x30 or 0x31 or 0x32 or 0x33 or 0x02 => true,
        >= 0x20 and <= 0x2C => true,
        _ => null,
    };

    private static bool ExceedsAddressSpace(int wordAddress, int bit, int count, bool isBit)
    {
        if (isBit)
        {
            var last = (long)wordAddress * 16 + bit + count - 1;
            return last > 0xFFFFL * 16 + 15;
        }

        return (long)wordAddress + count - 1 > 0xFFFF;
    }

    /// <summary>
    /// 组响应：ICF 0xC0 + 交换后的 DA/SA + 回显 SID/MRC/SRC + MRES/SRES + 数据。
    /// 握手/坏帧时请求可能只有 10 来字节，缺失字段按 0 处理，保证仍能回一条可解析的响应。
    /// </summary>
    private static byte[] Response(
        FinsSlaveModel model, ReadOnlySpan<byte> request, ushort endCode, ReadOnlySpan<byte> data)
    {
        var frame = new byte[ResponseHeaderLength + data.Length];
        frame[0] = ResponseIcf;
        frame[1] = At(request, 1);
        frame[2] = At(request, 2);
        frame[3] = At(request, 6); // DNA <- SNA
        frame[4] = At(request, 7); // DA1 <- SA1
        frame[5] = At(request, 8); // DA2 <- SA2
        frame[6] = At(request, 3); // SNA <- DNA
        frame[7] = At(request, 4); // SA1 <- DA1
        frame[8] = At(request, 5); // SA2 <- DA2
        frame[9] = model.ReplySidOverride ?? At(request, 9);
        frame[10] = At(request, CommandOffset);
        frame[11] = At(request, CommandOffset + 1);
        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(12, 2), endCode);
        data.CopyTo(frame.AsSpan(ResponseHeaderLength));
        return frame;
    }

    private static byte At(ReadOnlySpan<byte> frame, int index) =>
        index < frame.Length ? frame[index] : (byte)0;
}
