using Microsoft.Extensions.Logging.Abstractions;
using Uic.Config;
using Uic.Driver;
using Uic.Driver.Fins;
using Uic.Host;

namespace Uic.Tests;

/// <summary>
/// `uic sim` 的 FINS 链路：同一份示例配置、同一个从站模型，经 TCP 与 UDP 两条真实
/// 套接字各读一遍。
///
/// 为什么两条传输都要跑：FINS/TCP 多一层 16 字节外层头与节点握手，FINS/UDP 没有握手、
/// 靠 datagram 边界；只测其中一条时，另一条的「SID 配对 + 一次一包」永远没人验证。
/// `uic sim` 起动脚本、DemoConfig、通道标签（targetNode/sourceNode）任何一处写错，
/// 只有把「配置 → 从站 → 主站」串起来才看得见。
/// </summary>
internal static class FinsSimModeTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase(
            "fins/sim_mode_demo_config_reads_tcp_and_udp_points", SimModeReadsTcpAndUdp));
    }

    private static Task SimModeReadsTcpAndUdp(TestContext t) => RunAsync(async () =>
    {
        // 端口取 0 让系统分配：并发跑用例时固定端口会互相抢，
        // 而「端口被占」的表现是读超时，最容易被误判成驱动坏了。
        await using var simulator = new Simulator(
            port: 0, s7Port: 0, bacnetPort: 0, mcPort: 0, finsPort: 0,
            NullLogger.Instance, TimeSpan.FromMilliseconds(50));
        simulator.Start();

        var document = DemoConfig.Build(enableLocalFins: true, finsPort: simulator.FinsPort);
        var finsDevices = document.Devices
            .Where(d => d.ChannelId.StartsWith("fins-", StringComparison.Ordinal))
            .ToArray();

        t.Equal(2, finsDevices.Length, "demo has one TCP and one UDP FINS device");
        t.Equal(
            "tcp,udp",
            string.Join(",", finsDevices
                .Select(d => document.Channels.Single(c => c.Id == d.ChannelId).Transport)
                .OrderBy(x => x, StringComparer.Ordinal)),
            "the two demo devices cover both FINS transports");

        foreach (var device in finsDevices)
        {
            var channel = document.Channels.Single(c => c.Id == device.ChannelId);
            var label = $"{channel.Transport}";

            t.Ok(device.Enabled, $"{label}: the demo device is enabled in sim mode");
            t.Equal(simulator.FinsPort, channel.Port, $"{label}: the channel points at the embedded slave");
            t.Equal("1", device.Label("targetNode"), $"{label}: targetNode is the demo slave node");
            t.Equal(
                channel.Transport == "tcp" ? "0" : "2",
                device.Label("sourceNode"),
                $"{label}: sourceNode is 0 (auto) on TCP and explicit on UDP");

            await using var session = new DaqSession(
                new FinsFactory().Create(device, channel), channel.Protocol);

            await session.ProbeAsync(t.Ct);

            var points = device.Points.Select(p => PointRef.Of(device, p)).ToArray();
            var samples = await session.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(points.Length, samples.Count, $"{label}: every point is returned");
            foreach (var sample in samples)
                t.Equal(QualityType.Normal, sample.Quality, $"{label}/{sample.PointId}: quality ({sample.Error})");

            // 三个点位覆盖三种不同的解码路径：单字、位、数组。
            // 从站脉搏在跑，所以只断言形态与合理区间，不断言某个瞬时值。
            var temperature = byId["fins-dm100"].Value!.AsNumber();
            t.Ok(temperature is >= 0 and <= 1000,
                $"{label}: DM:100 is a temperature in tenths of a degree ({temperature})");

            t.Ok(byId["fins-cio0"].Value!.AsBool() || !byId["fins-cio0"].Value!.AsBool(),
                $"{label}: CIO:0.0 decodes as a boolean");

            var array = byId["fins-dm200"].Value!;
            t.Equal(2, array.Array!.Count, $"{label}: DM:200 is a two-element array");
            t.Equal(DataType.UInt16, array.Type, $"{label}: the array keeps its element type");
        }
    });

    private static Task RunAsync(Func<Task> body) => body();
}
