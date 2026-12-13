using Microsoft.Extensions.Logging.Abstractions;
using Uic.Codec.Mitsubishi;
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
        tests.Add(new TestCase("mc/sim_mode_ascii_port_shares_the_same_memory", SimModeAsciiSharesMemory));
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

    private static Task SimModeAsciiSharesMemory(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 两个端口、同一份软元件内存：ASCII 不是「另一台 PLC」，只是同一台 CPU 的另一种说法。
            // 用例同时钉住两件事：sim 真的起了 ASCII 口、两个驱动实例看到的是同一份 D/M 区。
            await using var simulator = new Simulator(
                port: 0, s7Port: 0, bacnetPort: 0, mcPort: 0, finsPort: 0,
                NullLogger.Instance, TimeSpan.FromMilliseconds(50), mcAsciiPort: 0);
            simulator.Start();

            t.Ok(simulator.McAsciiPort > 0 && simulator.McAsciiPort != simulator.McPort,
                $"the ASCII slave binds its own port ({simulator.McAsciiPort} vs {simulator.McPort})");

            var asciiChannel = Channel("mc-ascii-ch", "mitsubishi-mc-3e-ascii", simulator.McAsciiPort);
            var binaryChannel = Channel("mc-binary-ch", "mitsubishi-mc-3e", simulator.McPort);
            var asciiDevice = Device("mc-ascii-1", asciiChannel.Id);
            var binaryDevice = Device("mc-binary-1", binaryChannel.Id);

            var factory = new MitsubishiFactory(McEncoding.Ascii);
            t.Equal("mitsubishi-mc-3e-ascii", factory.Protocol, "the factory names the ASCII protocol");

            await using var asciiConn = new DaqSession(factory.Create(asciiDevice, asciiChannel), asciiChannel.Protocol);
            await using var binaryConn =
                new DaqSession(new MitsubishiFactory(McEncoding.Binary).Create(binaryDevice, binaryChannel),
                    binaryChannel.Protocol);

            await asciiConn.ProbeAsync(t.Ct);

            var asciiRefs = asciiDevice.Points.Select(p => PointRef.Of(asciiDevice, p)).ToArray();
            var samples = await asciiConn.ReadAsync(asciiRefs, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(asciiDevice.Points.Count, samples.Count, "one sample per point over ASCII");
            foreach (var point in asciiDevice.Points)
                t.Equal(QualityType.Normal, byId[point.Id].Quality,
                    $"{point.Id} quality over ASCII ({byId[point.Id].Error})");

            // 值与二进制演示用例同一区间：ASCII 只换表示，不换语义。
            var temp = byId["mc-temp"].Value!.AsNumber();
            t.Ok(temp >= 25.5 && temp <= 85.5, $"temperature stays in its seeded sine band (got {temp})");
            t.Ok(byId["mc-running"].Value!.Bool is not null, "M:0 decodes to a boolean over ASCII");

            // 写走 ASCII，经二进制通道读回：两端口共享同一个 McSlaveModel。
            var asciiSetpoint = asciiDevice.Points.Single(p => p.Id == "mc-setpoint");
            var writes = await asciiConn.WriteAsync(
                new[] { new WriteCommand(PointRef.Of(asciiDevice, asciiSetpoint),
                    DataValue.Number(DataType.UInt16, 4242)) }, t.Ct);
            t.Ok(writes[0].Ok, $"ASCII write accepted ({writes[0].Error})");

            var binarySetpoint = binaryDevice.Points.Single(p => p.Id == "mc-setpoint");
            var back = await binaryConn.ReadAsync(
                new[] { PointRef.Of(binaryDevice, binarySetpoint) }, t.Ct);
            t.Equal(QualityType.Normal, back[0].Quality, $"binary read of the ASCII write ({back[0].Error})");
            t.Equal(4242d, back[0].Value!.AsNumber(), "both ports see the same D register");
        });
    }

    private static Channel Channel(string id, string protocol, int port) => new()
    {
        Id = id,
        Protocol = protocol,
        Transport = "tcp",
        Host = "127.0.0.1",
        Port = port,
        Timeout = TimeSpan.FromSeconds(2),
        ConnectTimeout = TimeSpan.FromSeconds(2),
        MaxConcurrency = 1,
    };

    private static Device Device(string id, string channelId) => new()
    {
        Id = id,
        ChannelId = channelId,
        Interval = TimeSpan.FromMilliseconds(200),
        Timeout = TimeSpan.FromMilliseconds(600),
        Points = new List<Point>
        {
            new()
            {
                Id = "mc-temp",
                AddressName = "D:0",
                DataType = DataType.Float,
                ByteOrder = DataFormat.CDAB,
            },
            new()
            {
                Id = "mc-running",
                AddressName = "M:0",
                DataType = DataType.Bool,
            },
            new()
            {
                Id = "mc-setpoint",
                AddressName = "D:10",
                DataType = DataType.UInt16,
            },
        },
    };

    /// <summary>
    /// 用例运行器把同步异常包成失败：MC 的整套驱动都是异步的，
    /// 忘了 await 的断言会「静默通过」，这里统一收口。
    /// </summary>
    private static Task RunAsync(Func<Task> body) => body();
}