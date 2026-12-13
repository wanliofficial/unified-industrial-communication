using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// <see cref="MitsubishiBasics"/> 的构造口径：设备身份、端口默认、站参数标签校验。
///
/// 这几条都属于「错在构造期就该拒绝」的配置问题：DeviceId 缺席会让两台 PLC 共享一个
/// 实例（回环另有用例兜底），站参数越界会让设备去连一个不存在的 CPU/网络，现象是
/// 「连上了但读不出」——比直接报错难查得多，所以在这里逐条钉住。
/// </summary>
internal static class McBasicsTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mc/basics_carries_device_id", CarriesDeviceId));
        tests.Add(new TestCase("mc/basics_defaults_port_and_station", DefaultsPortAndStation));
        tests.Add(new TestCase("mc/basics_reads_hex_labels", ReadsHexLabels));
        tests.Add(new TestCase("mc/basics_rejects_out_of_range_labels", RejectsOutOfRangeLabels));
        tests.Add(new TestCase("mc/basics_resolves_encoding_from_protocol", ResolvesEncodingFromProtocol));
    }

    private static Task CarriesDeviceId(TestContext t)
    {
        var basics = MitsubishiBasics.From(Device("plc-a"), Channel());
        t.Equal("plc-a", basics.DeviceId, "device id is the singleton key");
        t.Ok(!string.IsNullOrEmpty(basics.DeviceId), "device id must be present");

        // 不同设备 → 不同 DeviceId；否则单例池会按相等配置复用同一个 IDaq。
        var other = MitsubishiBasics.From(Device("plc-b"), Channel());
        t.Ok(basics.DeviceId != other.DeviceId, "two devices carry distinct ids (no session sharing)");

        return Task.CompletedTask;
    }

    private static Task DefaultsPortAndStation(TestContext t)
    {
        var basics = MitsubishiBasics.From(Device("plc"), Channel());
        t.Equal(5000, basics.Port, "MC default port is 5000");
        t.Equal((byte)0x00, basics.Network, "default network 0");
        t.Equal((byte)0xFF, basics.Pc, "default PC 0xFF (local)");
        t.Equal((ushort)0x03FF, basics.IoModule, "default I/O 0x03FF");
        t.Equal((byte)0x00, basics.Station, "default station 0");
        t.Equal((ushort)0x0010, basics.MonitorTimer, "default monitor timer 0x10");

        var station = basics.ToStation();
        t.Equal((ushort)0x03FF, station.IoModule, "station carries the I/O number");

        return Task.CompletedTask;
    }

    private static Task ReadsHexLabels(TestContext t)
    {
        // I/O 号在三菱手册里通常写十六进制；十进制与 0x/h 三种写法要等价。
        var device = Device("plc", new()
        {
            ["networkNo"] = "0x2",
            ["pcNo"] = "0FFh",
            ["ioNo"] = "0x03FF",
            ["stationNo"] = "5",
        });

        var basics = MitsubishiBasics.From(device, Channel());
        t.Equal((byte)2, basics.Network, "0x2 hex network");
        t.Equal((byte)0xFF, basics.Pc, "0FFh hex PC");
        t.Equal((ushort)0x03FF, basics.IoModule, "0x03FF hex I/O");
        t.Equal((byte)5, basics.Station, "decimal station");

        return Task.CompletedTask;
    }

    private static Task RejectsOutOfRangeLabels(TestContext t)
    {
        foreach (var (key, value) in new[]
                 {
                     ("networkNo", "256"),   // > 0xFF
                     ("pcNo", "300"),        // > 0xFF
                     ("ioNo", "70000"),      // > 0xFFFF
                     ("stationNo", "-1"),    // < 0
                     ("networkNo", "zzz"),   // 非数字
                 })
        {
            var device = Device("plc", new() { [key] = value });
            var ex = t.Throws<DriverException>(
                () => MitsubishiBasics.From(device, Channel()),
                $"labels.{key}={value} must be rejected");
            t.Equal(ErrorKind.Unsupported, ex.Kind, $"labels.{key} is an unsupported config");
            t.Contains(ex.Message, key, "the message names the offending label");
        }

        // 边界值必须被接受：把「合法上限」也拒掉是另一种常见回归。
        var edge = Device("plc", new() { ["pcNo"] = "255", ["ioNo"] = "65535" });
        var ok = MitsubishiBasics.From(edge, Channel());
        t.Equal((byte)255, ok.Pc, "pcNo upper bound accepted");
        t.Equal((ushort)65535, ok.IoModule, "ioNo upper bound accepted");

        return Task.CompletedTask;
    }

    private static Task ResolvesEncodingFromProtocol(TestContext t)
    {
        // 编码是通道属性：同一条通道只说一种编码，协议名是唯一的声明处。
        var binary = MitsubishiBasics.From(Device("plc"), Channel());
        t.Equal(McEncoding.Binary, binary.Encoding, "the binary protocol name means binary frames");
        t.Equal("mitsubishi-mc-3e", binary.Protocol, "binary protocol name is kept for messages");
        t.Equal("mitsubishi-mc-3e", binary.ToChannel().Protocol, "the channel view keeps the protocol");

        var ascii = MitsubishiBasics.From(Device("plc"), Channel(protocol: "mitsubishi-mc-3e-ascii"));
        t.Equal(McEncoding.Ascii, ascii.Encoding, "the ASCII protocol name means ASCII frames");
        t.Equal("mitsubishi-mc-3e-ascii", ascii.Protocol, "ASCII protocol name is kept for messages");
        t.Equal("mitsubishi-mc-3e-ascii", ascii.ToChannel().Protocol, "the ASCII channel view keeps its protocol");

        // 两个编码的实例不能落进同一个单例（单例池按公开属性比较）。
        t.Ok(binary.Encoding != ascii.Encoding, "binary and ASCII configurations are not equal");

        // 装配错工厂（别的协议名）必须当场拒绝：猜一种编码发上去只会得到看不懂的端码。
        var ex = t.Throws<DriverException>(
            () => MitsubishiBasics.From(Device("plc"), Channel(protocol: "modbus-tcp")),
            "an unrelated protocol name is rejected");
        t.Equal(ErrorKind.Unsupported, ex.Kind, "a protocol mismatch is a configuration error");
        t.Contains(ex.Message, "modbus-tcp", "the message names the offending protocol");

        return Task.CompletedTask;
    }

    private static Device Device(string id, Dictionary<string, string>? labels = null) => new()
    {
        Id = id,
        ChannelId = "mc-1",
        Labels = labels is null ? new(StringComparer.Ordinal) : new(labels, StringComparer.Ordinal),
    };

    private static Channel Channel(string protocol = "mitsubishi-mc-3e") => new()
    {
        Id = "mc-1",
        Protocol = protocol,
        Transport = "tcp",
        Host = "127.0.0.1",
        Port = 0,
    };
}