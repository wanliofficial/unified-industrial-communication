using System.Buffers.Binary;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 批量读（命令 0x0401）。字单位每点 2 字节，位单位每 2 点 1 字节。
///
/// 请求与响应都按「起始软元件 + 点数」组织：一窗只能覆盖同一软元件上连续的一段。
/// 跨软元件、跨空洞不能合成一帧——这是 MC 的寻址模型，不是驱动的取舍。
/// </summary>
public static class McRead
{
    public static byte[] BuildRequest(
        McStation station, McDeviceInfo device, int offset, int count, bool bits, string? protocol = null)
    {
        McGuards.GuardRange(device, offset, count, bits,
            bits ? McConstants.MaxReadBits : McConstants.MaxReadWords, protocol);
        McGuards.Guard3eDevice(device, protocol);

        var body = new byte[10];
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(0, 2), McConstants.CommandBatchRead);
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(2, 2),
            bits ? McConstants.SubcommandBit : McConstants.SubcommandWord);
        McGuards.WriteDevice(body.AsSpan(4, 3), offset);
        body[7] = (byte)device.Code;
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(8, 2), (ushort)count);

        return McFrame.BuildRequest(station, body);
    }

    /// <summary>解析响应；非零端码按分类抛异常，数据长度必须正好是期望字节数。</summary>
    public static byte[] ParseResponse(ReadOnlySpan<byte> frame, int expectedDataBytes, string? protocol = null)
    {
        var data = McFrame.ParseResponse(frame, out var endCode, protocol);
        McEndCode.ThrowIfFailed(endCode, "read", protocol ?? McFrame.Protocol);
        McGuards.GuardLength("read", data.Length, expectedDataBytes, protocol);
        return data;
    }

    /// <summary>一次读请求的响应数据字节数：字 2 字节/点，位 2 点/字节。</summary>
    public static int DataBytes(int count, bool bits) => McWords.DataBytes(count, bits);
}