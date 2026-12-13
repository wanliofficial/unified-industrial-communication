using System.Text;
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
        tests.Add(new TestCase(
            "modbus-ascii-over-tcp/ascii_frame_round_trip_over_stream", AsciiFrameRoundTripOverStream));
        tests.Add(new TestCase(
            "modbus-ascii-over-tcp/basics_maps_transport_to_tcp", AsciiOverTcpBasicsMapsTransportToTcp));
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

    private static Task AsciiFrameRoundTripOverStream(TestContext t)
    {
        return RunAsync(async () =>
        {
            const byte unit = 0x0A;

            var requestPdu = new byte[] { 0x03, 0x00, 0x6B, 0x00, 0x03 };
            var responsePdu = new byte[] { 0x03, 0x06, 0xAE, 0x41, 0x56, 0x52, 0x43, 0x40 };

            // 从站把收到的 ASCII 帧解出来（是文本不是二进制），按 ASCII 帧回响应。
            var stream = new LoopbackStream(request =>
            {
                var (gotUnit, gotPdu) = ModbusAsciiFrame.Parse(Encoding.ASCII.GetString(request.Span));
                t.Equal(unit, gotUnit, "ascii request carried the configured unit id");
                t.Ok(gotPdu.AsSpan().SequenceEqual(requestPdu), "ascii request carried the PDU");
                return Encoding.ASCII.GetBytes(ModbusAsciiFrame.Build(unit, responsePdu));
            });

            await using var channel = new StreamFramingChannel(stream);
            await using var framing = new AsciiFraming(channel, unit);

            var response = await framing.RoundTripAsync(requestPdu, t.Ct);
            t.Ok(response.AsSpan().SequenceEqual(responsePdu), "response PDU decoded correctly");

            // 行协议断言：ASCII 帧必须以 ':' 起、以 CRLF 收，且不是 MBAP 二进制头。
            var written = stream.Writes[0];
            t.Equal(ModbusAsciiFrame.Start, written[0], "ascii frame starts with ':'");
            t.Equal((byte)'\r', written[^2], "ascii frame ends with CR");
            t.Equal((byte)'\n', written[^1], "ascii frame ends with LF");
        });
    }

    private static Task RtuOverTcpBasicsMapsTransportToTcp(TestContext t)
        => AssertOverTcpBasics(t, "modbus-rtu-over-tcp", ModbusLink.RtuOverTcp, "rtu-over-tcp", 7,
            framing => framing is RtuFraming);

    private static Task AsciiOverTcpBasicsMapsTransportToTcp(TestContext t)
        => AssertOverTcpBasics(t, "modbus-ascii-over-tcp", ModbusLink.AsciiOverTcp, "ascii-over-tcp", 9,
            framing => framing is AsciiFraming);

    /// <summary>
    /// over-tcp 变体的共性断言：transport 是 tcp（不是 serial）、协议 id 原样上报、
    /// 不带串口参数，且分帧层拿到的是<b>流</b>通道而不是串口通道。
    ///
    /// 最后一条必须查通道类型：只查「分帧类是 RtuFraming/AsciiFraming」看不出链路，
    /// 把 RtuOverTcp 错接成 SerialFramingChannel 也能过——那正是本变体最容易接错的地方。
    /// </summary>
    private static Task AssertOverTcpBasics(
        TestContext t, string protocol, ModbusLink link, string id, int unitId,
        Func<IModbusFraming, bool> expectedFraming)
    {
        return RunAsync(async () =>
        {
            var channel = new Channel
            {
                Id = "ch-" + id,
                Protocol = protocol,
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = 9000,
                Timeout = TimeSpan.FromMilliseconds(500),
                ConnectTimeout = TimeSpan.FromSeconds(2),
                MaxConcurrency = 1,
            };

            var device = new Device
            {
                Id = "dev-" + id,
                ChannelId = "ch-" + id,
                Interval = TimeSpan.FromMilliseconds(200),
                UnitId = unitId,
                Timeout = TimeSpan.FromMilliseconds(500),
                Points = new List<Point>(),
            };

            var basics = ModbusBasics.From(device, channel, link);
            var round = basics.ToChannel();

            t.Equal("tcp", round.Transport, $"{id} rides a tcp byte stream, not a serial port");
            t.Equal(protocol, round.Protocol, "protocol id is reported verbatim");
            t.Ok(round.Serial is null, $"no serial options on an {id} link");

            await using var framing = basics.CreateFraming();
            t.Ok(expectedFraming(framing), $"{id} uses its own framing over a stream");
            t.Ok(FramingChannelOf(framing) is StreamFramingChannel,
                $"{id} frames flow over a stream channel, not a serial port");
        });
    }

    private static IFramingChannel FramingChannelOf(IModbusFraming framing) => framing switch
    {
        RtuFraming rtu => rtu.Channel,
        AsciiFraming ascii => ascii.Channel,
        _ => throw new ArgumentOutOfRangeException(nameof(framing), framing,
            "only RTU/ASCII framings expose a channel"),
    };

    private static Task RunAsync(Func<Task> body) => body();
}