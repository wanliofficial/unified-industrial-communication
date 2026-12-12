using Uic.Codec.Ads;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Ads;

namespace Uic.Tests;

/// <summary>
/// <see cref="AdsBasics"/> 的构造口径：端口默认、两侧 NetId 推导、源端口不落 runtime 端口、
/// 以及必填 targetNetId 的拒绝。配置期错误应在此处暴露，而不是连上后表现为「每个点位超时」。
/// </summary>
internal static class AdsBasicsTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("ads/basics_parses_channel_labels", ParsesChannelLabels));
        tests.Add(new TestCase("ads/basics_defaults_source_port_and_netid", DefaultsSourcePortAndNetId));
        tests.Add(new TestCase("ads/basics_requires_target_netid", RequiresTargetNetId));
    }

    private static Task ParsesChannelLabels(TestContext t)
    {
        var b = AdsBasics.From(
            Device("plc", new()
            {
                ["targetNetId"] = "172.16.17.10.1.1",
                ["targetPort"] = "852",
                ["sourceNetId"] = "172.16.17.10.2.2",
                ["sourcePort"] = "40000",
            }),
            Channel(port: 48898));

        t.Equal("plc", b.DeviceId, "device id is the singleton key");
        t.Equal(48898, b.Port, "channel port");
        t.Equal("172.16.17.10.1.1", AdsNetId.ToString(b.TargetNetId), "target netid");
        t.Equal((ushort)852, b.TargetPort, "target port");
        t.Equal("172.16.17.10.2.2", AdsNetId.ToString(b.SourceNetId), "source netid");
        t.Equal((ushort)40000, b.SourcePort, "source port explicit");
        t.Equal(TimeSpan.FromSeconds(3), b.Timeout, "channel timeout carried");
        t.Equal(TimeSpan.FromSeconds(5), b.ConnectTimeout, "channel connect timeout carried");
        return Task.CompletedTask;
    }

    private static Task DefaultsSourcePortAndNetId(TestContext t)
    {
        var b = AdsBasics.From(
            Device("plc", new() { ["targetNetId"] = "172.16.17.10.1.1" }),
            Channel(port: 0));

        t.Equal(48898, b.Port, "channel port 0 falls back to 48898");
        t.Equal((ushort)851, b.TargetPort, "target port defaults to 851");
        t.Equal("172.16.17.10.1.1", AdsNetId.ToString(b.SourceNetId), "source netid derived from host");
        t.Equal((ushort)65534, b.SourcePort, "source port defaults to 65534");
        t.Ok(b.SourcePort != 851 && b.SourcePort != 852 && b.SourcePort != 0, "source port avoids runtime ports");
        return Task.CompletedTask;
    }

    private static Task RequiresTargetNetId(TestContext t)
    {
        var missing = t.Throws<DriverException>(
            () => AdsBasics.From(Device("plc"), Channel()), "targetNetId is required");
        t.Equal(ErrorKind.Unsupported, missing.Kind, "missing targetNetId is unsupported config");
        t.Contains(missing.Message, "targetNetId", "the message names targetNetId");

        var missingHost = t.Throws<DriverException>(
            () => AdsBasics.From(
                Device("plc", new() { ["targetNetId"] = "172.16.17.10.1.1" }),
                Channel(host: "")),
            "host is required");
        t.Equal(ErrorKind.Unsupported, missingHost.Kind, "missing host is unsupported config");

        var runtimePort = t.Throws<DriverException>(
            () => AdsBasics.From(
                Device("plc", new() { ["targetNetId"] = "172.16.17.10.1.1", ["sourcePort"] = "851" }),
                Channel()),
            "source port must not be 851");
        t.Equal(ErrorKind.Unsupported, runtimePort.Kind, "runtime source port rejected");
        t.Contains(runtimePort.Message, "sourcePort", "the message names sourcePort");

        var badNetId = t.Throws<DriverException>(
            () => AdsBasics.From(
                Device("plc", new() { ["targetNetId"] = "172.16.17.10.1" }), Channel()),
            "netid with 5 octets rejected");
        t.Equal(ErrorKind.Address, badNetId.Kind, "bad netid is an address error");
        return Task.CompletedTask;
    }

    private static Device Device(string id, Dictionary<string, string>? labels = null) => new()
    {
        Id = id,
        ChannelId = "ads-1",
        Labels = labels is null ? new(StringComparer.Ordinal) : new(labels, StringComparer.Ordinal),
    };

    private static Channel Channel(int port = 0, string host = "172.16.17.10") => new()
    {
        Id = "ads-1",
        Protocol = "ads",
        Transport = "tcp",
        Host = host,
        Port = port,
        Timeout = TimeSpan.FromSeconds(3),
        ConnectTimeout = TimeSpan.FromSeconds(5),
    };
}