using System.Buffers.Binary;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Codec.Modbus;

/// <summary>协议常量与校验算法。都是纯函数，主站、从站、金报文测试共用。</summary>
public static class ModbusConstants
{
    public const byte FcReadCoils = 0x01;
    public const byte FcReadDiscreteInputs = 0x02;
    public const byte FcReadHoldingRegs = 0x03;
    public const byte FcReadInputRegs = 0x04;
    public const byte FcWriteSingleCoil = 0x05;
    public const byte FcWriteSingleRegister = 0x06;
    public const byte FcWriteMultipleCoils = 0x0F;
    public const byte FcWriteMultipleRegs = 0x10;
    public const byte FcReadFileRecord = 0x14;
    public const byte FcWriteFileRecord = 0x15;

    /// <summary>
    /// 文件记录的参考类型。规范只定义了 6（"06" = 文件记录引用），
    /// 请求/响应里这一字节必须原样回显；其它值是厂商扩展，不认就直接拒绝，
    /// 免得把别的结构当成寄存器数据解出来。
    /// </summary>
    public const byte FileReferenceType = 0x06;

    /// <summary>单次请求上限（协议规定）。</summary>
    public const int MaxReadRegisters = 125;

    public const int MaxWriteRegisters = 123;
    public const int MaxReadBits = 2000;
    public const int MaxWriteBits = 1968;
    public const int MaxAdu = 260;

    /// <summary>
    /// FC20/21 单个子请求的数据上限（字节）。PDU 上限 253 减去功能码、字节数字段
    /// 与一个 7 字节子请求头（参考类型 1 + 文件号 2 + 记录号 2 + 记录长度 2）。
    /// </summary>
    public const int MaxFileRecordData = 244;

    /// <summary>标准 Modbus CRC16。多项式 0xA001，初值 0xFFFF，线上小端。</summary>
    public static ushort Crc16(ReadOnlySpan<byte> data)
    {
        ushort crc = 0xFFFF;
        foreach (var b in data)
        {
            crc ^= b;
            for (var i = 0; i < 8; i++)
            {
                var lsb = (crc & 1) != 0;
                crc >>= 1;
                if (lsb) crc ^= 0xA001;
            }
        }
        return crc;
    }

    /// <summary>ASCII 帧的 LRC：逐字节求和取反加一。</summary>
    public static byte Lrc(ReadOnlySpan<byte> data)
    {
        var sum = 0;
        foreach (var b in data) sum += b;
        return (byte)(-(sbyte)(byte)sum);
    }

    /// <summary>区名 → 读功能码 / 是否按位 / 是否只读。</summary>
    public static (byte Function, bool IsBits, bool IsReadOnly) FunctionForArea(string area) =>
        area.Trim().ToLowerInvariant() switch
        {
            "coil" or "coils" => (FcReadCoils, true, false),
            "discrete" or "discrete_input" or "discreteinput" or "di" => (FcReadDiscreteInputs, true, true),
            "holding" or "holding_register" or "holdingregister" or "hr" => (FcReadHoldingRegs, false, false),
            "input" or "input_register" or "inputregister" or "ir" => (FcReadInputRegs, false, true),
            _ => throw DriverException.Unsupported("modbus", "encode", $"unknown area '{area}'"),
        };

    public static bool IsBitArea(string area) => FunctionForArea(area).IsBits;
}

/// <summary>一次读窗口：区 + 起始 + 数量 + 位/字。</summary>
public readonly record struct SpanWindow(string Area, int Start, int Quantity, bool IsBits)
{
    public int ByteCount => IsBits ? (Quantity + 7) / 8 : Quantity * 2;
}

/// <summary>
/// Modbus 纯函数编解码。
/// 不做 I/O、不读时钟、不持有可变状态——因此主站、从站模拟器与金报文测试共用同一份实现。
/// </summary>
public sealed class ModbusCodec
{
    public string DeviceId { get; }

    public ModbusCodec(string deviceId) => DeviceId = deviceId;

