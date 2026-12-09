using Uic.Domain;
using Uic.Driver.EipCip;

namespace Uic.Tests;

/// <summary>
/// EtherNet/IP CIP 运行时配置（<see cref="EipCipBasics"/>）的构造契约。
///
/// 这一层最容易出的不是协议错，而是「缺省值没回落」：通道没写端口时若 Port 停在 0，
/// 工厂会去连 0 号端口，现场现象是「配置看着没问题，就是连不上」。故把端口回落、
/// UDP 缺省、方言标签回落到 <c>auto</c> 钉成用例。
/// </summary>
internal static class EipDriverTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("eip/basics_defaults", BasicsDefaults));
        tests.Add(new TestCase("eip/basics_dialect_label", BasicsDialectLabel));
    }

    private static Device Device(string id, Dictionary<string, string>? labels = null) => new()
    {
        Id = id,
        ChannelId = "eip-ch",
        Labels = labels ?? new Dictionary<string, string>(StringComparer.Ordinal),
    };

    private static Channel Channel(int port = 0) => new()
    {
        Id = "eip-ch",
        Protocol = "ethernet-ip-cip",
        Transport = "tcp",
        Host = "127.0.0.1",
        Port = port,
        ConnectTimeout = TimeSpan.FromMilliseconds(500),
    };

    private static Task BasicsDefaults(TestContext t)
    {
        var basics = EipCipBasics.From(Device("plc-1"), Channel());

        t.Equal("plc-1", basics.DeviceId, "DeviceId is carried into the singleton key (per-device session)");
        t.Equal(44818, basics.Port, "channel.port 0 falls back to the standard 44818");
        t.Equal(2222, basics.UdpPort, "udpPort defaults to 2222");
        t.Equal("auto", basics.Dialect, "dialect defaults to auto (shape-based selection)");
        t.Equal("tcp", basics.ToChannel().Transport, "the session channel is TCP");
        t.Equal("udp", basics.ToUdpChannel().Transport, "the UCMM channel is UDP");
        t.Equal(2222, basics.ToUdpChannel().Port, "the UCMM channel targets the UDP port");

        return Task.CompletedTask;
    }

    private static Task BasicsDialectLabel(TestContext t)
    {
        var file = EipCipBasics.From(Device("plc-2", new(StringComparer.Ordinal) { ["dialect"] = "file" }), Channel());
        t.Equal("file", file.Dialect, "labels.dialect=file is honored");

        var symbolic = EipCipBasics.From(Device("plc-3", new(StringComparer.Ordinal) { ["dialect"] = "Symbolic" }), Channel());
        t.Equal("symbolic", symbolic.Dialect, "dialect is normalized to lower case");

        var udpPort = EipCipBasics.From(Device("plc-4", new(StringComparer.Ordinal) { ["udpPort"] = "2223" }), Channel());
        t.Equal(2223, udpPort.UdpPort, "labels.udpPort overrides the UDP port");

        var ex = t.Throws<Uic.Driver.DriverException>(
            () => EipCipBasics.From(Device("plc-5", new(StringComparer.Ordinal) { ["dialect"] = "controllogix" }), Channel()),
            "an unknown dialect label is rejected rather than guessed");
        t.Equal(Uic.Driver.ErrorKind.Unsupported, ex.Kind, "a bad dialect label is an unsupported-config error");

        return Task.CompletedTask;
    }
}