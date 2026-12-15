using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.S7;

/// <summary>
/// Fetch/Write（S5 协议族）线上常量。
///
/// 数值全部逐字节对照官方文档，不用「看起来合理」的猜测：
/// <list type="bullet">
/// <item>SIMATIC NET NCM S7 for Industrial Ethernet，<c>C79000-G8976-C129-06</c>，
///       Appendix C p.212–214（帧结构表 + Parameter Values 表）</item>
/// <item>Entry-ID 23592043 V2.2 §3.2.1–§3.2.5（按 CPU 的最大长度、最大起始地址、错误码）</item>
/// </list>
///
/// 与 S7comm 的关系：**完全独立的一条链路**。Fetch/Write 没有 TPKT、没有 COTP、
/// 没有 S7 头、没有握手、没有 PDU 引用号——16 字节定长头直接落在 TCP 上。
/// 唯一相同的是「大端」与「字节加位」的寻址直觉。
/// </summary>
public static class FetchWriteConstants
{
    /// <summary>定长头 16 字节。请求与应答同长，数据段从偏移 16 起。</summary>
    public const int HeaderLength = 16;

    /// <summary>System ID <c>"S5"</c>（ASCII）。请求与应答都以它开头。</summary>
    public const byte SystemId0 = 0x53; // 'S'
    public const byte SystemId1 = 0x35; // '5'

    /// <summary>偏移 2：头长度，恒 16（0x10）。注意它**不含**数据段。</summary>
    public const byte HeaderLengthField = 0x10;

    /// <summary>偏移 3：OP-Code ID，恒 0x01。请求与应答同值，**不能用于配对帧**。</summary>
    public const byte OpCodeId = 0x01;

    /// <summary>偏移 4：OP-Code 长度，恒 0x03。</summary>
    public const byte OpCodeLength = 0x03;

    /// <summary>偏移 6：ORG field，恒 0x03。</summary>
    public const byte OrgField = 0x03;

    /// <summary>偏移 7：ORG field 长度，恒 0x08。</summary>
    public const byte OrgFieldLength = 0x08;

    /// <summary>偏移 14：空字段，恒 0xFF。</summary>
    public const byte EmptyField = 0xFF;

    /// <summary>偏移 15（请求）：空字段长度，恒 0x02。</summary>
    public const byte RequestEmptyLength = 0x02;

    /// <summary>偏移 6（应答）：Ack field，恒 0x0F。</summary>
    public const byte AckField = 0x0F;

    /// <summary>偏移 7（应答）：Ack field 长度，恒 0x03。</summary>
    public const byte AckFieldLength = 0x03;

    /// <summary>
    /// 偏移 10（应答）：空字段长度，恒 0x07。
    /// **与请求的 0x02 不同**——这一位写错，真机会把整帧当坏帧丢掉。
    /// </summary>
    public const byte ResponseEmptyLength = 0x07;

    /// <summary>偏移 5：操作码。FETCH = 读，WRITE = 写。</summary>
    public const byte OpFetch = 0x05;
    public const byte OpWrite = 0x03;

    /// <summary>偏移 5（应答）：FETCH 应答 / WRITE 确认。</summary>
    public const byte OpFetchAck = 0x06;
    public const byte OpWriteAck = 0x04;

    /// <summary>
    /// 偏移 8：ORG ID。官方 Parameter Values 表（p.214）**只列这四个**。
    /// T/C 的 ORG ID 未在官方 16 字节头文档中定义，故不实现（见 <see cref="FetchWriteAddress.Parse"/>）。
    /// </summary>
    public const byte OrgDb = 0x01;
    public const byte OrgM = 0x02;
    public const byte OrgI = 0x03;
    public const byte OrgQ = 0x04;

    /// <summary>偏移 8（应答）：错误码。0 = 正常应答。</summary>
    public const byte ErrOk = 0;
    public const byte ErrBlockMissing = 2;
    public const byte ErrBlockTooSmall = 3;
    public const byte ErrInvalidOrg = 6;

    /// <summary>
    /// 协议层硬上限。官方写 "Data up to 64 K"，但各区实际上限远小于此
    /// （23592043 §3.2.3：DB 8176、M 4080、I/Q 2032，随 CPU 型号变）。
    /// 这里取 8192 作为「组帧前必须挡住」的硬上限，设备相关的越界交给 PLC 回错误码 3。
    /// </summary>
    public const int MaxDataBytes = 8192;

    /// <summary>DB 号上限。官方 p.214 明确 <c>1...255</c>（单字节字段）。</summary>
    public const int MaxDbNumber = 255;

