using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Fins;

/// <summary>一个 FINS/TCP 外层包：16 字节头里的 command/error 与随后 payload。</summary>
public readonly record struct FinsTcpPacket(uint Command, uint ErrorCode, byte[] Payload);

/// <summary>
/// W421 FINS/TCP 外层 framing 与节点地址握手。
///
/// 16 字节头是 <c>FINS</c> magic + 大端 length + 大端 command + 大端 error；
/// length 统计的是 magic/length 之**后**的全部字节（即 command + error + payload），
/// 不是 payload 长度——差 8 字节的误读会在 TCP 上表现为「多读/少读半帧」，
/// 之后所有响应都错位，所以这里按精确等长拒绝。
///
/// 节点握手（command 0/1）与普通 FINS 帧（command 2）共用这层封装；
/// command 3 是服务端单方面发出的 Frame Send Error Notification，没有 FINS payload。
/// </summary>
public static class FinsTcpFrame
{
    /// <summary>Node Address Data Send：客户端 → 服务端，请求分配/确认节点号。</summary>
    public const uint CommandNodeAddressSendClient = 0x00000000;

    /// <summary>Node Address Data Send：服务端 → 客户端，回填客户端与服务端节点号。</summary>
    public const uint CommandNodeAddressSendServer = 0x00000001;

    /// <summary>普通 FINS 帧：请求与响应都用这个 command 封装。</summary>
    public const uint CommandFrameSend = 0x00000002;

    /// <summary>Frame Send Error Notification：服务端发送失败时回的通知，无 FINS payload。</summary>
    public const uint CommandFrameSendError = 0x00000003;

    private const string Protocol = "fins";

    /// <summary>magic(4) + length(4) + command(4) + error(4)。</summary>
    private const int HeaderLength = 16;

    /// <summary>length 字段之前的字节数；length 从 command 首字节开始计。</summary>
    private const int LengthPrefix = 8;

    private const int NodeAddressLength = 4;
    private const int NodeResponsePayloadLength = 8;

    private static ReadOnlySpan<byte> Magic => "FINS"u8;

    /// <summary>按 FINS/TCP 外层格式封装任意 command 与 payload。</summary>
    public static byte[] Build(uint command, uint errorCode, ReadOnlySpan<byte> payload)
    {
        var frame = new byte[HeaderLength + payload.Length];
        Magic.CopyTo(frame);
        BinaryPrimitives.WriteUInt32BigEndian(
            frame.AsSpan(4), checked((uint)(LengthPrefix + payload.Length)));
        BinaryPrimitives.WriteUInt32BigEndian(frame.AsSpan(8), command);
        BinaryPrimitives.WriteUInt32BigEndian(frame.AsSpan(12), errorCode);
        payload.CopyTo(frame.AsSpan(HeaderLength));
        return frame;
    }

    /// <summary>
    /// 拆开 FINS/TCP 外层包并校验 magic 与 length。
    ///
    /// 只校验外层：command 的合法性由具体调用方（节点握手或普通帧）决定，
    /// 这样 command 3 的错误通知也能被原样交给驱动日志。
    /// </summary>
    public static FinsTcpPacket Parse(ReadOnlySpan<byte> frame)
    {
        if (frame.Length < HeaderLength)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS/TCP frame is {frame.Length} bytes; the header alone needs {HeaderLength}");

        if (!frame[..Magic.Length].SequenceEqual(Magic))
            throw DriverException.ProtocolError(Protocol, "decode",
                "FINS/TCP frame does not start with the 'FINS' magic");

        var declared = BinaryPrimitives.ReadUInt32BigEndian(frame[4..8]);
        var actual = frame.Length - LengthPrefix;
        if (declared != (uint)actual)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS/TCP length field says {declared} bytes after the magic/length prefix, " +
                $"but the frame carries {actual}");

        var command = BinaryPrimitives.ReadUInt32BigEndian(frame[8..12]);
        var errorCode = BinaryPrimitives.ReadUInt32BigEndian(frame[12..16]);
        return new FinsTcpPacket(command, errorCode, frame[HeaderLength..].ToArray());
    }

    /// <summary>
    /// 构造节点地址自动分配请求。client node 0 表示「请服务端分配」；
    /// 1..254 表示客户端指定节点号。
    /// </summary>
    public static byte[] BuildNodeAddressSend(uint clientNode)
    {
        ValidateNode(clientNode, allowZero: true);

        Span<byte> payload = stackalloc byte[NodeAddressLength];
        BinaryPrimitives.WriteUInt32BigEndian(payload, clientNode);
        return Build(CommandNodeAddressSendClient, 0, payload);
    }

    /// <summary>构造节点地址响应：客户端节点号 + 服务端节点号。</summary>
    public static byte[] BuildNodeAddressResponse(uint clientNode, uint serverNode)
    {
        ValidateNode(clientNode, allowZero: false);
        ValidateNode(serverNode, allowZero: false);

        Span<byte> payload = stackalloc byte[NodeResponsePayloadLength];
        BinaryPrimitives.WriteUInt32BigEndian(payload, clientNode);
        BinaryPrimitives.WriteUInt32BigEndian(payload[NodeAddressLength..], serverNode);
        return Build(CommandNodeAddressSendServer, 0, payload);
    }

    /// <summary>
    /// 解析节点地址响应，返回（客户端节点号，服务端节点号）。
    ///
    /// 这里强制 command 1、error 0、payload 恰为 8 字节：节点握手失败的响应
    /// 如果被当成「分配成功」继续发 FINS 帧，后续每个点位都会以错误的
    /// 源节点号上线，表现为整机超时而不是一次握手错误。
    /// </summary>
    public static (uint ClientNode, uint ServerNode) ParseNodeAddressResponse(ReadOnlySpan<byte> frame)
    {
        var packet = Parse(frame);

        if (packet.Command != CommandNodeAddressSendServer)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS/TCP node address response command is 0x{packet.Command:X8}, " +
                $"expected 0x{CommandNodeAddressSendServer:X8}");

        if (packet.ErrorCode != 0)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS/TCP node address response carries error 0x{packet.ErrorCode:X8}");

        if (packet.Payload.Length != NodeResponsePayloadLength)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FINS/TCP node address response payload is {packet.Payload.Length} bytes, " +
                $"expected {NodeResponsePayloadLength}");

        var clientNode = BinaryPrimitives.ReadUInt32BigEndian(packet.Payload.AsSpan(0, NodeAddressLength));
        var serverNode = BinaryPrimitives.ReadUInt32BigEndian(packet.Payload.AsSpan(NodeAddressLength, NodeAddressLength));
        return (clientNode, serverNode);
    }

    private static void ValidateNode(uint node, bool allowZero)
    {
        var minimum = allowZero ? 0u : 1u;
        if (node < minimum || node > 254)
            throw DriverException.Address(Protocol, "encode",
                $"FINS/TCP node address {node} must be {(allowZero ? "0..254" : "1..254")} " +
                "(0 requests automatic allocation)");
    }
}
