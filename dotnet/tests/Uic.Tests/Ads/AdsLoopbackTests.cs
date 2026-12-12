using Uic.Codec.Ads;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Ads;
using Uic.Sim.Ads;

namespace Uic.Tests;

/// <summary>
/// ADS 主站 ↔ 内置从站回环。
///
/// 走真套接字、真驱动（<c>AdsFactory → AdsDaq → DaqSession</c>），而不是假字节流：
/// 只有真回环才能同时钉住 AMS/TCP 的 6 字节外层长度、32 字节 AMS 头的 target/source
/// 对调、InvokeId 回显，以及「符号名 → 句柄 → 值」这条真实往返路径。
///
/// 句柄失效（0x711）单独点名一条用例：真 PLC 在线变更后旧句柄不可用，若驱动不释放并
/// 重取，采集会一直拿 0x711，点位却可能被记成普通坏值而不是「自愈后恢复」。
/// </summary>
internal static class AdsLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("ads/loopback_reads_symbol_over_tcp", ReadsSymbolOverTcp));
        tests.Add(new TestCase("ads/loopback_writes_symbol_over_tcp", WritesSymbolOverTcp));
        tests.Add(new TestCase("ads/loopback_heals_after_symbol_version_invalid", HealsAfterSymbolVersionInvalid));
        tests.Add(new TestCase("ads/loopback_missing_symbol_is_bad_quality", MissingSymbolIsBadQuality));
        tests.Add(new TestCase("ads/loopback_times_out_when_server_drops", TimesOutWhenServerDrops));
    }

    private static Task ReadsSymbolOverTcp(TestContext t) => RunAsync(async () =>
    {
        var model = new AdsSlaveModel();
        model.SeedInt32("MAIN.Temp", 1234);
        await using var server = Start(model);

        await using var session = Open(server.Port);
        await session.ProbeAsync(t.Ct);

        var samples = await session.ReadAsync(new[] { Int32Point("temp", "MAIN.Temp") }, t.Ct);

        t.Equal(1, samples.Count, "one sample per point");
        t.Equal(QualityType.Normal, samples[0].Quality, "read quality");
        t.Equal(1234d, samples[0].Value!.AsNumber(), "PLC-native little-endian Int32 decodes via DCBA");
        t.Ok(model.RequestCount >= 3, $"probe + symhandle + read, got {model.RequestCount} requests");
        t.Equal(1, model.HandleCount, "the handle is cached, not re-acquired per read");
    });

    private static Task WritesSymbolOverTcp(TestContext t) => RunAsync(async () =>
    {
        var model = new AdsSlaveModel();
        model.SeedInt32("MAIN.Temp", 0);
        await using var server = Start(model);

        await using var session = Open(server.Port);
        var point = Int32Point("temp", "MAIN.Temp");

        var writes = await session.WriteAsync(
            new[] { new WriteCommand(point, DataValue.Number(DataType.Int, 7)) }, t.Ct);
        t.Ok(writes[0].Ok, "write reported success");

        var samples = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.Normal, samples[0].Quality, "read-back quality");
        t.Equal(7d, samples[0].Value!.AsNumber(), "value written and read back");
    });

    private static Task HealsAfterSymbolVersionInvalid(TestContext t) => RunAsync(async () =>
    {
        var model = new AdsSlaveModel();
        model.SeedInt32("MAIN.Temp", 55);
        await using var server = Start(model);

        await using var session = Open(server.Port);
        var point = Int32Point("temp", "MAIN.Temp");

        // 先读一次拿到句柄并存进驱动缓存。
        var first = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(55d, first[0].Value!.AsNumber(), "initial read");

        // 下一次读返回 0x711（PLC 在线变更）：驱动应释放旧句柄、重取、重读。
        model.InvalidateNextReads = 1;
        var healed = await session.ReadAsync(new[] { point }, t.Ct);

        t.Equal(QualityType.Normal, healed[0].Quality, "quality after self-heal");
        t.Equal(55d, healed[0].Value!.AsNumber(), "value after rebuilding the handle");
    });

    private static Task MissingSymbolIsBadQuality(TestContext t) => RunAsync(async () =>
    {
        var model = new AdsSlaveModel();
        await using var server = Start(model);

        await using var session = Open(server.Port);
        var samples = await session.ReadAsync(new[] { Int32Point("ghost", "MAIN.Ghost") }, t.Ct);

        t.Equal(QualityType.Exception, samples[0].Quality, "an unknown symbol is a bad point");
        t.Ok(samples[0].Value is null, "a failed read carries no value");
    });

    private static Task TimesOutWhenServerDrops(TestContext t) => RunAsync(async () =>
    {
        var model = new AdsSlaveModel();
        model.SeedInt32("MAIN.Temp", 1);
        await using var server = Start(model);

        await using var session = Open(server.Port, timeoutMs: 250);

        model.DropNextResponses = 1;
        var samples = await session.ReadAsync(new[] { Int32Point("temp", "MAIN.Temp") }, t.Ct);

        t.Equal(QualityType.Exception, samples[0].Quality,
            "a dropped response surfaces as an exception quality, not a stale value");
        t.Ok(samples[0].Value is null, "a timed-out read carries no value");
    });

    // ── 夹具 ────────────────────────────────────────────────────────────

    private static AdsSlaveServer Start(AdsSlaveModel model)
    {
        var server = new AdsSlaveServer(model);
        server.Start();
        return server;
    }

    private static DaqSession Open(int port, int timeoutMs = 700)
    {
        var channel = new Channel
        {
            Id = "ads-ch",
            Protocol = "ads",
            Transport = "tcp",
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(timeoutMs),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        };
        var device = new Device
        {
            Id = "ads-device",
            ChannelId = "ads-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(timeoutMs),
            Labels = new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["targetNetId"] = "127.0.0.1.1.1",
                ["targetPort"] = "851",
                ["sourceNetId"] = "127.0.0.1.2.2",
                ["sourcePort"] = "65534",
            },
            Points = new List<Point>(),
        };

        return new DaqSession(new AdsFactory().Create(device, channel), channel.Protocol);
    }

    private static PointRef Int32Point(string id, string symbol)
        => new(id, symbol, DataType.Int, DataFormat.DCBA, 2);

    private static Task RunAsync(Func<Task> body) => body();
}
