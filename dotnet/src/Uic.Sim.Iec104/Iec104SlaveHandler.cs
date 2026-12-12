using System.Buffers.Binary;
using Uic.Codec.Iec104;
using Uic.Driver;

namespace Uic.Sim.Iec104;

/// <summary>从站要回写的一帧：U 帧回功能码，S 帧只带 N(R)，I 帧带 ASDU。</summary>
public enum Iec104SlaveResponseKind
{
    UFrame,
    SFrame,
    IFrame,
}

/// <summary>从站对一次请求的响应。序号（N(S)/N(R)）由服务器写帧时补，不在纯函数里出现。</summary>
public readonly record struct Iec104SlaveResponse(
    Iec104SlaveResponseKind Kind, byte Function, byte[]? Asdu)
{
    public static Iec104SlaveResponse U(byte function) => new(Iec104SlaveResponseKind.UFrame, function, null);
    public static Iec104SlaveResponse S() => new(Iec104SlaveResponseKind.SFrame, 0, null);
    public static Iec104SlaveResponse I(byte[] asdu) => new(Iec104SlaveResponseKind.IFrame, 0, asdu);
}

/// <summary>
/// IEC 104 从站纯函数：请求 APCI + ASDU → 响应帧序列 + 内存模型变更。
///
/// 只做协议语义（STARTDT/STOPDT/TESTFR 确认、总召唤快照、命令应用与激活确认、时钟同步确认、
/// 未知 IOA 拒绝），不碰套接字与序号：TCP 分帧/写帧/断开由 <c>Iec104SlaveServer</c> 负责。
/// 这样语义用例不用起监听，也不会因为端口被占而闪断。
///
/// 快照约定：总召唤先回激活确认（COT=7），再按 IOA 升序回每个点位（COT=20），最后追加一个
/// S 帧作为「无更多数据」结束标记——驱动据此收齐快照。命令回激活确认，回显 TypeID+IOA+
/// 信息体；未命中 IOA 回 COT=47 且 P/N=1。
/// </summary>
public sealed class Iec104SlaveHandler
{
    private readonly Iec104SlaveModel _model;

    public Iec104SlaveHandler(Iec104SlaveModel model) =>
        _model = model ?? throw new ArgumentNullException(nameof(model));

    /// <summary>处理一帧请求，返回要回写的响应序列（可能为空，表示不需要回应）。</summary>
    public IReadOnlyList<Iec104SlaveResponse> Handle(Iec104Apci.ApciFrame apci, ReadOnlySpan<byte> asdu)
    {
        switch (apci.Format)
        {
            case Iec104Apci.Format.U:
                return HandleU(apci.UFunction);

            case Iec104Apci.Format.S:
                Volatile.Write(ref _model.LastAckReceiveSequence, apci.ReceiveSequence);
                return Array.Empty<Iec104SlaveResponse>();

            case Iec104Apci.Format.I:
                return HandleI(asdu);

            default:
                return Array.Empty<Iec104SlaveResponse>();
        }
    }

    private IReadOnlyList<Iec104SlaveResponse> HandleU(byte function)
    {
        switch (function)
        {
            case Iec104Constants.StartDtAct:
                Interlocked.Increment(ref _model.StartDtCount);
                return new[] { Iec104SlaveResponse.U(Iec104Constants.StartDtCon) };
            case Iec104Constants.StopDtAct:
                return new[] { Iec104SlaveResponse.U(Iec104Constants.StopDtCon) };
            case Iec104Constants.TestFrAct:
                return new[] { Iec104SlaveResponse.U(Iec104Constants.TestFrCon) };
            default:
                return Array.Empty<Iec104SlaveResponse>();
        }
    }

    private IReadOnlyList<Iec104SlaveResponse> HandleI(ReadOnlySpan<byte> asdu)
    {
        Iec104AsduMessage message;
        try
        {
            message = Iec104Asdu.Parse(asdu);
        }
        catch (DriverException)
        {
            // 解析不了的帧不是本期覆盖的类型，忽略而非拆链。
            return Array.Empty<Iec104SlaveResponse>();
        }

        switch (message.TypeId)
        {
            case Iec104Constants.TypeInterrogation:
                Interlocked.Increment(ref _model.InterrogationCount);
                return InterrogationResponses(message);

            case Iec104Constants.TypeSingleCommand:
            case Iec104Constants.TypeSetpointFloat:
                Interlocked.Increment(ref _model.ReceivedCommandCount);
                return CommandResponses(message);

            case Iec104Constants.TypeClockSync:
                return CommandResponses(message);

            default:
                return Array.Empty<Iec104SlaveResponse>();
        }
    }

