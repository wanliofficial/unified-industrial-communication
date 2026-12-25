using Uic.Codec.Ppi;
using Uic.Codec.S7;
using Uic.Driver;
using Uic.Sim.S7;

namespace Uic.Sim.Ppi;

/// <summary>
/// 把 PPI 请求帧变成 PPI 响应帧。纯函数：给定请求帧与内存模型返回响应字节，不碰套接字。
///
/// 应用层不重写：PPI 的作业就是一段 S7 作业（spec §1.4），所以这里剥掉 PPI 链路层后
/// 直接交给 <see cref="S7SlaveHandler"/>，再把返回的 S7 响应 PDU 套回 PPI 数据帧
/// （外层 FC = <c>0x08</c>，DA/SA 对调）。V 内存走 DB1，M/I/Q 走各自区码，
/// AI/AQ 走 0x06/0x07——都由 <see cref="S7SlaveModel"/> 的区表提供。
/// </summary>
public static class PpiSlaveHandler
{
    /// <summary>处理一帧请求，返回要发回的完整 PPI 数据帧。</summary>
    public static byte[] Handle(S7SlaveModel model, ReadOnlySpan<byte> requestFrame)
    {
        var frame = PpiFrame.Decode(requestFrame);

        if (frame.Error is not null)
            throw DriverException.ProtocolError(
                PpiConstants.ProtocolName, "slave", frame.Error);

        if (frame.Kind != PpiFrameKind.Data)
            throw DriverException.ProtocolError(
                PpiConstants.ProtocolName, "slave",
                $"expected a data frame, got {frame.Kind}");

        if (frame.Fc is not (PpiConstants.FcRead or PpiConstants.FcWrite))
            throw DriverException.ProtocolError(
                PpiConstants.ProtocolName, "slave",
                $"unsupported link function 0x{frame.Fc:x2} (PPI master sends 0x6C read / 0x7C write)");

        var response = S7SlaveHandler.Handle(model, frame.S7Job);

        // 响应帧的 DA 是主站、SA 是从站，与请求相反。
        return PpiFrame.Encode(response, PpiConstants.FcData, frame.Sa, frame.Da);
    }

    /// <summary>从站「已收到命令」单字节应答 <c>E5</c>。</summary>
    public static byte[] Ack() => [PpiConstants.Ack];

    /// <summary>
    /// 写响应帧里的每一项是否都被接受（S7 写响应的数据段就是逐项返回码）。
    /// 全部 <c>0xFF</c> 才算接受；被拒时从站回数据帧而不是 <c>E5</c>，主站才能报出原因。
    /// </summary>
    public static bool WriteAccepted(byte[] responseFrame)
    {
        var frame = PpiFrame.Decode(responseFrame);
        if (frame.Error is not null || frame.Kind != PpiFrameKind.Data) return false;

        var pdu = S7Frame.Parse(frame.S7Job);
        if (pdu.Data.Length == 0) return false;

        foreach (var code in pdu.Data)
            if (code != S7Constants.ReturnOk) return false;

        return true;
    }

    /// <summary>请求帧是读（<c>0x6C</c>）还是写（<c>0x7C</c>）。</summary>
    public static bool IsWrite(ReadOnlySpan<byte> requestFrame)
    {
        var frame = PpiFrame.Decode(requestFrame);
        return frame.Kind == PpiFrameKind.Data && frame.Fc == PpiConstants.FcWrite;
    }
}
