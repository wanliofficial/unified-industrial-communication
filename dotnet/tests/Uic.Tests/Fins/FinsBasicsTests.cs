using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Fins;

namespace Uic.Tests;

/// <summary>
/// <see cref="FinsBasics"/> 的构造口径：端口默认、transport 选择与节点标签范围。
///
/// 这些都属于「错在构造期就该拒绝」的配置：端口 0 不回落会让客户端去连 0 端口；
/// transport 拼错会静默按 TCP 连接；targetNode/sourceNode 越界则会被截断成另一个
/// FINS 节点——现象是「握手成功但每个点位都超时」。所以逐条固定默认值与拒绝路径。
/// </summary>
internal static class FinsBasicsTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("fins/basics_defaults_and_node_labels", DefaultsAndNodeLabels));
        tests.Add(new TestCase("fins/basics_rejects_invalid_transport_or_nodes", RejectsInvalidTransportOrNodes));
    }

    private static Task DefaultsAndNodeLabels(TestContext t)
    {
        var tcp = FinsBasics.From(
            Device("plc", new() { ["targetNode"] = "33" }), Channel("tcp", port: 0));
        t.Equal("plc", tcp.DeviceId, "device id is the singleton key");
        t.Equal("tcp", tcp.Transport, "tcp transport");
        t.Equal(9600, tcp.Port, "channel port 0 falls back to 9600");
        t.Equal((byte)33, tcp.TargetNode, "targetNode label");
        t.Equal((byte)0, tcp.SourceNode, "TCP sourceNode defaults to 0 (server allocates)");
        t.Equal(TimeSpan.FromSeconds(1), tcp.Timeout, "channel timeout carried");
        t.Equal(TimeSpan.FromSeconds(5), tcp.ConnectTimeout, "channel connect timeout carried");

        var udp = FinsBasics.From(
            Device("plc", new() { ["targetNode"] = "0x21", ["sourceNode"] = "0x0A" }),
            Channel("udp", port: 9601));
        t.Equal("udp", udp.Transport, "udp transport");
        t.Equal(9601, udp.Port, "explicit channel port wins");
        t.Equal((byte)0x21, udp.TargetNode, "hex target node");
        t.Equal((byte)0x0A, udp.SourceNode, "udp source node");

        var fixedTcp = FinsBasics.From(
            Device("plc", new() { ["targetNode"] = "1", ["sourceNode"] = "254" }),
            Channel("tcp"));
        t.Equal((byte)254, fixedTcp.SourceNode, "TCP accepts an explicit source node");

        var channel = udp.ToChannel();
        t.Equal("fins", channel.Protocol, "channel protocol");
        t.Equal("udp", channel.Transport, "channel transport");
        t.Equal(9601, channel.Port, "channel port");
        t.Equal(TimeSpan.FromSeconds(1), channel.Timeout, "channel timeout");
        t.Equal(TimeSpan.FromSeconds(5), channel.ConnectTimeout, "channel connect timeout");

        return Task.CompletedTask;
    }

    private static Task RejectsInvalidTransportOrNodes(TestContext t)
    {
        // targetNode 是必填项：没有它就无法决定 DA1，不能猜一个默认节点。
        var missingTarget = t.Throws<DriverException>(
            () => FinsBasics.From(Device("plc"), Channel("tcp")), "targetNode is required");
        t.Equal(ErrorKind.Unsupported, missingTarget.Kind, "missing target node is unsupported config");
        t.Contains(missingTarget.Message, "targetNode", "the message names targetNode");

        foreach (var (transport, labels) in new (string, Dictionary<string, string>)[]
                 {
                     ("tcp", new() { ["targetNode"] = "0" }),
                     ("tcp", new() { ["targetNode"] = "255" }),
                     ("tcp", new() { ["targetNode"] = "zzz" }),
                     ("udp", new() { ["targetNode"] = "1" }), // sourceNode 必填
                     ("udp", new() { ["targetNode"] = "1", ["sourceNode"] = "0" }),
                     ("udp", new() { ["targetNode"] = "1", ["sourceNode"] = "255" }),
                     ("tcp", new() { ["targetNode"] = "1", ["sourceNode"] = "255" }),
                 })
        {
            var ex = t.Throws<DriverException>(
                () => FinsBasics.From(Device("plc", labels), Channel(transport)),
                $"{transport} {string.Join(',', labels.Select(kv => $"{kv.Key}={kv.Value}"))} must be rejected");
            t.Equal(ErrorKind.Unsupported, ex.Kind, "invalid node config is unsupported");
        }

        var badTransport = t.Throws<DriverException>(
            () => FinsBasics.From(
                Device("plc", new() { ["targetNode"] = "1" }), Channel("serial")),
            "serial transport is not FINS");
        t.Equal(ErrorKind.Unsupported, badTransport.Kind, "unsupported transport is an unsupported config");
        t.Contains(badTransport.Message, "transport", "the message names transport");

        var badPort = t.Throws<DriverException>(
            () => FinsBasics.From(
                Device("plc", new() { ["targetNode"] = "1" }), Channel("tcp", port: 65536)),
            "port above 65535 is rejected");
        t.Equal(ErrorKind.Unsupported, badPort.Kind, "bad port is an unsupported config");
        t.Contains(badPort.Message, "port", "the message names port");

        // 边界值必须被接受：把「合法上限」也拒掉是另一种常见回归。
        var edge = FinsBasics.From(
            Device("plc", new() { ["targetNode"] = "254", ["sourceNode"] = "254" }), Channel("udp"));
        t.Equal((byte)254, edge.TargetNode, "targetNode 254 accepted");
        t.Equal((byte)254, edge.SourceNode, "sourceNode 254 accepted");

        return Task.CompletedTask;
    }

    private static Device Device(string id, Dictionary<string, string>? labels = null) => new()
    {
        Id = id,
        ChannelId = "fins-1",
        Labels = labels is null ? new(StringComparer.Ordinal) : new(labels, StringComparer.Ordinal),
    };

    private static Channel Channel(string transport, int port = 0) => new()
    {
        Id = "fins-1",
        Protocol = "fins",
        Transport = transport,
        Host = "127.0.0.1",
        Port = port,
        Timeout = TimeSpan.FromSeconds(1),
        ConnectTimeout = TimeSpan.FromSeconds(5),
    };
}
