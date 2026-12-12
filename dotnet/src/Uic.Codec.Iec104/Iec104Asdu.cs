using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Iec104;

/// <summary>一个信息对象：IOA + 原始信息体字节。</summary>
public readonly record struct Iec104Object(int InformationObjectAddress, byte[] InformationElements);

/// <summary>解析后的 ASDU：头字段 + 信息对象列表。</summary>
public sealed record Iec104AsduMessage(
    byte TypeId,
    bool Sq,
    int Count,
    byte Cause,
    bool Negative,
    bool Test,
    ushort CommonAddress,
    IReadOnlyList<Iec104Object> Objects);

/// <summary>
/// IEC 60870-5-104 的 ASDU 头与本期各类型信息体编/解。
///
/// 头固定 6 字节：TypeID(1) / VSQ(1) / COT(2) / CA(2,小端)。COT 低 6 位原因，bit6 P/N，
/// bit7 T。随后每个信息对象：IOA(3,小端) + 定长信息体（SQ=1 时只写一个 IOA，后跟
/// count 个连续元素）。数值（归一化 int16、短浮点 float32）一律小端，与 Mode 1 一致；
/// 驱动侧再经 `ValueCodec`（DataFormat.DCBA）落到 RawSample，这里不重复。
/// </summary>
public static class Iec104Asdu
{
    private const string Protocol = "iec104";

    /// <summary>ASDU 头：TypeID / VSQ / COT(2) / CA(2)。</summary>
    public const int HeaderLength = 6;

    /// <summary>信息对象地址 IOA 占 3 字节（小端）。</summary>
    public const int IoaLength = 3;

    /// <summary>总召唤请求（type 100，COT=激活，QOI=站召唤）。</summary>
    public static byte[] BuildInterrogation(ushort commonAddress, int ioa, byte qoi) =>
        Build(Iec104Constants.TypeInterrogation, Iec104Constants.CotActivation, commonAddress, sq: false,
            new[] { new Iec104Object(ioa, new[] { qoi }) });

    /// <summary>总召唤响应里的单点信息（type 1，COT=站召唤）。</summary>
    public static byte[] BuildSinglePoint(ushort commonAddress, int ioa, byte siq) =>
        Build(Iec104Constants.TypeSinglePoint, Iec104Constants.CotInterrogatedByStation, commonAddress, sq: false,
            new[] { new Iec104Object(ioa, new[] { siq }) });

    /// <summary>归一化测量值（type 9，int16 小端 + QDS）。</summary>
    public static byte[] BuildMeasuredNormalized(ushort commonAddress, int ioa, short value, byte qds)
    {
        var info = new byte[3];
        BinaryPrimitives.WriteInt16LittleEndian(info, value);
        info[2] = qds;
        return Build(Iec104Constants.TypeMeasuredNormalized, Iec104Constants.CotInterrogatedByStation,
            commonAddress, sq: false, new[] { new Iec104Object(ioa, info) });
    }

    /// <summary>短浮点测量值（type 13，float32 小端 + QDS）。</summary>
    public static byte[] BuildMeasuredFloat(ushort commonAddress, int ioa, float value, byte qds)
    {
        var info = new byte[5];
        WriteSingle(info, value);
        info[4] = qds;
        return Build(Iec104Constants.TypeMeasuredFloat, Iec104Constants.CotInterrogatedByStation,
            commonAddress, sq: false, new[] { new Iec104Object(ioa, info) });
    }

    /// <summary>单点命令（type 45，SCO bit0 = 合/分）。</summary>
    public static byte[] BuildSingleCommand(ushort commonAddress, int ioa, bool on) =>
        Build(Iec104Constants.TypeSingleCommand, Iec104Constants.CotActivation, commonAddress, sq: false,
            new[] { new Iec104Object(ioa, new[] { on ? Iec104Constants.SingleCommandOn : (byte)0x00 }) });

    /// <summary>短浮点设定命令（type 50，float32 小端 + QOI=0）。</summary>
    public static byte[] BuildSetpointFloat(ushort commonAddress, int ioa, float value)
    {
        var info = new byte[5];
        WriteSingle(info, value);
        info[4] = 0x00;
        return Build(Iec104Constants.TypeSetpointFloat, Iec104Constants.CotActivation, commonAddress, sq: false,
            new[] { new Iec104Object(ioa, info) });
    }

    /// <summary>时钟同步（type 103，CP56Time2a 7 字节原样携带）。</summary>
    public static byte[] BuildClockSync(ushort commonAddress, int ioa, ReadOnlySpan<byte> cp56)
    {
        if (cp56.Length != 7)
            throw new ArgumentException("CP56Time2a must be 7 bytes", nameof(cp56));
        return Build(Iec104Constants.TypeClockSync, Iec104Constants.CotActivation, commonAddress, sq: false,
            new[] { new Iec104Object(ioa, cp56.ToArray()) });
    }