    /// <summary>计算覆盖一组点位的窗口。同一 span 内不允许混区。</summary>
    public static SpanWindow Window(ReadOnlySpan<PointRef> points)
    {
        if (points.Length == 0)
            throw DriverException.ProtocolError("modbus", "encode", "empty span");

        var area = points[0].Address.Area
                   ?? throw DriverException.ProtocolError("modbus", "encode", "area is required");
        var (_, isBits, _) = ModbusConstants.FunctionForArea(area);

        var start = points[0].Address.Offset;
        var end = start + LengthOf(points[0], isBits);

        foreach (var p in points)
        {
            if (p.Address.Kind != PointAddressKind.Register)
                throw DriverException.Unsupported("modbus", "encode",
                    $"address kind '{p.Address.Kind}' is not supported");

            if (!string.Equals(p.Address.Area, area, StringComparison.OrdinalIgnoreCase))
                throw DriverException.ProtocolError("modbus", "encode", "mixed areas in one span");

            if (p.Address.Offset < 0)
                throw DriverException.Address("modbus", "encode", $"negative offset {p.Address.Offset}");

            start = Math.Min(start, p.Address.Offset);
            end = Math.Max(end, p.Address.Offset + LengthOf(p, isBits));
        }

        var quantity = end - start;
        var limit = isBits ? ModbusConstants.MaxReadBits : ModbusConstants.MaxReadRegisters;

        if (quantity <= 0)
            throw DriverException.ProtocolError("modbus", "encode", "empty window");
        if (quantity > limit)
            throw DriverException.ProtocolError("modbus", "encode",
                $"{quantity} {(isBits ? "bits" : "registers")} exceeds limit {limit}");
        if (start > 0xFFFF || end > 0x10000)
            throw DriverException.Address("modbus", "encode", $"window {start}..{end} exceeds address space");

        return new SpanWindow(area, start, quantity, isBits);
    }

    private static int LengthOf(PointRef p, bool isBits) => isBits ? 1 : Math.Max(1, p.Length);

    /// <summary>
    /// 读窗口是否落在文件记录上。文件记录点不能和寄存器点合进一个 span：
    /// FC20 的子请求头是「文件号 + 记录号 + 记录长度」，与寄存器的「起始 + 数量」不是一回事，
    /// 混在一起会生成一个两种语义都错的帧。
    /// </summary>
    public static bool IsFileSpan(ReadOnlySpan<PointRef> points)
        => points.Length > 0 && points[0].Address.Kind == PointAddressKind.File;

