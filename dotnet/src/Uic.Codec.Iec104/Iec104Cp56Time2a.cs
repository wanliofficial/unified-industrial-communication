using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Iec104;

/// <summary>CP56Time2a 解出的原始字段（年是从 2000 起的偏移 0..99）。</summary>
public readonly record struct Iec104TimeStamp(
    int Milliseconds,
    int Minute,
    int Hour,
    int Day,
    int DayOfWeek,
    int Month,
    int Year,
    bool Invalid,
    bool SummerTime)
{
    /// <summary>把字段还原成本地/未指定时区的 DateTime（毫秒在分钟内，0..59999）。</summary>
    public DateTime ToDateTime()
    {
        var seconds = Milliseconds / 1000;
        var millis = Milliseconds % 1000;
        return new DateTime(2000 + Year, Month, Day, Hour, Minute, seconds, millis, DateTimeKind.Unspecified);
    }
}

/// <summary>
/// CP56Time2a 7 字节时标编/解（IEC 60870-5-4 6.8）。
///
/// 字节布局：毫秒(2,小端,0..59999) / 分(bit0..5)+IV(bit7) / 时(bit0..4)+SU(bit7) /
/// 日(bit0..4)+星期(bit5..7) / 月(bit0..3) / 年(2000 起 0..99)。星期按 IEC 值：
/// 1=周一..7=周日（0=未指定），.NET 的 Sunday=0 需映射成 7。
/// </summary>
public static class Iec104Cp56Time2a
{
    private const string Protocol = "iec104";
    private const int YearBase = 2000;

    /// <summary>CP56Time2a 固定 7 字节。</summary>
    public const int Length = 7;

    /// <summary>由 .NET DateTime 编码；IV/SU 显式给出（默认 0）。</summary>
    public static byte[] Encode(DateTime value, bool invalid = false, bool summerTime = false)
    {
        if (value.Year < YearBase || value.Year >= YearBase + 100)
            throw new ArgumentException(
                $"CP56Time2a year must be {YearBase}..{YearBase + 99}, got {value.Year}", nameof(value));

        var milliseconds = value.Second * 1000 + value.Millisecond;
        var dayOfWeek = value.DayOfWeek == DayOfWeek.Sunday ? 7 : (int)value.DayOfWeek;
        var stamp = new Iec104TimeStamp(
            milliseconds, value.Minute, value.Hour, value.Day, dayOfWeek, value.Month,
            value.Year - YearBase, invalid, summerTime);
        return Encode(stamp);
    }

    /// <summary>由原始字段编码，逐字段校验范围。</summary>
    public static byte[] Encode(Iec104TimeStamp value)
    {
        if (value.Milliseconds < 0 || value.Milliseconds > 59999)
            throw new ArgumentException("milliseconds within the minute must be 0..59999", nameof(value));
        if (value.Minute < 0 || value.Minute > 59)
            throw new ArgumentException("minute must be 0..59", nameof(value));
        if (value.Hour < 0 || value.Hour > 23)
            throw new ArgumentException("hour must be 0..23", nameof(value));
        if (value.Day < 1 || value.Day > 31)
            throw new ArgumentException("day must be 1..31", nameof(value));
        if (value.Month < 1 || value.Month > 12)
            throw new ArgumentException("month must be 1..12", nameof(value));
        if (value.Year < 0 || value.Year > 99)
            throw new ArgumentException("year offset must be 0..99", nameof(value));
        if (value.DayOfWeek < 0 || value.DayOfWeek > 7)
            throw new ArgumentException("day of week must be 0..7", nameof(value));

        var buffer = new byte[Length];
        BinaryPrimitives.WriteUInt16LittleEndian(buffer, (ushort)value.Milliseconds);
        buffer[2] = (byte)((value.Minute & 0x3F) | (value.Invalid ? 0x80 : 0));
        buffer[3] = (byte)((value.Hour & 0x1F) | (value.SummerTime ? 0x80 : 0));
        buffer[4] = (byte)((value.Day & 0x1F) | ((value.DayOfWeek & 0x07) << 5));
        buffer[5] = (byte)(value.Month & 0x0F);
        buffer[6] = (byte)value.Year;
        return buffer;
    }

    /// <summary>解码 7 字节时标；短缓冲或毫秒越界报协议错误。</summary>
    public static Iec104TimeStamp Decode(ReadOnlySpan<byte> buffer)
    {
        if (buffer.Length < Length)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"CP56Time2a needs {Length} bytes, got {buffer.Length}");

        var milliseconds = BinaryPrimitives.ReadUInt16LittleEndian(buffer);
        if (milliseconds > 59999)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"CP56Time2a millisecond field {milliseconds} is above 59999");

        var minute = buffer[2];
        var hour = buffer[3];
        var day = buffer[4];
        return new Iec104TimeStamp(
            milliseconds,
            minute & 0x3F,
            hour & 0x1F,
            day & 0x1F,
            (day >> 5) & 0x07,
            buffer[5] & 0x0F,
            buffer[6],
            (minute & 0x80) != 0,
            (hour & 0x80) != 0);
    }
}