    /// <summary>激活确认（COT=7）+ 按 IOA 升序的整站快照（COT=20）+ S 帧结束标记。</summary>
    private IReadOnlyList<Iec104SlaveResponse> InterrogationResponses(Iec104AsduMessage request)
    {
        var ca = request.CommonAddress;
        var requestObject = request.Objects[0];
        var qoi = requestObject.InformationElements.Length > 0
            ? requestObject.InformationElements[0]
            : Iec104Constants.InterrogationStation;

        var responses = new List<Iec104SlaveResponse>
        {
            Iec104SlaveResponse.I(Iec104Asdu.Build(
                Iec104Constants.TypeInterrogation, Iec104Constants.CotActivationCon, ca, sq: false,
                new[] { new Iec104Object(requestObject.InformationObjectAddress, new[] { qoi }) })),
        };

        foreach (var (ioa, point) in _model.Snapshot())
        {
            responses.Add(Iec104SlaveResponse.I(Iec104Asdu.Build(
                point.TypeId, Iec104Constants.CotInterrogatedByStation, ca, sq: false,
                new[] { new Iec104Object(ioa, point.Info) })));
        }

        // 「无更多数据」结束标记。
        responses.Add(Iec104SlaveResponse.S());
        return responses;
    }

    /// <summary>命令应用 + 激活确认；未命中 IOA 回 COT=47 否定确认；RejectNextCommand 注入否定确认。</summary>
    private IReadOnlyList<Iec104SlaveResponse> CommandResponses(Iec104AsduMessage request)
    {
        var ca = request.CommonAddress;
        var requestObject = request.Objects[0];
        var ioa = requestObject.InformationObjectAddress;

        // 故障注入：下一条命令回否定确认（COT=7 激活确认 + P/N=1）。
        if (_model.RejectNextCommand)
        {
            _model.RejectNextCommand = false;
            return Negative(request, requestObject, Iec104Constants.CotActivationCon);
        }

        // 未命中 IOA：不应用、回 COT=47 否定确认（驱动据此判写失败）。
        if (request.TypeId is Iec104Constants.TypeSingleCommand or Iec104Constants.TypeSetpointFloat
            && !_model.HasPoint(ioa))
        {
            return Negative(request, requestObject, Iec104Constants.CotUnknownObjectAddress);
        }

        // 应用命令到过程值；时钟同步本期只确认、不校正。
        switch (request.TypeId)
        {
            case Iec104Constants.TypeSingleCommand:
                _model.ApplySingleCommand(
                    ioa, (requestObject.InformationElements[0] & Iec104Constants.SingleCommandOn) != 0);
                break;
            case Iec104Constants.TypeSetpointFloat:
                _model.ApplySetpointFloat(ioa, BitConverter.UInt32BitsToSingle(
                    BinaryPrimitives.ReadUInt32LittleEndian(requestObject.InformationElements)));
                break;
        }

        // 激活确认：回显 TypeID + IOA + 信息体，COT=7（P/N=0）。
        var confirmation = Iec104Asdu.Build(
            request.TypeId, Iec104Constants.CotActivationCon, ca, sq: false,
            new[] { new Iec104Object(ioa, requestObject.InformationElements) });
        return new[] { Iec104SlaveResponse.I(confirmation) };
    }

    private static IReadOnlyList<Iec104SlaveResponse> Negative(
        Iec104AsduMessage request, Iec104Object requestObject, byte cause)
    {
        var rejection = Iec104Asdu.Build(
            request.TypeId, (byte)(cause | Iec104Types.NegativeBit), request.CommonAddress, sq: false,
            new[] { new Iec104Object(requestObject.InformationObjectAddress, requestObject.InformationElements) });
        return new[] { Iec104SlaveResponse.I(rejection) };
    }
}