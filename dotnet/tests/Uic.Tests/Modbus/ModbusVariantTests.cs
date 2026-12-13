using Uic.Codec.Modbus;
using Uic.Domain;
using Uic.Driver.Modbus;
using Uic.Transport;

namespace Uic.Tests;

/// <summary>
/// Modbus 传输矩阵变体（rtu-over-tcp / ascii-over-tcp / udp）。
///
/// 这些用例直接打<b>分帧层</b>而不是整天走调度器：变体的本质就是「同一份帧逻辑换一条字节来源」，
/// 把 <see cref="LoopbackStream"/> 从 <see cref="StreamFramingChannel"/> 注进去，既能逐字节断言
/// 写出的就是 RTU/ASCII 帧（没有 MBAP 头），又不需要真的起 TCP/UDP 从站。
/// </summary>
internal static class ModbusVariantTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase(
            "modbus-rtu-over-tcp/rtu_frame_round_trip_over_stream", RtuFrameRoundTripOverStream));
        tests.Add(new TestCase(
            "modbus-rtu-over-tcp/basics_maps_transport_to_tcp", RtuOverTcpBasicsMapsTransportToTcp));
    }

    private static Task RtuFrameRoundTripOverStream(TestContext t)
    {
        return RunAsync(async () =>
        {
            const byte unit = 0x11;

            // FC3 读保持寄存器标准例程：起址 0x006B、数量 3。
            var requestPdu = new byte[] { 0x03, 0x00, 0x6B, 0x00, 0x03 };
            var responsePdu = new byte[] { 0x03, 0x06, 0xAE, 0x41, 0x56, 0x52, 0x43, 0x40 };

            // 从站把收到的 RTU 请求解出来、按 RTU 帧回一个合法响应。
            var stream = new LoopbackStream(request =>
            {
                var (gotUnit, gotPdu) = ModbusRtuFrame.Parse(request.Span);
                t.Equal(unit, gotUnit, "rtu request carried the configured unit id");
                t.Ok(gotPdu.AsSpan().SequenceEqual(requestPdu), "rtu request carried the PDU");
                return ModbusRtuFrame.Build(unit, responsePdu);
            });

            await using var channel = new StreamFramingChannel(stream);
            await using var framing = new RtuFraming(channel, unit);

            var response = await framing.RoundTripAsync(requestPdu, t.Ct);
            t.Ok(response.AsSpan().SequenceEqual(responsePdu), "response PDU decoded correctly");

            // 行协议断言：写出的必须是 RTU 帧（站号 + PDU + CRC16），不是 MBAP（无 7 字节事务头）。
            var written = stream.Writes[0];
            t.Equal(unit, written[0], "rtu frame starts with the unit id, not an MBAP transaction");
            t.Equal(requestPdu.Length + 3, written.Length, "rtu frame length = unit + pdu + crc16");
        });
    }

    private static Task RtuOverTcpBasicsMapsTransportToTcp(TestContext t)
    {
        var channel = new Channel
        {
            Id = "ch-rtu-tcp",
            Protocol = "modbus-rtu-over-tcp",
            Transport = "tcp",
            Host = "127.0.0.1",
            Port = 9000,
            Timeout = TimeSpan.FromMilliseconds(500),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        };

        var device = new Device
        {
            Id = "dev-rtu-tcp",
            ChannelId = "ch-rtu-tcp",
            Interval = TimeSpan.FromMilliseconds(200),
            UnitId = 7,
            Timeout = TimeSpan.FromMilliseconds(500),
            Points = new List<Point>(),
        };

        var basics = ModbusBasics.From(device, channel, ModbusLink.RtuOverTcp);
        var round = basics.ToChannel();

        t.Equal("tcp", round.Transport, "rtu-over-tcp rides a tcp byte stream, not a serial port");
        t.Equal("modbus-rtu-over-tcp", round.Protocol, "protocol id is reported verbatim");
        t.Ok(round.Serial is null, "no serial options on an rtu-over-tcp link");
        t.Ok(basics.CreateFraming() is RtuFraming, "rtu-over-tcp uses RTU framing over a stream, not MBAP");
        return Task.CompletedTask;
    }

    private static Task RunAsync(Func<Task> body) => body();
}
