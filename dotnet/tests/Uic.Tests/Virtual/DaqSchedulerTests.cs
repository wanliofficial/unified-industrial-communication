using System.Diagnostics;
using Microsoft.Extensions.Logging.Abstractions;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Virtual;
using Uic.Engine;

namespace Uic.Tests;

/// <summary>
/// 调度器接入 <see cref="DaqRegistry"/>（子项目1a：只有 virtual 走新表）。
///
/// 这两条用例钉住过渡期最关键的一道缝：
/// 1. 引用预检要能同时认「旧驱动表」与「新工厂表」——只认一个会把已迁移的协议误报成未注册；
/// 2. 真正 Start 之后，新路径（IDaqFactory → DaqSession → DeviceActor）能采集出样本，
///    而不是「注册了却没人走」。仅测注册表返回非空是不够的，必须看到数据落到缓存。
/// </summary>
internal static class DaqSchedulerTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("daq/scheduler_check_references_accepts_daq_protocol", CheckReferencesAcceptsDaqProtocol));
        tests.Add(new TestCase("daq/scheduler_collects_from_daq_backed_device", CollectsFromDaqBackedDevice));
    }

    private static Task CheckReferencesAcceptsDaqProtocol(TestContext t)
    {
        var doc = Config("virtual");
        var drivers = new DriverRegistry(); // 旧表为空：virtual 只在 daq 表里

        var daqs = new DaqRegistry();
        daqs.Register(new VirtualFactory());

        t.Equal(0, Scheduler.CheckReferences(doc, drivers, daqs).Count,
            "daq 表能解析 virtual，预检不报未注册");
        t.Equal(1, Scheduler.CheckReferences(doc, drivers, null).Count,
            "旧表为空且没有 daq 表时，virtual 仍被判为未注册");
        return Task.CompletedTask;
    }

    private static async Task CollectsFromDaqBackedDevice(TestContext t)
    {
        var daqs = new DaqRegistry();
        daqs.Register(new VirtualFactory());

        var config = Config("virtual", mode: "const", baseline: "5");

        await using var scheduler = new Scheduler(
            new DriverRegistry(), // 旧表为空，强制走新路径
            new PointCache(),
            NullLoggerFactory.Instance,
            new SchedulerOptions { Tick = TimeSpan.FromMilliseconds(5) },
            daqs);

        scheduler.Start(config);

        var cache = scheduler.Cache;
        var clock = Stopwatch.StartNew();
        while (cache.Get("dev-0", "a") is null)
        {
            if (clock.ElapsedMilliseconds > 15_000)
                t.Fail($"no sample collected via the daq path in {clock.ElapsedMilliseconds} ms");
            await Task.Delay(10, t.Ct);
        }

        t.Equal(RuntimeState.Collecting, scheduler.Find("dev-0")!.State,
            "daq 后端设备进入采集态");
        t.Close(5, cache.Get("dev-0", "a")!.Value.AsNumber(), 1e-9,
            "虚拟 const 波形经 IDaq→DaqSession 采集回 baseline=5");
    }

    private static ConfigDocument Config(string protocol, string? mode = null, string? baseline = null)
    {
        var config = new ConfigDocument
        {
            Site = "daq-site",
            Northbound = new NorthboundOptions(),
            Channels =
            {
                new Channel
                {
                    Id = "ch",
                    Protocol = protocol,
                    Transport = "none",
                    MaxConcurrency = 1,
                    Timeout = TimeSpan.FromSeconds(1),
                    ConnectTimeout = TimeSpan.FromSeconds(5),
                },
            },
        };

        var labels = new Dictionary<string, string>(StringComparer.Ordinal);
        if (mode is not null) labels["mode"] = mode;
        if (baseline is not null) labels["baseline"] = baseline;

        config.Devices.Add(new Device
        {
            Id = "dev-0",
            ChannelId = "ch",
            Interval = TimeSpan.FromMilliseconds(50),
            Labels = labels,
            Points =
            {
                new Point
                {
                    Id = "a",
                    Address = Address.Register("holding", 0),
                    DataType = DataType.UInt16,
                },
            },
        });

        return config;
    }
}