    /// <summary>把错误码翻成人话。日志与质量码都靠它。</summary>
    public static string DescribeError(byte code) => code switch
    {
        ErrOk => "ok",
        ErrBlockMissing => "requested block does not exist (DB not loaded in the CPU?)",
        ErrBlockTooSmall => "requested block is too small (length or area boundary exceeded)",
        ErrInvalidOrg => "no valid ORG ID",
        _ => $"unknown error 0x{code:x2}",
    };
}

/// <summary>
/// 一次 Fetch/Write 访问的物理地址：ORG ID + DB 号 + 字节偏移 + 位。
///
/// **单位是这里最容易错的地方**，官方 Parameter Values 表（p.214）按区给出两套语义：
/// <list type="bullet">
/// <item>DB（ORG 01）：起始地址是 <b>DW 字号</b>，长度字段是 <b>字</b>（字节数 ÷ 2，须偶数）</item>
/// <item>M/I/Q（ORG 02/03/04）：起始地址是 <b>字节号</b>，长度字段是 <b>字节</b></item>
/// </list>
///
/// 本类型对外只暴露**字节偏移**（<see cref="ByteOffset"/>），线上字段由
/// <see cref="StartField"/> / <see cref="EncodeLength"/> 换算。这样点表里
/// <c>DB20:100</c> 永远是「字节 100」，不会变成字节 200——那是本协议最经典的错值坑
/// （现场文档、TIA 在线表、ThingsGateway 都按字节偏移写）。
/// </summary>
public readonly record struct FetchWriteAddress(byte Org, int Db, int ByteOffset, int Bit)
{
    public bool IsBit => Bit >= 0;

    /// <summary>DB 区按字寻址；M/I/Q 按字节寻址。</summary>
    public bool IsWordArea => Org == FetchWriteConstants.OrgDb;

    /// <summary>线上偏移 10–11 的值：DB 转 DW 字号，其余原样。</summary>
    public int StartField => IsWordArea ? ByteOffset / 2 : ByteOffset;

    /// <summary>线上偏移 12–13 的值：DB 转字数，其余原样。</summary>
    public int EncodeLength(int byteCount) => IsWordArea ? byteCount / 2 : byteCount;

    /// <summary>解析配置里的 <c>addressName</c>（<c>area:offset[.bit]</c> 形态）。</summary>
    public static FetchWriteAddress Parse(string? addressName, string protocol = "siemens-fetch-write")
        => Parse(AddressText.Parse(addressName, protocol), protocol);

    /// <summary>
    /// 解析已结构化的地址。拒绝的每一条都对应官方文档里的一句明文，消息点名是哪个字段、
    /// 合法范围是多少——现场最常见的故障是「照着 S7 的写法填了 T/C 或位号 8」。
    ///
    /// 拒绝一律用 <see cref="DriverException.Address"/>（不是 <c>Unsupported</c>）：这四类都是
    /// **点表配错了**，按 <see cref="QualityMap"/> 必须落到 <c>DataTypeError</c>。用
    /// <c>Unsupported</c> 会被当成设备异常参与熔断，把「改一行点表就能修」的问题
    /// 报成「PLC 有问题」。
    /// </summary>
    public static FetchWriteAddress Parse(PointAddress address, string protocol = "siemens-fetch-write")
    {
        if (address.Kind != PointAddressKind.Register)
            throw DriverException.Address(protocol, "encode",
                $"address kind '{address.Kind}' is not supported by Fetch/Write; " +
                "use register addressing like DB1:0, M:100, I:0, Q:0");

        if (address.Offset < 0)
            throw DriverException.Address(protocol, "encode", $"negative byte offset {address.Offset}");

        // 位号：AddressText 允许到 15（Modbus 的 16 位字），但 S7 的字节只有 8 位。
        // 把 8..15 当位号会静默跳到下一个字节，读出错位的值。
        if (address.Bit > 7)
            throw DriverException.Address(protocol, "encode",
                $"bit {address.Bit} is out of range for Fetch/Write (0..7); " +
                $"byte {address.Offset} only has 8 bits");

        var (org, db) = ParseArea(address.Area, protocol);
        return new FetchWriteAddress(org, db, address.Offset, address.Bit);
    }

    /// <summary>
    /// 区域名 → (ORG ID, DB 号)。大小写不敏感：现场既有写 <c>DB1</c> 的，也有写 <c>db1</c> 的。
    /// </summary>
    public static (byte Org, int Db) ParseArea(string? area, string protocol = "siemens-fetch-write")
    {
        var key = (area ?? string.Empty).Trim().ToLowerInvariant();
        if (key.Length == 0)
            throw DriverException.Address(protocol, "encode",
                "address area is required (db<N>, m, i, q)");

        // db12 / db —— 编号嵌在区域名里，与 s7 驱动的写法一致。
        if (key.StartsWith("db", StringComparison.Ordinal))
        {
            var digits = key[2..];
            if (digits.Length == 0)
                throw DriverException.Address(protocol, "encode",
                    "'db' needs a data block number; expected db1..db255");

            if (!int.TryParse(digits, out var db) || db is < 1 or > FetchWriteConstants.MaxDbNumber)
                throw DriverException.Address(protocol, "encode",
                    $"'{area}' is not a valid data block; expected db1..db{FetchWriteConstants.MaxDbNumber} " +
                    "(the DBNR field is one byte, and 0 is not a data block)");

            return (FetchWriteConstants.OrgDb, db);
        }

        return key switch
        {
            "m" or "mb" or "flag" or "flags" or "marker" or "merker" => (FetchWriteConstants.OrgM, 0),
            "i" or "ib" or "input" or "inputs" or "e" => (FetchWriteConstants.OrgI, 0),
            "q" or "qb" or "output" or "outputs" or "a" => (FetchWriteConstants.OrgQ, 0),

            // T/C 的 ORG ID 未在官方 16 字节头文档（p.214 / TIA Parameter values）中定义。
            // TIA 的 "Use of FETCH/WRITE" 页把 C/T 列为服务可访问的区，但没给编码——
            // 编码未确认就不猜，明确拒绝而不是发一个可能被当成别的区的帧。
            "t" or "timer" or "timers" or "c" or "counter" or "counters" =>
                throw DriverException.Address(protocol, "encode",
                    $"area '{area}' is not supported: the ORG ID for timers/counters is not defined " +
                    "in the official 16-byte header documentation (only DB/M/I/Q are)"),

            _ => throw DriverException.Address(protocol, "encode",
                $"unknown area '{area}'; expected db<N>, m, i, q"),
        };
    }

    /// <summary>人读形态，供错误消息与日志用。</summary>
    public string Describe() => Org switch
    {
        FetchWriteConstants.OrgDb => IsBit ? $"DB{Db}:{ByteOffset}.{Bit}" : $"DB{Db}:{ByteOffset}",
        FetchWriteConstants.OrgM => IsBit ? $"M:{ByteOffset}.{Bit}" : $"M:{ByteOffset}",
        FetchWriteConstants.OrgI => IsBit ? $"I:{ByteOffset}.{Bit}" : $"I:{ByteOffset}",
        FetchWriteConstants.OrgQ => IsBit ? $"Q:{ByteOffset}.{Bit}" : $"Q:{ByteOffset}",
        _ => $"?0x{Org:x2}:{ByteOffset}",
    };
}