    /// <summary>
    /// 通用拼帧：SQ=0 时每个对象各写一个 IOA；SQ=1 时只写一个 IOA，信息体按元素重复 count 次。
    /// </summary>
    public static byte[] Build(byte typeId, byte cause, ushort commonAddress, bool sq,
        IReadOnlyList<Iec104Object> objects)
    {
        if (objects is null || objects.Count == 0)
            throw new ArgumentException("ASDU needs at least one information object", nameof(objects));
        if (!Iec104Types.IsKnown(typeId))
            throw new ArgumentException($"TypeID {typeId} is not supported", nameof(typeId));
        ValidateCommonAddress(commonAddress);

        var elementSize = Iec104Types.InfoElementSize(typeId);
        int count;
        if (sq)
        {
            if (objects.Count != 1)
                throw new ArgumentException("SQ=1 requires exactly one information object", nameof(objects));
            var length = objects[0].InformationElements?.Length ?? 0;
            if (length == 0 || length % elementSize != 0)
                throw new ArgumentException(
                    $"SQ=1 information elements must be a positive multiple of {elementSize} bytes", nameof(objects));
            count = length / elementSize;
            if (count > Iec104Types.CountMask)
                throw new ArgumentException("ASDU count exceeds 127", nameof(objects));
        }
        else
        {
            count = objects.Count;
            if (count > Iec104Types.CountMask)
                throw new ArgumentException("ASDU count exceeds 127", nameof(objects));
            foreach (var item in objects)
            {
                ValidateIoa(item.InformationObjectAddress);
                if ((item.InformationElements?.Length ?? 0) != elementSize)
                    throw new ArgumentException(
                        $"TypeID {typeId} information element must be {elementSize} bytes", nameof(objects));
            }
        }

        var body = sq ? IoaLength + elementSize * count : count * (IoaLength + elementSize);
        var buffer = new byte[HeaderLength + body];
        buffer[0] = typeId;
        buffer[1] = Iec104Types.Vsq(sq, count);
        buffer[2] = cause;
        buffer[3] = 0; // originator
        BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(4), commonAddress);

        var offset = HeaderLength;
        if (sq)
        {
            var item = objects[0];
            ValidateIoa(item.InformationObjectAddress);
            WriteIoa(buffer.AsSpan(offset), item.InformationObjectAddress);
            offset += IoaLength;
            item.InformationElements.CopyTo(buffer.AsSpan(offset));
        }
        else
        {
            foreach (var item in objects)
            {
                WriteIoa(buffer.AsSpan(offset), item.InformationObjectAddress);
                offset += IoaLength;
                item.InformationElements.CopyTo(buffer.AsSpan(offset));
                offset += elementSize;
            }
        }

        return buffer;
    }

    /// <summary>拆一个 ASDU：头 + 信息对象列表，并拒绝未知类型/计数 0/长度不符/尾部多余字节。</summary>
    public static Iec104AsduMessage Parse(ReadOnlySpan<byte> buffer)
    {
        if (buffer.Length < HeaderLength)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 ASDU is {buffer.Length} bytes; the header alone needs {HeaderLength}");

        var typeId = buffer[0];
        if (!Iec104Types.IsKnown(typeId))
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 TypeID {typeId} is not supported");

        var vsq = buffer[1];
        var sq = (vsq & Iec104Types.SqBit) != 0;
        var count = vsq & Iec104Types.CountMask;
        if (count == 0)
            throw DriverException.ProtocolError(Protocol, "decode", "IEC 104 ASDU count must be at least 1");

        var cot = buffer[2];
        var cause = (byte)(cot & Iec104Types.CauseMask);
        var negative = (cot & Iec104Types.NegativeBit) != 0;
        var test = (cot & Iec104Types.TestBit) != 0;
        var commonAddress = BinaryPrimitives.ReadUInt16LittleEndian(buffer.Slice(4, 2));

        var elementSize = Iec104Types.InfoElementSize(typeId);
        var offset = HeaderLength;
        var objects = new List<Iec104Object>(sq ? 1 : count);

        if (sq)
        {
            offset = ReadObject(buffer, offset, elementSize * count, objects);
        }
        else
        {
            for (var i = 0; i < count; i++)
                offset = ReadObject(buffer, offset, elementSize, objects);
        }

        if (offset != buffer.Length)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 ASDU has {buffer.Length - offset} trailing byte(s)");

        return new Iec104AsduMessage(typeId, sq, count, cause, negative, test, commonAddress, objects);
    }

    private static int ReadObject(ReadOnlySpan<byte> buffer, int offset, int infoLength,
        List<Iec104Object> objects)
    {
        if (offset + IoaLength + infoLength > buffer.Length)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"IEC 104 ASDU is truncated at offset {offset}");
        var ioa = ReadIoa(buffer.Slice(offset, IoaLength));
        offset += IoaLength;
        var info = buffer.Slice(offset, infoLength).ToArray();
        offset += infoLength;
        objects.Add(new Iec104Object(ioa, info));
        return offset;
    }

    private static int ReadIoa(ReadOnlySpan<byte> span) =>
        span[0] | (span[1] << 8) | (span[2] << 16);

    private static void WriteIoa(Span<byte> span, int ioa)
    {
        span[0] = (byte)ioa;
        span[1] = (byte)(ioa >> 8);
        span[2] = (byte)(ioa >> 16);
    }

    private static void WriteSingle(Span<byte> span, float value) =>
        BinaryPrimitives.WriteUInt32LittleEndian(span, BitConverter.SingleToUInt32Bits(value));

    private static void ValidateCommonAddress(ushort commonAddress)
    {
        if (commonAddress == 0 || commonAddress > Iec104Constants.MaxCommonAddress)
            throw new ArgumentException(
                $"common address must be 1..{Iec104Constants.MaxCommonAddress}, got {commonAddress}",
                nameof(commonAddress));
    }

    private static void ValidateIoa(int ioa)
    {
        if (ioa < 0 || ioa > Iec104Constants.MaxObjectAddress)
            throw new ArgumentException(
                $"information object address must be 0..0x{Iec104Constants.MaxObjectAddress:X}, got {ioa}",
                nameof(ioa));
    }
}
