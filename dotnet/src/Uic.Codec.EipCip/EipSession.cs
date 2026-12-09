using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>
/// Register Session（打开/关闭会话）的请求与响应编解码。
///
/// 会话句柄是封装层级的身份：Register 响应把它回给主站，此后所有 SendRRData 都带上它；
/// UnRegister 把它交回去。句柄在每次重连后可能变，所以只在这里读写，驱动不缓存跨连接的旧值。
/// </summary>
public static class EipSession
{
    /// <summary>
    /// Register Session 请求：命令 0x0065 + 4B 数据（协议版本 1、选项标志 0）。整帧 28 字节。
    /// </summary>
    public static byte[] BuildRegisterRequest(ulong senderContext = 0)
    {
        var data = new byte[EipConstants.RegisterDataSize];
        BinaryPrimitives.WriteUInt16LittleEndian(data.AsSpan(0, 2), EipConstants.ProtocolVersion);
        BinaryPrimitives.WriteUInt16LittleEndian(data.AsSpan(2, 2), 0); // options flags

        return EipEncap.BuildFrame(
            EipConstants.CmdRegisterSession, sessionHandle: 0, senderContext, data);
    }

    /// <summary>
    /// UnRegister Session 请求：命令 0x0066 + 无数据，带上要交还的会话句柄。
    /// </summary>
    public static byte[] BuildUnregisterRequest(uint sessionHandle, ulong senderContext = 0)
        => EipEncap.BuildFrame(
            EipConstants.CmdUnRegisterSession, sessionHandle, senderContext, ReadOnlySpan<byte>.Empty);

    /// <summary>
    /// 解析 Register Session 响应：回会话句柄 + 实际协议版本（+ 选项标志）。
    /// 校验命令字、封装状态、数据长度，避免把一条别的响应当成会话打开成功。
    /// </summary>
    public static EipSessionReply ParseRegisterResponse(ReadOnlySpan<byte> frame)
    {
        var header = EipEncap.ParseHeader(frame);
        if (header.Command != EipConstants.CmdRegisterSession)
        {
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "register_session",
                $"expected a RegisterSession response (0x{EipConstants.CmdRegisterSession:X4}) but got command 0x{header.Command:X4}");
        }

        if (header.Status != 0)
        {
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "register_session",
                $"RegisterSession failed with encapsulation status 0x{header.Status:X8}");
        }

        var data = EipEncap.DataOf(frame);
        if (data.Length < EipConstants.RegisterDataSize)
        {
            throw DriverException.ProtocolError(
                EipConstants.ProtocolName, "register_session",
                $"RegisterSession response carries {data.Length} data bytes, expected at least {EipConstants.RegisterDataSize}");
        }

        var protocolVersion = BinaryPrimitives.ReadUInt16LittleEndian(data[0..2]);
        var optionsFlags = BinaryPrimitives.ReadUInt16LittleEndian(data[2..4]);

        return new EipSessionReply(header.SessionHandle, protocolVersion, optionsFlags);
    }
}

/// <summary>Register Session 响应解析结果。</summary>
public readonly record struct EipSessionReply(uint SessionHandle, ushort ProtocolVersion, ushort OptionsFlags);