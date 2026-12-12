using Uic.Codec.Iec104;
using Uic.Driver;
using Uic.Sim.Iec104;

namespace Uic.Tests;

/// <summary>
/// IEC 104 从站纯函数（<see cref="Iec104SlaveHandler"/>）：请求 APDU → 响应 APDU + 模型变更。
///
/// 不碰套接字：只钉住「收到什么请求、从站该回什么、内存状态怎么变」。TCP 分帧/序号/断开
/// 交给 <c>Iec104SlaveServer</c>；这样协议语义的用例不用起监听、不会因为端口被占而闪断。
/// </summary>
internal static class Iec104SlaveTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase(
            "iec104/slave_interrogation_returns_snapshot_and_end_marker", InterrogationReturnsSnapshot));
        tests.Add(new TestCase(
            "iec104/slave_single_command_applies_and_confirms", SingleCommandApplies));
        tests.Add(new TestCase(
            "iec104/slave_setpoint_applies_and_confirms", SetpointApplies));
        tests.Add(new TestCase(
            "iec104/slave_clock_sync_confirms", ClockSyncConfirms));
        tests.Add(new TestCase(
            "iec104/slave_unknown_ioa_rejects_with_cot_47", UnknownIoaRejects));
    }

    private static Task InterrogationReturnsSnapshot(TestContext t)
    {
        var model = new Iec104SlaveModel();
        model.SeedSinglePoint(1, on: true);
        model.SeedMeasuredFloat(2, 12.5f);
        var handler = new Iec104SlaveHandler(model);

        var responses = handler.Handle(
            new Iec104Apci.ApciFrame(Iec104Apci.Format.I, 0, 0, 0),
            Iec104Asdu.BuildInterrogation(1, ioa: 0, Iec104Constants.InterrogationStation));

        // 激活确认 + 2 个点位 + 1 个 S 帧结束标记。
        t.Equal(4, responses.Count, "confirmation + two points + end marker");

        var confirmation = Iec104Asdu.Parse(responses[0].Asdu!);
        t.Equal(Iec104Constants.TypeInterrogation, confirmation.TypeId, "first frame confirms the interrogation");
        t.Equal(Iec104Constants.CotActivationCon, confirmation.Cause, "activation confirmation COT=7");

        var firstPoint = Iec104Asdu.Parse(responses[1].Asdu!);
        t.Equal(Iec104Constants.CotInterrogatedByStation, firstPoint.Cause, "snapshot points use COT=20");
        t.Equal(1, firstPoint.Objects[0].InformationObjectAddress, "points are ordered by IOA");

        t.Equal(Iec104SlaveResponseKind.SFrame, responses[3].Kind, "the snapshot ends with an S-frame marker");
        return Task.CompletedTask;
    }

    private static Task SingleCommandApplies(TestContext t)
    {
        var model = new Iec104SlaveModel();
        model.SeedSinglePoint(1, on: false);
        var handler = new Iec104SlaveHandler(model);

        var responses = handler.Handle(
            new Iec104Apci.ApciFrame(Iec104Apci.Format.I, 0, 0, 0),
            Iec104Asdu.BuildSingleCommand(1, 1, on: true));

        var confirmation = Iec104Asdu.Parse(responses.Single().Asdu!);
        t.Equal(Iec104Constants.TypeSingleCommand, confirmation.TypeId, "the confirmation echoes the command type");
        t.Equal(Iec104Constants.CotActivationCon, confirmation.Cause, "activation confirmation COT=7");
        t.Equal(false, confirmation.Negative, "the confirmation is positive");
        t.Ok(model.TryGetSinglePoint(1, out var on) && on, "the command was applied to the process value");
        return Task.CompletedTask;
    }

    private static Task SetpointApplies(TestContext t)
    {
        var model = new Iec104SlaveModel();
        model.SeedMeasuredFloat(2, 0f);
        var handler = new Iec104SlaveHandler(model);

        var responses = handler.Handle(
            new Iec104Apci.ApciFrame(Iec104Apci.Format.I, 0, 0, 0),
            Iec104Asdu.BuildSetpointFloat(1, 2, 42.5f));

        var confirmation = Iec104Asdu.Parse(responses.Single().Asdu!);
        t.Equal(Iec104Constants.TypeSetpointFloat, confirmation.TypeId, "the confirmation echoes the setpoint type");
        t.Equal(Iec104Constants.CotActivationCon, confirmation.Cause, "activation confirmation COT=7");
        t.Ok(model.TryGetMeasuredFloat(2, out var value), "the setpoint was stored");
        t.Close(42.5, value, 1e-6, "the setpoint value round-trips through float32");
        return Task.CompletedTask;
    }

    private static Task ClockSyncConfirms(TestContext t)
    {
        var model = new Iec104SlaveModel();
        var handler = new Iec104SlaveHandler(model);

        var responses = handler.Handle(
            new Iec104Apci.ApciFrame(Iec104Apci.Format.I, 0, 0, 0),
            Iec104Asdu.BuildClockSync(1, ioa: 0, new byte[7]));

        var confirmation = Iec104Asdu.Parse(responses.Single().Asdu!);
        t.Equal(Iec104Constants.TypeClockSync, confirmation.TypeId, "the confirmation echoes the clock-sync type");
        t.Equal(Iec104Constants.CotActivationCon, confirmation.Cause, "clock sync is acknowledged");
        return Task.CompletedTask;
    }

    private static Task UnknownIoaRejects(TestContext t)
    {
        var model = new Iec104SlaveModel();
        var handler = new Iec104SlaveHandler(model);

        var responses = handler.Handle(
            new Iec104Apci.ApciFrame(Iec104Apci.Format.I, 0, 0, 0),
            Iec104Asdu.BuildSingleCommand(1, 999, on: true));

        var rejection = Iec104Asdu.Parse(responses.Single().Asdu!);
        t.Equal(Iec104Constants.CotUnknownObjectAddress, rejection.Cause, "unknown IOA maps to COT=47");
        t.Equal(true, rejection.Negative, "the rejection carries P/N=1");
        return Task.CompletedTask;
    }
}