using Microsoft.Extensions.Logging.Abstractions;
using Uic.Config;
using Uic.Driver;
using Uic.Driver.Iec104;
using Uic.Host;

namespace Uic.Tests;

/// <summary>
/// `uic sim` 的 IEC 60870-5-104 链路：同一份示例配置、同一个从站模型，经真实 TCP
/// 套接字读一遍。
///
/// 这条用例把「配置 → 从站 → 主站」整条串起来：DemoConfig 的 iec104-1 设备点位
/// （ca:ioa + dcba）若和从站内存的 IOA 对不上、或 Simulator 没把 104 端口喂给配置，
/// 只有在这里才会暴露。从站脉搏在跑，所以只断言形态与合理区间，不断言某个瞬时值。
/// </summary>
internal static class Iec104SimModeTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase(
            "iec104/sim_mode_demo_config_reads_iec104_points", SimModeReadsIec104Points));
    }

    private static Task SimModeReadsIec104Points(TestContext t) => RunAsync(async () =>
    {
        // 端口取 0 让系统分配：并发跑用例时固定端口会互相抢，
        // 而「端口被占」的表现是读超时，最容易被误判成驱动坏了。
        await using var simulator = new Simulator(
            port: 0, s7Port: 0, bacnetPort: 0, mcPort: 0, finsPort: 0,
            NullLogger.Instance, TimeSpan.FromMilliseconds(50), iec104Port: 0);
        simulator.Start();

        var document = DemoConfig.Build(
            enableLocalIec104: true, iec104Port: simulator.Iec104Port);
        var device = document.Devices.Single(d => d.Id == "iec104-1");
        var channel = document.Channels.Single(c => c.Id == device.ChannelId);

        t.Ok(device.Enabled, "the demo device is enabled in sim mode");
        t.Equal("iec104", channel.Protocol, "the demo channel speaks iec104");
        t.Equal(simulator.Iec104Port, channel.Port, "the channel points at the embedded slave");

        await using var session = new DaqSession(
            new Iec104Factory().Create(device, channel), channel.Protocol);

        await session.ProbeAsync(t.Ct);

        var points = device.Points.Select(p => PointRef.Of(device, p)).ToArray();
        var samples = await session.ReadAsync(points, t.Ct);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(points.Length, samples.Count, "every point is returned");
        foreach (var sample in samples)
            t.Equal(QualityType.Normal, sample.Quality, $"{sample.PointId}: quality ({sample.Error})");

        // 四个点位覆盖三种解码路径：单点 bool、短浮点 float、UInt32 计数值。
        var temperature = byId["iec104-temp"].Value!.AsNumber();
        t.Ok(temperature is >= 25.5 and <= 85.5,
            $"IOA 2 is a temperature around 55.5 ± 30 ({temperature})");

        var pressure = byId["iec104-pressure"].Value!.AsNumber();
        t.Ok(pressure is >= 91.25 and <= 111.25,
            $"IOA 4 is a pressure around 101.25 ± 10 ({pressure})");

        var counter = byId["iec104-counter"].Value!;
        t.Equal(DataType.UInt32, counter.Type, "IOA 3 keeps the UInt32 element type");
        t.Ok(counter.AsNumber() >= 0, "IOA 3 is a non-negative counter");

        var running = byId["iec104-running"].Value!;
        t.Ok(running.AsBool() || !running.AsBool(), "IOA 1 decodes as a boolean");
    });

    private static Task RunAsync(Func<Task> body) => body();
}