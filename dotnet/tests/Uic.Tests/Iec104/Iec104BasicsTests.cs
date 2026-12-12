using Uic.Codec.Iec104;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Iec104;

namespace Uic.Tests;

/// <summary>
/// <see cref="Iec104Basics"/> 与工厂注册的构造口径。
///
/// IEC 104 只走 TCP：端口 0 回落 2404，transport 必须 tcp，Host 必填，端口越界在构造期拒绝。
/// 工厂测试走真实 <c>Program.CreateDaqs()</c>，确保生产 registry 真的注册了 iec104——
/// 只在测试里 new 一个工厂会漏掉「测试全绿、启动后找不到协议」的沟。
/// </summary>
internal static class Iec104BasicsTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("iec104/basics_defaults_and_channel", DefaultsAndChannel));
        tests.Add(new TestCase("iec104/basics_rejects_invalid_transport_and_port", RejectsInvalidTransportAndPort));
        tests.Add(new TestCase("iec104/factory_is_registered_in_host", FactoryIsRegisteredInHost));
    }

    private static Task DefaultsAndChannel(TestContext t)
    {
        var basics = Iec104Basics.From(
            Device("rtu"), Channel("tcp", port: 0, host: "127.0.0.1"));
        t.Equal("rtu", basics.DeviceId, "device id is the singleton key");
        t.Equal("127.0.0.1", basics.Host, "host carried from the channel");
        t.Equal(Iec104Constants.DefaultPort, basics.Port, "port 0 falls back to 2404");
        t.Equal(TimeSpan.FromSeconds(1), basics.Timeout, "channel timeout carried");
        t.Equal(TimeSpan.FromSeconds(5), basics.ConnectTimeout, "channel connect timeout carried");

        var explicitPort = Iec104Basics.From(
            Device("rtu"), Channel("tcp", port: 2405, host: "10.0.0.5"));
        t.Equal(2405, explicitPort.Port, "explicit channel port wins");

        var channel = explicitPort.ToChannel();
        t.Equal("iec104", channel.Protocol, "channel protocol");
        t.Equal("tcp", channel.Transport, "channel transport");
        t.Equal("10.0.0.5", channel.Host, "channel host");
        t.Equal(2405, channel.Port, "channel port");
        t.Equal(TimeSpan.FromSeconds(1), channel.Timeout, "channel timeout");
        t.Equal(TimeSpan.FromSeconds(5), channel.ConnectTimeout, "channel connect timeout");
        return Task.CompletedTask;
    }

    private static Task RejectsInvalidTransportAndPort(TestContext t)
    {
        foreach (var transport in new[] { "udp", "serial", "" })
        {
            var ex = t.Throws<DriverException>(
                () => Iec104Basics.From(Device("rtu"), Channel(transport, port: 2404, host: "127.0.0.1")),
                $"transport '{transport}' must be rejected");
            t.Equal(ErrorKind.Unsupported, ex.Kind, "non-TCP transport is unsupported config");
            t.Contains(ex.Message, "transport", "the message names transport");
        }

        var badPort = t.Throws<DriverException>(
            () => Iec104Basics.From(Device("rtu"), Channel("tcp", port: 65536, host: "127.0.0.1")),
            "port above 65535 is rejected");
        t.Equal(ErrorKind.Unsupported, badPort.Kind, "bad port is unsupported config");

        var missingHost = t.Throws<DriverException>(
            () => Iec104Basics.From(Device("rtu"), Channel("tcp", port: 2404, host: "")),
            "missing host is rejected");
        t.Equal(ErrorKind.Unsupported, missingHost.Kind, "missing host is unsupported config");
        return Task.CompletedTask;
    }

    private static Task FactoryIsRegisteredInHost(TestContext t)
    {
        var daqs = Uic.Host.Program.CreateDaqs();
        t.Ok(daqs.TryGet("iec104", out var factory), "the host registers the iec104 protocol");
        t.Equal("iec104", factory.Protocol, "factory protocol name");
        return Task.CompletedTask;
    }

    private static Device Device(string id) => new()
    {
        Id = id,
        ChannelId = "iec104-1",
        Labels = new(StringComparer.Ordinal),
    };

    private static Channel Channel(string transport, int port, string host) => new()
    {
        Id = "iec104-1",
        Protocol = "iec104",
        Transport = transport,
        Host = host,
        Port = port,
        Timeout = TimeSpan.FromSeconds(1),
        ConnectTimeout = TimeSpan.FromSeconds(5),
    };
}
