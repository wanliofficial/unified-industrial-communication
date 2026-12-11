using Microsoft.Extensions.Logging.Abstractions;
using Uic.Config;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;
using Uic.Host;

namespace Uic.Tests;

/// <summary>
/// `uic sim` 的 MC 3E 链路：拿 <see cref="DemoConfig"/> 给出的开箱配置，
/// 起真正的 <see cref="Simulator"/> 从站，再用真正的主站驱动读一遍。
///
/// 为什么不只测编解码与驱动：这两层各自绿灯、`sim` 模式却一读就红，是这类改动最常见的坏法——
/// 端口传错、软元件种子高低字颠倒、点位 ByteOrder 漏了 CDAB。只有把「配置 → 从站 → 主站」
/// 串起来跑一次，才能证明文档里「一条命令就能看到完整链路」这句话是真的。
/// </summary>
internal static class McSimModeTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mc/sim_mode_demo_config_reads_every_point", SimModeReadsEveryPoint));
    }

    private static Task SimModeReadsEveryPoint(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 端口取 0：让系统分配。并发跑用例时固定 15000 会互相抢，
            // 而「端口被占」的表现是读超时，最容易被误判成驱动坏了。
            await using var simulator = new Simulator(
                port: 0, s7Port: 0, bacnetPort: 0, mcPort: 0, finsPort: 0,
                NullLogger.Instance, TimeSpan.FromMilliseconds(50));
            simulator.Start();

            // DemoConfig 的 MC 通道必须落在从站真正监听的端口上：
            // 端口对不上就是超时，而不是「配置看起来没问题」。
            var document = DemoConfig.Build(
                enableLocalMc: true, mcPort: simulator.McPort);

            var channel = document.Channels.Single(c => c.Protocol == "mitsubishi-mc-3e");
            var device = document.Devices.Single(d => d.ChannelId == channel.Id);

            t.Equal("tcp", channel.Transport, "MC 3E is carried over TCP");
            t.Equal(simulator.McPort, channel.Port, "the channel points at the embedded slave");
            t.Ok(device.Enabled, "the demo MC device is enabled in sim mode");
            t.Equal(4, device.Points.Count, $"the demo device exposes its points ({device.Points.Count})");

            await using var conn =
                new DaqSession(new MitsubishiFactory().Create(device, channel), channel.Protocol);

            // 探活先过：站参数与分帧都必须能打通整条读路径。
            await conn.ProbeAsync(t.Ct);

            var refs = device.Points.Select(p => PointRef.Of(device, p)).ToArray();

            var samples = await conn.ReadAsync(refs, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(device.Points.Count, samples.Count, "one sample per demo point");

            foreach (var point in device.Points)
                t.Equal(QualityType.Normal, byId[point.Id].Quality,
                    $"{point.Id} quality ({byId[point.Id].Error})");

            // 值必须来自从站种下的那份脉搏，而不是「读到了 0 也算 good」。
            // 温度与压力是正弦，用绝对区间钉住：Close() 是相对误差，
            // 给 30 会放大成 ±1665，抓不住字节序/高低字颠倒这类「值是错的但仍是 Normal」的坏法。
            var temp = byId["mc-temp"].Value!.AsNumber();
            t.Ok(temp >= 25.5 && temp <= 85.5,
                $"temperature stays in its seeded sine band (got {temp})");

            var pressure = byId["mc-pressure"].Value!.AsNumber();
            t.Ok(pressure >= 91.25 && pressure <= 111.25,
                $"pressure stays in its seeded sine band (got {pressure})");

            // 计数是「从起表到现在的十分之一秒」，正常应是几十以内；
            // 高低字颠倒会把它放大成 16 位左移后的天文数字。
            var counter = byId["mc-counter"].Value!.AsNumber();
            t.Ok(counter >= 0 && counter <= 600, $"counter is the elapsed-time counter (got {counter})");

            var boolValue = byId["mc-running"].Value!.Bool;
            t.Ok(boolValue is not null, "the M:0 bit decodes to a boolean");
        });
    }

    /// <summary>
    /// 用例运行器把同步异常包成失败：MC 的整套驱动都是异步的，
    /// 忘了 await 的断言会「静默通过」，这里统一收口。
    /// </summary>
    private static Task RunAsync(Func<Task> body) => body();
}