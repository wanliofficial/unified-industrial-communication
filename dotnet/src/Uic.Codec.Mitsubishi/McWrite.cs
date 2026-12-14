using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 批量写（命令 0x1401）。字单位数据每点 2 字节；位单位每 2 点 1 字节（先出现的点在高 4 位）。
///
/// 数据字节必须由驱动按点位类型编码、并按 MC 线上顺序（字内小端）排好再传进来；
/// 本层只负责把它接到帧上，不做类型解释——值编解码归 <c>Uic.Driver/ValueCodec</c>。
/// </summary>
public static class McWrite
{
    public static byte[] BuildRequest(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        ReadOnlySpan<byte> data, string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits,
            bits ? McConstants.MaxWriteBits : McConstants.MaxWriteWords, protocol);
        McGuards.Guard3eDevice(device, protocol);

        var expected = DataBytes(count, bits);
        if (data.Length != expected)
            throw new DriverException(ErrorKind.Internal, protocol ?? McFrame.Protocol, "encode",
                $"{device.Name}: write payload is {data.Length} byte(s), {count} point(s) need {expected}");

        var body = new byte[10 + data.Length];
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(0, 2), McConstants.CommandBatchWrite);
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(2, 2),
            bits ? McConstants.SubcommandBit : McConstants.SubcommandWord);
        McGuards.WriteDevice(body.AsSpan(4, 3), offset);
        body[7] = (byte)device.Code;
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(8, 2), (ushort)count);
        data.CopyTo(body.AsSpan(10));

        return McFrame.BuildRequest(station, body);
    }

    /// <summary>解析写响应：只回端码，不回数据。返回分类供驱动逐点裁决。</summary>
    public static McEndResult ParseResponse(ReadOnlySpan<byte> frame, string? protocol = null)
    {
        var data = McFrame.ParseResponse(frame, out var endCode, protocol);

        // 写响应带数据说明对端把读响应错配过来了；当成协议错，不猜。
        McGuards.GuardLength("write", data.Length, 0, protocol);

        return McEndCode.Classify(endCode);
    }

    public static int DataBytes(int count, bool bits) => McWords.DataBytes(count, bits);
}