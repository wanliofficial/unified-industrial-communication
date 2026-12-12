using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Iec104;
using Uic.Sim.Iec104;

namespace Uic.Tests;

/// <summary>
/// IEC 104 主站 ↔ 内置从站回环。
///
/// 走真套接字、真驱动（<c>Iec104Factory → Iec104Daq → DaqSession</c>）：只有真回环才能钉住
/// 「APDU 直接承载于 TCP 字节流、由 0x68 + 长度自定界」这件事——没有 TPKT、没有 COTP、
/// 也没有连接请求/确认握手。TCP 建链后第一件事就是 STARTDT act，从站必须回 STARTDT con，
/// 驱动才算把数据传输启动起来。
///
/// 本任务只覆盖连接生命周期：建链 + STARTDT + 总召唤探活 + 断线重连。快照的逐点解码
/// （把 (CA,IOA) 还原成 RawSample）在下一任务实现，这里只断言「探活确实走了一次总召唤、
/// 且驱动读完了从站发回的每一个 I 帧」——后者用回给从站的 S 帧 N(R) 钉死：S 帧的 N(R)
/// 是驱动**已读到**的 I 帧数，漏读一个就对不上。
/// </summary>
internal static class Iec104LoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("iec104/driver_connects_and_starts_transfer", ConnectsAndStartsTransfer));
        tests.Add(new TestCase("iec104/driver_probe_reads_snapshot", ProbeReadsSnapshot));
        tests.Add(new TestCase("iec104/driver_reconnects_after_close", ReconnectsAfterClose));
    }

    private static Task ConnectsAndStartsTransfer(TestContext t) => RunAsync(async () =>
    {
        var model = new Iec104SlaveModel();
        model.SeedSinglePoint(1, on: true);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        await session.ProbeAsync(t.Ct);

        t.Equal(1, model.StartDtCount, "the driver sent STARTDT act exactly once");
        t.Equal(1, server.ConnectionCount, "the probe opened exactly one TCP connection");

        var status = await daq.GetStatusAsync(t.Ct);
        t.Ok(status.Status, "the daq reports connected after the probe");
    });

    private static Task ProbeReadsSnapshot(TestContext t) => RunAsync(async () =>
    {
        var model = new Iec104SlaveModel();
        model.SeedSinglePoint(1, on: true);
        model.SeedMeasuredNormalized(2, 1234);
        model.SeedMeasuredFloat(3, 12.5f);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        await session.ProbeAsync(t.Ct);

        t.Equal(1, model.InterrogationCount, "the probe issued one station interrogation (C_IC_NA_1)");

        // 从站发出 1 条激活确认 + 3 条快照点位 = 4 个 I 帧；驱动必须全部读到再回 S 帧，
        // 它的 N(R) 才会等于 4。读一个就停（把激活确认当成快照结束）这里会得到 1。
        t.Equal(4, model.SentIFrameCount, "the slave emitted the confirmation plus every snapshot point");
        t.Equal(model.SentIFrameCount, model.LastAckReceiveSequence,
            "the driver acknowledged every I-frame it drained, so the snapshot was read to the S-frame marker");
    });

    private static Task ReconnectsAfterClose(TestContext t) => RunAsync(async () =>
    {
        // 从站回完一条响应就断开：对端关闭后第一次写通常仍成功（进了内核缓冲），
        // 真正失败在读。驱动必须在读到断开时重建链路并重做 STARTDT。
        var model = new Iec104SlaveModel { CloseAfterNextResponse = true };
        model.SeedSinglePoint(1, on: true);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        await session.ProbeAsync(t.Ct);

        t.Equal(2, server.ConnectionCount, "the driver reconnected after the peer closed");
        t.Equal(2, model.StartDtCount, "the reconnected session redid STARTDT");
        t.Equal(1, model.InterrogationCount, "the failure happened before the interrogation was served");

        var status = await daq.GetStatusAsync(t.Ct);
        t.Ok(status.Status, "the reconnected daq is connected");
    });

    private static (Channel Channel, Device Device) Setup(int port) => (
        new Channel
        {
            Id = "iec104-ch",
            Protocol = "iec104",
            Transport = "tcp",
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(700),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = "iec104-device",
            ChannelId = "iec104-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(600),
            Labels = new Dictionary<string, string>(StringComparer.Ordinal),
            Points = new List<Point>(),
        });

    private static Task RunAsync(Func<Task> body) => body();
}