/// <summary>解析后的应答：错误码 + 数据段（仅错误码为 0 时非空）。</summary>
public readonly record struct FetchWriteResponse(byte ErrorCode, byte[] Data)
{
    public bool Ok => ErrorCode == FetchWriteConstants.ErrOk;
}

/// <summary>
/// Fetch/Write 的组帧与收帧。纯函数，不碰套接字——同一份逻辑被驱动、内置从站与
/// 黄金帧用例共用。
///
/// 分帧的关键约束：**应答数据段长度必须从已发请求推导**。应答头里没有「数据长度」字段
/// （偏移 12–13 在应答里是 free），所以 <see cref="ParseResponse"/> 必须拿到
/// <c>expectedDataBytes</c>；拿错倍率（DB 的字 vs M/I/Q 的字节）就会粘帧或截断。
/// </summary>
public static class FetchWriteFrame
{
    /// <summary>
    /// 组一个请求帧。<paramref name="lengthField"/> 是**已换算过**的线上值
    /// （DB 为字数、M/I/Q 为字节数），由 <see cref="FetchWriteAddress.EncodeLength"/> 给出。
    /// </summary>
    public static byte[] BuildRequest(
        byte op, FetchWriteAddress address, int lengthField, ReadOnlySpan<byte> data = default)
    {
        if (op is not (FetchWriteConstants.OpFetch or FetchWriteConstants.OpWrite))
            throw DriverException.ProtocolError("siemens-fetch-write", "encode",
                $"invalid op code 0x{op:x2}; expected 0x05 (FETCH) or 0x03 (WRITE)");

        if (lengthField is < 0 or > 0xFFFF)
            throw DriverException.Address("siemens-fetch-write", "encode",
                $"length field {lengthField} does not fit in the 2-byte field (0..65535)");

        if (address.StartField is < 0 or > 0xFFFF)
            throw DriverException.Address("siemens-fetch-write", "encode",
                $"{address.Describe()}: start address {address.StartField} does not fit in the 2-byte field");

        // 只有 WRITE 带数据段；FETCH 带数据是调用方的 bug，早报比发出去再被 PLC 丢掉好。
        if (op == FetchWriteConstants.OpFetch && data.Length > 0)
            throw DriverException.ProtocolError("siemens-fetch-write", "encode",
                "a FETCH request carries no data section");

        var frame = new byte[FetchWriteConstants.HeaderLength + data.Length];

        frame[0] = FetchWriteConstants.SystemId0;
        frame[1] = FetchWriteConstants.SystemId1;
        frame[2] = FetchWriteConstants.HeaderLengthField;
        frame[3] = FetchWriteConstants.OpCodeId;
        frame[4] = FetchWriteConstants.OpCodeLength;
        frame[5] = op;
        frame[6] = FetchWriteConstants.OrgField;
        frame[7] = FetchWriteConstants.OrgFieldLength;
        frame[8] = address.Org;
        frame[9] = (byte)address.Db;
        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(10, 2), (ushort)address.StartField);
        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(12, 2), (ushort)lengthField);
        frame[14] = FetchWriteConstants.EmptyField;
        frame[15] = FetchWriteConstants.RequestEmptyLength;

        data.CopyTo(frame.AsSpan(FetchWriteConstants.HeaderLength));
        return frame;
    }

    /// <summary>
    /// 解析应答头（+ 可选数据段）。
    ///
    /// <paramref name="expectedDataBytes"/> 由调用方按**已发请求**算出：
    /// 写确认恒 0；读应答在错误码为 0 时是「请求长度字段 × (DB ? 2 : 1)」。
    /// </summary>
    public static FetchWriteResponse ParseResponse(
        ReadOnlySpan<byte> frame, byte expectedOp, int expectedDataBytes,
        string protocol = "siemens-fetch-write")
    {
        if (frame.Length < FetchWriteConstants.HeaderLength)
            throw DriverException.ProtocolError(protocol, "decode",
                $"response is {frame.Length} bytes, shorter than the {FetchWriteConstants.HeaderLength}-byte header");

        if (frame[0] != FetchWriteConstants.SystemId0 || frame[1] != FetchWriteConstants.SystemId1)
            throw DriverException.ProtocolError(protocol, "decode",
                $"response does not start with \"S5\" (got 0x{frame[0]:x2} 0x{frame[1]:x2})");

        if (frame[2] != FetchWriteConstants.HeaderLengthField)
            throw DriverException.ProtocolError(protocol, "decode",
                $"unexpected header length 0x{frame[2]:x2}; expected 0x10");

        if (frame[3] != FetchWriteConstants.OpCodeId || frame[4] != FetchWriteConstants.OpCodeLength)
            throw DriverException.ProtocolError(protocol, "decode",
                $"unexpected OP-code id/length 0x{frame[3]:x2}/0x{frame[4]:x2}; expected 0x01/0x03");

        if (frame[5] != expectedOp)
            throw DriverException.ProtocolError(protocol, "decode",
                $"unexpected OP code 0x{frame[5]:x2}; expected 0x{expectedOp:x2} " +
                "(the request and the response must be strictly paired)");

        if (frame[6] != FetchWriteConstants.AckField || frame[7] != FetchWriteConstants.AckFieldLength)
            throw DriverException.ProtocolError(protocol, "decode",
                $"unexpected ack field 0x{frame[6]:x2}/0x{frame[7]:x2}; expected 0x0F/0x03");

        if (frame[9] != FetchWriteConstants.EmptyField || frame[10] != FetchWriteConstants.ResponseEmptyLength)
            throw DriverException.ProtocolError(protocol, "decode",
                $"unexpected empty field 0x{frame[9]:x2}/0x{frame[10]:x2}; expected 0xFF/0x07");

        // 偏移 11–15 官方原文是 "free"，不校验——校验它们会在某些固件上误判成坏帧。

        var error = frame[8];

        // 官方：数据段只在 Error no. = 0 时存在。出错帧仍是 16 字节，没有数据。
        if (error != FetchWriteConstants.ErrOk)
            return new FetchWriteResponse(error, Array.Empty<byte>());

        if (expectedDataBytes == 0)
            return new FetchWriteResponse(error, Array.Empty<byte>());

        if (frame.Length < FetchWriteConstants.HeaderLength + expectedDataBytes)
            throw DriverException.ProtocolError(protocol, "decode",
                $"response carries {frame.Length - FetchWriteConstants.HeaderLength} data bytes, " +
                $"but the request asked for {expectedDataBytes}");

        return new FetchWriteResponse(
            error, frame.Slice(FetchWriteConstants.HeaderLength, expectedDataBytes).ToArray());
    }

    /// <summary>
    /// 从**已发请求**推导应答数据段长度。写确认恒 0；读应答在成功时按请求的长度字段
    /// 与区类型还原成字节数。
    /// </summary>
    public static int ExpectedDataBytes(byte requestOp, FetchWriteAddress address, int requestLengthField)
        => requestOp == FetchWriteConstants.OpWriteAck || requestOp == FetchWriteConstants.OpWrite
            ? 0
            : address.IsWordArea ? requestLengthField * 2 : requestLengthField;
}
