using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Ads;

/// <summary>一条 AMS 头的解析结果。多字节字段一律小端，与 ADS 线上字节序一致。</summary>
public readonly record struct AmsHeader(
    byte[] TargetNetId,
    ushort TargetPort,
    byte[] SourceNetId,
    ushort SourcePort,
    ushort CommandId,
    ushort StateFlags,
    uint DataLength,
    uint ErrorCode,
    uint InvokeId)
{
    /// <summary>StateFlags 的 response bit 是否被置（响应帧）。</summary>
    public bool IsResponse => (StateFlags & AdsConstants.ResponseBit) != 0;
}

/// <summary>
/// 32 字节 AMS 头的组帧/解析。头字段全部小端：
/// TargetNetId(6) + TargetPort(2) + SourceNetId(6) + SourcePort(2) +
/// CommandId(2) + StateFlags(2) + DataLength(4) + ErrorCode(4) + InvokeId(4)。
///
/// 头之后紧跟 <see cref="DataLength"/> 字节的 ADS 数据（各命令体）。AMS/TCP 外层 6 字节
/// （reserved + length）在 <see cref="AdsAmsHeader"/> 之外由驱动/传输层处理，本类只负责
/// 32 字节头本身——保持「纯函数、无 IO、可逐字节对拍手册」的一贯口径。
/// </summary>
public static class AdsAmsHeader
{
    private const string Protocol = "ads";

    /// <summary>
    /// 组装一条 AMS 请求头 + 可选 ADS 数据。返回的数组 = 32 字节头 + data。
    /// StateFlags 固定为请求位；InvokeId 由调用方提供。
    /// </summary>
    public static byte[] BuildRequest(
        ReadOnlySpan<byte> targetNetId,
        ushort targetPort,
        ReadOnlySpan<byte> sourceNetId,
        ushort sourcePort,
        ushort commandId,
        uint invokeId,
        ReadOnlySpan<byte> data = default)
    {
        if (targetNetId.Length != 6)
            throw DriverException.Address(Protocol, "encode", $"target NetId must be 6 bytes, got {targetNetId.Length}");
        if (sourceNetId.Length != 6)
            throw DriverException.Address(Protocol, "encode", $"source NetId must be 6 bytes, got {sourceNetId.Length}");

        var frame = new byte[AdsConstants.AmsHeaderLength + data.Length];
        targetNetId.CopyTo(frame.AsSpan(0, 6));
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(6, 2), targetPort);
        sourceNetId.CopyTo(frame.AsSpan(8, 6));
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(14, 2), sourcePort);
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(16, 2), commandId);
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(18, 2), AdsConstants.StateFlagsRequest);
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(20, 4), (uint)data.Length);
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(24, 4), 0); // ErrorCode：请求为 0
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(28, 4), invokeId);
        if (!data.IsEmpty) data.CopyTo(frame.AsSpan(AdsConstants.AmsHeaderLength));
        return frame;
    }

    /// <summary>解析 32 字节 AMS 头。长度不足抛 Address；不读取头后的 ADS 数据。</summary>
    public static AmsHeader Parse(ReadOnlySpan<byte> frame)
    {
        if (frame.Length < AdsConstants.AmsHeaderLength)
            throw DriverException.Address(Protocol, "decode",
                $"AMS frame must be at least {AdsConstants.AmsHeaderLength} bytes, got {frame.Length}");

        var targetNetId = frame.Slice(0, 6).ToArray();
        var targetPort = BinaryPrimitives.ReadUInt16LittleEndian(frame.Slice(6, 2));
        var sourceNetId = frame.Slice(8, 6).ToArray();
        var sourcePort = BinaryPrimitives.ReadUInt16LittleEndian(frame.Slice(14, 2));
        var commandId = BinaryPrimitives.ReadUInt16LittleEndian(frame.Slice(16, 2));
        var stateFlags = BinaryPrimitives.ReadUInt16LittleEndian(frame.Slice(18, 2));
        var dataLength = BinaryPrimitives.ReadUInt32LittleEndian(frame.Slice(20, 4));
        var errorCode = BinaryPrimitives.ReadUInt32LittleEndian(frame.Slice(24, 4));
        var invokeId = BinaryPrimitives.ReadUInt32LittleEndian(frame.Slice(28, 4));

        return new AmsHeader(
            targetNetId, targetPort, sourceNetId, sourcePort,
            commandId, stateFlags, dataLength, errorCode, invokeId);
    }
}