    public byte[] EncodeRead(IReadOnlyList<PointRef> points)
    {
        if (IsFileSpan(points.ToArray()))
            return EncodeReadFile(points);

        var window = Window(points.ToArray());
        var (fc, _, _) = ModbusConstants.FunctionForArea(window.Area);

        var pdu = new byte[5];
        pdu[0] = fc;
        BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(1, 2), (ushort)window.Start);
        BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(3, 2), (ushort)window.Quantity);
        return pdu;
    }

    /// <summary>
    /// FC20 读文件记录。一个 span 只有一个文件点（读规划器对非寄存器寻址
    /// 按「一点一 span」处理），因此只生成一个子请求：
    /// 功能码 + 字节数 + [参考类型 + 文件号 + 记录号 + 记录长度]。
    ///
    /// 记录长度以**寄存器**为单位，与 <see cref="PointRef.Length"/> 一致——
    /// 用「字节」会在 string/bytes 点位上差一倍，而帧里这个字段本身就是寄存器数。
    /// </summary>
    private byte[] EncodeReadFile(IReadOnlyList<PointRef> points)
    {
        var p = points[0];
        RejectFileOffset(p);
        var fileId = FileIdOf(p);
        var recordId = RecordIdOf(p);
        var registers = Math.Max(1, p.Length);

        if (registers * 2 > ModbusConstants.MaxFileRecordData)
            throw DriverException.Unsupported("modbus", "encode",
                $"'{p.Id}' needs {registers * 2} data byte(s), the file-record limit is {ModbusConstants.MaxFileRecordData}");

        // 子请求：参考类型(1) + 文件号(2) + 记录号(2) + 记录长度(2) = 7 字节
        const int sub = 7;
        var pdu = new byte[2 + sub];
        pdu[0] = ModbusConstants.FcReadFileRecord;
        pdu[1] = sub;                              // 后续字节数
        pdu[2] = ModbusConstants.FileReferenceType;
        BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(3, 2), (ushort)fileId);
        BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(5, 2), (ushort)recordId);
        BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(7, 2), (ushort)registers);
        return pdu;
    }

    private static ushort FileIdOf(PointRef p) => (ushort)CheckFileField(p, p.Address.FileId, "fileId");
    private static ushort RecordIdOf(PointRef p) => (ushort)CheckFileField(p, p.Address.RecordId, "recordId");

    private static int CheckFileField(PointRef p, int value, string field)
    {
        if (value is < 0 or > 0xFFFF)
            throw DriverException.Address("modbus", "encode",
                $"'{p.Id}' {field} {value} is out of range 0..65535");
        return value;
    }

    /// <summary>
    /// 文件记录没有「记录内偏移」这个概念：FC20/21 的引用是
    /// 文件号 + 记录号 + 记录长度，一次读/写的就是记录的前 N 个寄存器。
    /// 配置里填了非 0 的 offset 却静默忽略，读回来的会是「从记录头开始的一段」，
    /// 看着有值、位置却是错的——必须在编码阶段拒绝。
    /// </summary>
    private static void RejectFileOffset(PointRef p)
    {
        if (p.Address.Offset != 0)
            throw DriverException.Address("modbus", "encode",
                $"'{p.Id}' file addressing has no record-internal offset; use recordId to move, not offset {p.Address.Offset}");
    }

    /// <summary>
    /// FC20 响应：功能码 + 总字节数 + 每个子响应 [参考类型 + 数据长度 + 数据]。
    /// 注意响应里的「数据长度」是**字节数**，而请求里的最后一个字段是**寄存器数**——
    /// 这两个字段容易看混，混了就是「读回一半的数据」或「多读一截下一个记录」。
    /// </summary>
    private IReadOnlyList<RawSample> DecodeReadFile(IReadOnlyList<PointRef> points, ReadOnlySpan<byte> response)
    {
        var p = points[0];

        if (response.Length == 0)
            throw DriverException.ProtocolError("modbus", "decode", "empty response");

        if ((response[0] & 0x80) != 0)
            throw ExceptionError(response, "read");

        if (response[0] != ModbusConstants.FcReadFileRecord)
            throw DriverException.ProtocolError("modbus", "decode",
                $"function echo 0x{response[0]:x2}, want 0x{ModbusConstants.FcReadFileRecord:x2}");

        if (response.Length < 2)
            throw DriverException.ProtocolError("modbus", "decode", "missing byte count");

        var total = response[1];

        // 总字节数必须与帧长自洽：多一个少一个都说明帧边界错了，不能"按需截取"。
        if (response.Length < 2 + total)
            throw DriverException.ProtocolError("modbus", "decode",
                $"truncated payload: have {response.Length - 2}, need {total}");

        // 单个子响应：参考类型(1) + 数据长度(1) + 数据(n)
        if (total < 2)
            throw DriverException.ProtocolError("modbus", "decode",
                $"file record response carries only {total} byte(s)");

        var reference = response[2];
        if (reference != ModbusConstants.FileReferenceType)
            throw DriverException.ProtocolError("modbus", "decode",
                $"unsupported file reference type 0x{reference:x2}, want 0x{ModbusConstants.FileReferenceType:x2}");

        var dataBytes = response[3];

        if (dataBytes > total - 2)
            throw DriverException.ProtocolError("modbus", "decode",
                $"file record claims {dataBytes} data byte(s), only {total - 2} available");

        // 请求的寄存器数与响应回来的数据量必须严格一致：设备少给一截时
        // 「读出一半、其余补 0」看起来像正常值，比直接失败难查得多。
        var expected = Math.Max(1, p.Length) * 2;
        if (dataBytes != expected)
            throw DriverException.ProtocolError("modbus", "decode",
                $"file record returned {dataBytes} byte(s), the point expects {expected}");

        var data = response.Slice(4, dataBytes);

        try
        {
            var v = ValueCodec.Decode(data, p.DataType, p.ByteOrder, p.Elements);
            return new[] { new RawSample(p.Id, v, QualityType.Normal, null) };
        }
        catch (Exception ex)
        {
            return new[] { Bad(p.Id, QualityType.Exception, ex.Message) };
        }
    }

    public IReadOnlyList<RawSample> DecodeRead(IReadOnlyList<PointRef> points, ReadOnlySpan<byte> response)
    {
        var arr = points.ToArray();

        if (IsFileSpan(arr))
            return DecodeReadFile(arr, response);

        var window = Window(arr);
        var (fc, _, _) = ModbusConstants.FunctionForArea(window.Area);

        if (response.Length == 0)
            throw DriverException.ProtocolError("modbus", "decode", "empty response");

        if ((response[0] & 0x80) != 0)
            throw ExceptionError(response, "read");

        if (response[0] != fc)
            throw DriverException.ProtocolError("modbus", "decode",
                $"function echo 0x{response[0]:x2}, want 0x{fc:x2}");

        if (response.Length < 2)
            throw DriverException.ProtocolError("modbus", "decode", "missing byte count");

        var bc = response[1];

        // 字节数与功能码必须自洽：多一个少一个都说明帧边界错了，不能"按需截取"。
        var expectedBytes = window.ByteCount;
        if (bc != expectedBytes)
            throw DriverException.ProtocolError("modbus", "decode",
                $"byte count {bc} does not match window {expectedBytes}");

        if (response.Length < 2 + bc)
            throw DriverException.ProtocolError("modbus", "decode",
                $"truncated payload: have {response.Length - 2}, need {bc}");

        var data = response.Slice(2, bc);
        var result = new List<RawSample>(arr.Length);

        foreach (var p in arr)
        {
            var rel = p.Address.Offset - window.Start;

            if (window.IsBits)
            {
                if (rel < 0 || rel / 8 >= data.Length)
                {
                    result.Add(Bad(p.Id, QualityType.DataTypeError, "bit offset out of range"));
                    continue;
                }
                var v = (data[rel / 8] & (1 << (rel % 8))) != 0;
                result.Add(new RawSample(p.Id, DataValue.Boolean(v), QualityType.Normal, null));
                continue;
            }

            var n = Math.Max(1, p.Length) * 2;
            var off = rel * 2;
            if (off < 0 || off + n > data.Length)
            {
                result.Add(Bad(p.Id, QualityType.DataTypeError, "register window out of range"));
                continue;
            }

            // 字区里的 Bool：按位取或按字非零。
            if (p.DataType == DataType.Bool)
            {
                var word = BinaryPrimitives.ReadUInt16BigEndian(data.Slice(off, 2));
                var v = p.Address.Bit is >= 0 and <= 15
                    ? (word & (1 << p.Address.Bit)) != 0
                    : word != 0;
                result.Add(new RawSample(p.Id, DataValue.Boolean(v), QualityType.Normal, null));
                continue;
            }

            try
            {
                var v = ValueCodec.Decode(data.Slice(off, n), p.DataType, p.ByteOrder, p.Elements);
                result.Add(new RawSample(p.Id, v, QualityType.Normal, null));
            }
            catch (Exception ex)
            {
                result.Add(Bad(p.Id, QualityType.Exception, ex.Message));
            }
        }

        return result;
    }

    public byte[] EncodeWrite(WriteCommand cmd)
    {
        var p = cmd.Point;

        if (p.Address.Kind == PointAddressKind.File)
            return EncodeWriteFile(cmd);

        if (p.Address.Kind != PointAddressKind.Register)
            throw DriverException.Unsupported("modbus", "encode", "only register addresses are writable");
        if (p.Address.Offset is < 0 or > 0xFFFF)
            throw DriverException.Address("modbus", "encode", $"offset {p.Address.Offset} out of range");

        var area = (p.Address.Area ?? string.Empty).Trim().ToLowerInvariant();

        if (p.DataType == DataType.Bool)
        {
            if (area is not ("coil" or "coils"))
                throw DriverException.Unsupported("modbus", "encode",
                    $"bool write requires coil area, got '{area}'");

            var pdu = new byte[5];
            pdu[0] = ModbusConstants.FcWriteSingleCoil;
            BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(1, 2), (ushort)p.Address.Offset);
            BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(3, 2),
                cmd.Value.AsBool() ? (ushort)0xFF00 : (ushort)0x0000);
            return pdu;
        }

        var (_, _, isReadOnly) = ModbusConstants.FunctionForArea(area);
        if (isReadOnly)
            throw DriverException.Unsupported("modbus", "encode", $"area '{area}' is read-only");

        var data = ValueCodec.Encode(cmd.Value, p.DataType, p.ByteOrder, Math.Max(1, p.Length));

        if (data.Length == 2)
        {
            var pdu = new byte[5];
            pdu[0] = ModbusConstants.FcWriteSingleRegister;
            BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(1, 2), (ushort)p.Address.Offset);
            pdu[3] = data[0];
            pdu[4] = data[1];
            return pdu;
        }

        var regs = data.Length / 2;
        if (regs > ModbusConstants.MaxWriteRegisters)
            throw DriverException.Unsupported("modbus", "encode",
                $"{regs} registers exceeds write limit {ModbusConstants.MaxWriteRegisters}");

        var multi = new byte[6 + data.Length];
        multi[0] = ModbusConstants.FcWriteMultipleRegs;
        BinaryPrimitives.WriteUInt16BigEndian(multi.AsSpan(1, 2), (ushort)p.Address.Offset);
        BinaryPrimitives.WriteUInt16BigEndian(multi.AsSpan(3, 2), (ushort)regs);
        multi[5] = (byte)data.Length;
        data.CopyTo(multi.AsSpan(6));
        return multi;
    }

    /// <summary>
    /// FC21 写文件记录。请求与 FC20 的自描述结构一致，只是多了要写的数据：
    /// 功能码 + 字节数 + [参考类型 + 文件号 + 记录号 + 记录长度 + 数据]。
    ///
    /// 记录长度字段写的是**寄存器数**，数据长度靠「字节数字段 - 7」推出，
    /// 两者必须自洽（设备按记录长度校验数据量，对不上会回 exception 03）。
    /// </summary>
    private byte[] EncodeWriteFile(WriteCommand cmd)
    {
        var p = cmd.Point;
        RejectFileOffset(p);

        var fileId = FileIdOf(p);
        var recordId = RecordIdOf(p);

        var data = ValueCodec.Encode(cmd.Value, p.DataType, p.ByteOrder, Math.Max(1, p.Length));

        if (data.Length % 2 != 0)
            throw DriverException.ProtocolError("modbus", "encode",
                $"'{p.Id}' encodes to {data.Length} byte(s); a file record holds whole registers");

        if (data.Length > ModbusConstants.MaxFileRecordData)
            throw DriverException.Unsupported("modbus", "encode",
                $"'{p.Id}' needs {data.Length} data byte(s), the file-record limit is {ModbusConstants.MaxFileRecordData}");

        const int header = 7; // 参考类型(1) + 文件号(2) + 记录号(2) + 记录长度(2)
        var pdu = new byte[2 + header + data.Length];
        pdu[0] = ModbusConstants.FcWriteFileRecord;
        pdu[1] = (byte)(header + data.Length);        // 后续字节数
        pdu[2] = ModbusConstants.FileReferenceType;
        BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(3, 2), (ushort)fileId);
        BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(5, 2), (ushort)recordId);
        BinaryPrimitives.WriteUInt16BigEndian(pdu.AsSpan(7, 2), (ushort)(data.Length / 2));
        data.CopyTo(pdu.AsSpan(9));
        return pdu;
    }

    public WriteResult DecodeWrite(WriteCommand cmd, ReadOnlySpan<byte> response)
    {
        if (response.Length == 0)
            throw DriverException.ProtocolError("modbus", "decode-write", "empty response");

        if ((response[0] & 0x80) != 0)
            throw ExceptionError(response, "write");

        var expected = cmd.Point.Address.Kind == PointAddressKind.File
            ? ModbusConstants.FcWriteFileRecord
            : cmd.Point.DataType == DataType.Bool
                ? ModbusConstants.FcWriteSingleCoil
                : cmd.Point.Length <= 1 ? ModbusConstants.FcWriteSingleRegister : ModbusConstants.FcWriteMultipleRegs;

        if (response[0] != expected)
            throw DriverException.ProtocolError("modbus", "decode-write",
                $"function echo 0x{response[0]:x2}, want 0x{expected:x2}");

        if (response.Length < 5)
            throw DriverException.ProtocolError("modbus", "decode-write", "truncated write response");

        // 回显必须与请求逐字节一致：FC05/FC06 回显地址与值，FC16 回显地址与数量，
        // FC21 回显整个子请求（含数据）。只比地址的话，「写 1 却回显 0」会被当成成功——
        // CRC 挡得住线路噪声，挡不住从站回错值或单元号配错。重新编码一次请求即可拿到全部期望字节。
        var sent = EncodeWrite(cmd);
        var echo = Math.Min(sent.Length, response.Length);
        if (!response[..echo].SequenceEqual(sent.AsSpan(0, echo)))
            throw DriverException.ProtocolError("modbus", "decode-write",
                $"echo {Convert.ToHexString(response[..echo])} does not match request {Convert.ToHexString(sent.AsSpan(0, echo))}");

        // FC21 的响应必须把整段请求回显完（含数据）：只回了头部就说明从站没真正写，
        // 或者帧被截断——两种情况都不能当成功。
        if (expected == ModbusConstants.FcWriteFileRecord && response.Length < sent.Length)
            throw DriverException.ProtocolError("modbus", "decode-write",
                $"file-record write echoed {response.Length} byte(s), the request was {sent.Length}");

        return new WriteResult(cmd.Point.Id, true, QualityType.Normal, DateTimeOffset.UtcNow);
    }

    private static DriverException ExceptionError(ReadOnlySpan<byte> response, string op)
    {
        var code = response.Length >= 2 ? response[1] : (byte)0;
        return code switch
        {
            0x01 => DriverException.Unsupported("modbus", op, "exception 01: illegal function"),
            0x02 => DriverException.Address("modbus", op, "exception 02: illegal data address"),
            0x03 => DriverException.ProtocolError("modbus", op, "exception 03: illegal data value"),
            0x04 => new DriverException(ErrorKind.Connection, "modbus", op,
                "exception 04: slave device failure", temporary: true),
            0x05 => new DriverException(ErrorKind.Connection, "modbus", op,
                "exception 05: acknowledge", temporary: true),
            0x06 => new DriverException(ErrorKind.Connection, "modbus", op,
                "exception 06: slave busy", temporary: true),
            0x08 => new DriverException(ErrorKind.Connection, "modbus", op,
                "exception 08: memory parity error", temporary: true),
            0x0A => DriverException.Address("modbus", op, "exception 0A: gateway path unavailable"),
            0x0B => DriverException.Timeout("modbus", op, "exception 0B: gateway target failed to respond"),
            _ => DriverException.ProtocolError("modbus", op, $"exception 0x{code:x2}"),
        };
    }

    private static RawSample Bad(string point, QualityType q, string msg)
        => new(point, null, q, null, msg);
}