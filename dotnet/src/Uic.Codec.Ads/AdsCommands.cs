using System.Buffers.Binary;
using System.Text;
using Uic.Driver;

namespace Uic.Codec.Ads;

/// <summary>ADS Read 响应：Result + Length + Data。</summary>
public readonly record struct AdsReadResult(uint Result, byte[] Data);

/// <summary>ADS Write 响应：仅 Result。</summary>
public readonly record struct AdsWriteResult(uint Result);

/// <summary>ADS ReadWrite 响应：Result + Length + Data。</summary>
public readonly record struct AdsReadWriteResult(uint Result, byte[] Data);

/// <summary>ADS Read State 响应：Result + AdsState(2) + DeviceState(2)。</summary>
public readonly record struct AdsReadStateResult(uint Result, ushort AdsState, ushort DeviceState);

/// <summary>ADS Read Device Info 响应：Result + Major + Minor + Build(2) + DeviceName(16)。</summary>
public readonly record struct AdsDeviceInfoResult(uint Result, byte Major, byte Minor, ushort Build, string DeviceName);

/// <summary>
/// ADS 各命令的请求体/响应体纯函数编解码（不含 32 字节 AMS 头，也不含 AMS/TCP 外层）。
///
/// 请求体布局（多字节小端）：
///   Read      = IndexGroup(4) + IndexOffset(4) + Length(4)
///   Write     = IndexGroup(4) + IndexOffset(4) + Length(4) + Data(n)
///   ReadWrite = IndexGroup(4) + IndexOffset(4) + ReadLength(4) + WriteLength(4) + WriteData(n)
///   ReadDeviceInfo / ReadState 请求无附加数据。
/// 响应体一律以 Result(4) 开头：0 表示该命令成功，非 0 为 ADS 返回码（经 <see cref="AdsErrorCode"/> 映射）。
/// </summary>
public static class AdsCommands
{
    private const string Protocol = "ads";

    /// <summary>Read 请求体：IndexGroup + IndexOffset + Length。</summary>
    public static byte[] BuildRead(uint indexGroup, uint indexOffset, uint length)
    {
        var body = new byte[12];
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(0, 4), indexGroup);
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(4, 4), indexOffset);
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(8, 4), length);
        return body;
    }

    /// <summary>Write 请求体：IndexGroup + IndexOffset + Length + Data。</summary>
    public static byte[] BuildWrite(uint indexGroup, uint indexOffset, ReadOnlySpan<byte> data)
    {
        var body = new byte[12 + data.Length];
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(0, 4), indexGroup);
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(4, 4), indexOffset);
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(8, 4), (uint)data.Length);
        if (!data.IsEmpty) data.CopyTo(body.AsSpan(12));
        return body;
    }

    /// <summary>ReadWrite 请求体：IndexGroup + IndexOffset + ReadLength + WriteLength + WriteData。</summary>
    public static byte[] BuildReadWrite(
        uint indexGroup, uint indexOffset, uint readLength, ReadOnlySpan<byte> writeData)
    {
        var body = new byte[16 + writeData.Length];
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(0, 4), indexGroup);
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(4, 4), indexOffset);
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(8, 4), readLength);
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(12, 4), (uint)writeData.Length);
        if (!writeData.IsEmpty) writeData.CopyTo(body.AsSpan(16));
        return body;
    }

    /// <summary>Read Device Info 请求体（空）。</summary>
    public static byte[] BuildReadDeviceInfoRequest() => Array.Empty<byte>();

    /// <summary>Read State 请求体（空）。</summary>
    public static byte[] BuildReadStateRequest() => Array.Empty<byte>();

    /// <summary>读取响应体的 Result(4) 字段（不足 4 字节返回 0）。供驱动在解析前判 0x711 自愈。</summary>
    public static uint ResultOf(ReadOnlySpan<byte> response)
        => response.Length < 4 ? 0u : BinaryPrimitives.ReadUInt32LittleEndian(response[..4]);

    /// <summary>Read 响应：Result + Length + Data；Result!=0 抛对应 DriverException。</summary>
    public static AdsReadResult ParseRead(ReadOnlySpan<byte> response)
    {
        RequireAtLeast(response, 8, "read");
        var result = BinaryPrimitives.ReadUInt32LittleEndian(response[..4]);
        if (result != 0) throw AdsErrorCode.ExceptionFor(result, "read");
        var length = BinaryPrimitives.ReadUInt32LittleEndian(response.Slice(4, 4));
        RequireAtLeast(response, 8 + (int)length, "read data");
        return new AdsReadResult(result, response.Slice(8, (int)length).ToArray());
    }

    /// <summary>Write 响应：Result(4)。</summary>
    public static AdsWriteResult ParseWrite(ReadOnlySpan<byte> response)
    {
        RequireAtLeast(response, 4, "write");
        var result = BinaryPrimitives.ReadUInt32LittleEndian(response[..4]);
        if (result != 0) throw AdsErrorCode.ExceptionFor(result, "write");
        return new AdsWriteResult(result);
    }

    /// <summary>ReadWrite 响应：Result + Length + Data。</summary>
    public static AdsReadWriteResult ParseReadWrite(ReadOnlySpan<byte> response)
    {
        RequireAtLeast(response, 8, "readwrite");
        var result = BinaryPrimitives.ReadUInt32LittleEndian(response[..4]);
        if (result != 0) throw AdsErrorCode.ExceptionFor(result, "readwrite");
        var length = BinaryPrimitives.ReadUInt32LittleEndian(response.Slice(4, 4));
        RequireAtLeast(response, 8 + (int)length, "readwrite data");
        return new AdsReadWriteResult(result, response.Slice(8, (int)length).ToArray());
    }

    /// <summary>Read State 响应：Result + AdsState(2) + DeviceState(2)。</summary>
    public static AdsReadStateResult ParseReadState(ReadOnlySpan<byte> response)
    {
        RequireAtLeast(response, 8, "read state");
        var result = BinaryPrimitives.ReadUInt32LittleEndian(response[..4]);
        if (result != 0) throw AdsErrorCode.ExceptionFor(result, "read state");
        var adsState = BinaryPrimitives.ReadUInt16LittleEndian(response.Slice(4, 2));
        var deviceState = BinaryPrimitives.ReadUInt16LittleEndian(response.Slice(6, 2));
        return new AdsReadStateResult(result, adsState, deviceState);
    }

    /// <summary>Read Device Info 响应：Result + Major + Minor + Build(2) + DeviceName(16)。</summary>
    public static AdsDeviceInfoResult ParseDeviceInfo(ReadOnlySpan<byte> response)
    {
        RequireAtLeast(response, 24, "device info");
        var result = BinaryPrimitives.ReadUInt32LittleEndian(response[..4]);
        if (result != 0) throw AdsErrorCode.ExceptionFor(result, "device info");
        var major = response[4];
        var minor = response[5];
        var build = BinaryPrimitives.ReadUInt16LittleEndian(response.Slice(6, 2));
        var name = TrimDeviceName(response.Slice(8, 16));
        return new AdsDeviceInfoResult(result, major, minor, build, name);
    }

    private static string TrimDeviceName(ReadOnlySpan<byte> raw)
    {
        var end = raw.IndexOf((byte)0);
        if (end < 0) end = raw.Length;
        // 设备名右补空格是常见现场写法，去掉尾部空格再返回。
        return Encoding.ASCII.GetString(raw[..end]).TrimEnd(' ');
    }

    private static void RequireAtLeast(ReadOnlySpan<byte> response, int min, string what)
    {
        if (response.Length < min)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"ADS {what} response needs at least {min} bytes, got {response.Length}");
    }
}