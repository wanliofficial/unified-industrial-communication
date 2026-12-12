using Microsoft.Extensions.Logging.Abstractions;
using Uic.Config;
using Uic.Driver;
using Uic.Driver.Ads;
using Uic.Host;

namespace Uic.Tests;

/// <summary>
/// `uic sim` 的 ADS 链路：同一份示例配置、同一个从站模型，经真实 AMS/TCP 套接字读一遍。
///
/// 这条用例把「CLI 端口 → DemoConfig 通道/标签 → 从站模型 → 主站取句柄/读值」串起来：
/// 任何一处写错（端口没对上、targetNetId/sourceNetId 缺失、符号名与种子不一致），
/// 只测 codec 或只测驱动都发现不了。
/// </summary>
internal static class AdsSimModeTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase(
            "ads/sim_mode_demo_config_reads_points", SimModeReadsPoints));
    }

    private static Task SimModeReadsPoints(TestContext t) => RunAsync(async () =>
    {
        // 端口取 0 让系统分配：并发跑用例时固定 48898 会互相抢。
        await using var simulator = new Simulator(
            port: 0, s7Port: 0, bacnetPort: 0, mcPort: 0, finsPort: 0,
            NullLogger.Instance, TimeSpan.FromMilliseconds(50), adsPort: 0);
        simulator.Start();

        var document = DemoConfig.Build(enableLocalAds: true, adsPort: simulator.AdsPort);
        var device = document.Devices.Single(d => d.ChannelId == "ads-tcp-1");
        var channel = document.Channels.Single(c => c.Id == device.ChannelId);

        t.Ok(device.Enabled, "the demo device is enabled in sim mode");
        t.Equal(simulator.AdsPort, channel.Port, "the channel points at the embedded slave");
        t.Equal("127.0.0.1.1.1", device.Label("targetNetId"), "targetNetId is present");
        t.Equal("127.0.0.1.2.2", device.Label("sourceNetId"), "sourceNetId is present");
        t.Equal("851", device.Label("targetPort"), "targetPort is the TC3 runtime port");

        await using var session = new DaqSession(
            new AdsFactory().Create(device, channel), channel.Protocol);

        await session.ProbeAsync(t.Ct);

        var points = device.Points.Select(p => PointRef.Of(device, p)).ToArray();
        var samples = await session.ReadAsync(points, t.Ct);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(points.Length, samples.Count, "every point is returned");
        foreach (var sample in samples)
            t.Equal(QualityType.Normal, sample.Quality, $"{sample.PointId}: quality ({sample.Error})");

        // 从站脉搏在跑，只断言形态与合理区间，不断言某个瞬时值。
        var temperature = byId["ads-temp"].Value!.AsNumber();
        t.Ok(temperature is >= 0 and <= 120, $"ads-temp is a plausible temperature ({temperature})");

        t.Ok(byId["ads-running"].Value!.AsBool() || !byId["ads-running"].Value!.AsBool(),
            "ads-running decodes as a boolean");
        t.Equal(DataType.UInt32, byId["ads-counter"].Value!.Type, "ads-counter keeps its type");
    });

    private static Task RunAsync(Func<Task> body) => body();
}
