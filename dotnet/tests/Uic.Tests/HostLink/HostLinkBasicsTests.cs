using Uic.Domain;
using Uic.Driver;
using Uic.Driver.HostLink;

namespace Uic.Tests;

/// <summary>
/// <see cref="HostLinkBasics"/> 的构造口径：传输选择、单元号范围、FA/C-mode 模式开关。
///
/// 这些都属于「错在构造期就该拒绝」的配置：单元号越界写进帧会变成另一个站号，
/// 现象是「帧看起来发出去了、PLC 永远不回」；mode 拼错会静默退回 FA，
/// 而 FA 与 C-mode 的地址范围根本不同。因此逐条固定默认值与拒绝路径。
/// </summary>
internal static class HostLinkBasicsTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("hostlink/basics_defaults_and_labels", DefaultsAndLabels));
        tests.Add(new TestCase("hostlink/basics_rejects_invalid_transport_unit_and_mode", RejectsInvalid));
    }

    private static Task DefaultsAndLabels(TestContext t)
    {
        var serial = HostLinkBasics.From(
            Device("plc", new() { ["unit"] = "7" }), SerialChannel("serial"));
        t.Equal("plc", serial.DeviceId, "device id is the singleton key");
        t.Equal("serial", serial.Transport, "serial transport");
        t.Equal((byte)7, serial.Unit, "unit label");
        t.Equal("fins", serial.Mode, "mode defaults to FA (FINS)");
        t.Equal((byte)0, serial.Wait, "response wait defaults to 0");
        t.Ok(serial.IsFins, "default mode is FA");
        t.Equal(TimeSpan.FromSeconds(1), serial.Timeout, "device timeout wins");
        t.Equal(TimeSpan.FromSeconds(5), serial.ConnectTimeout, "channel connect timeout carried");

        var cmode = HostLinkBasics.From(
            Device("plc", new() { ["unit"] = "0x1F", ["mode"] = "CMODE", ["wait"] = "0xF" }),
            SerialChannel("serial"));
        t.Equal((byte)0x1F, cmode.Unit, "hex unit is accepted");
        t.Equal("cmode", cmode.Mode, "mode is normalised to lower case");
        t.Equal((byte)0x0F, cmode.Wait, "hex wait digit");
        t.Ok(!cmode.IsFins, "C-mode is selected");

        var channel = cmode.ToChannel();
        t.Equal("omron-hostlink", channel.Protocol, "channel protocol");
        t.Equal("serial", channel.Transport, "channel transport");
        t.Equal(TimeSpan.FromSeconds(1), channel.Timeout, "channel timeout");
        return Task.CompletedTask;
    }

    private static Task RejectsInvalid(TestContext t)
    {
        var unit = t.Throws<DriverException>(
            () => HostLinkBasics.From(Device("plc", new() { ["unit"] = "32" }), SerialChannel("serial")),
            "unit above 31 is rejected");
        t.Equal(ErrorKind.Unsupported, unit.Kind, "out-of-range unit is a config error");

        var mode = t.Throws<DriverException>(
            () => HostLinkBasics.From(Device("plc", new() { ["mode"] = "finz" }), SerialChannel("serial")),
            "an unknown mode is rejected instead of silently falling back");
        t.Equal(ErrorKind.Unsupported, mode.Kind, "bad mode is a config error");

        var transport = t.Throws<DriverException>(
            () => HostLinkBasics.From(Device("plc"), new Channel
            {
                Id = "hl-ch",
                Protocol = "omron-hostlink",
                Transport = "udp",
            }),
            "Host Link does not support UDP");
        t.Equal(ErrorKind.Unsupported, transport.Kind, "bad transport is a config error");

        var missingSerial = t.Throws<DriverException>(
            () => HostLinkBasics.From(Device("plc"), new Channel
            {
                Id = "hl-ch",
                Protocol = "omron-hostlink",
                Transport = "serial",
            }),
            "serial transport requires serial options");
        t.Equal(ErrorKind.Unsupported, missingSerial.Kind, "missing serial options is a config error");

        var badPort = t.Throws<DriverException>(
            () => HostLinkBasics.From(Device("plc"), new Channel
            {
                Id = "hl-ch",
                Protocol = "omron-hostlink",
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = 0,
            }),
            "tcp transport requires a real port");
        t.Equal(ErrorKind.Unsupported, badPort.Kind, "port 0 is a config error");
        return Task.CompletedTask;
    }

    private static Device Device(string id, Dictionary<string, string>? labels = null) => new()
    {
        Id = id,
        ChannelId = "hl-ch",
        Timeout = TimeSpan.FromSeconds(1),
        Labels = labels ?? new Dictionary<string, string>(StringComparer.Ordinal),
        Points = new List<Point>(),
    };

    private static Channel SerialChannel(string transport) => new()
    {
        Id = "hl-ch",
        Protocol = "omron-hostlink",
        Transport = transport,
        Serial = new SerialOptions { Port = "/dev/null", Baud = 9600, DataBits = 7, Parity = "even" },
        ConnectTimeout = TimeSpan.FromSeconds(5),
    };
}
