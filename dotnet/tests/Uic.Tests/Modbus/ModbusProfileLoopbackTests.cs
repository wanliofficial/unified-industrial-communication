using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Modbus;
using Uic.Engine;
using Uic.Sim.Modbus;

namespace Uic.Tests;

/// <summary>
/// 厂商地址映射回环：内置 Modbus 从站 + 真实 TCP 分帧。
///
/// 表级用例只能证明「我算出来的偏移是我以为的」；回环用从站的**物理偏移**播种，
/// 再让主站拿 `D100` / `X10` 去读——两边独立换算，才算钉住「名字 → 帧 → 回包」整条链。
/// </summary>
internal static class ModbusProfileLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("modbus-profile/delta_dvp_round_trip", DeltaDvpRoundTrip));
        tests.Add(new TestCase("modbus-profile/delta_dvp_bit_read", DeltaDvpBitRead));
        tests.Add(new TestCase("modbus-profile/delta_dvp_bit_write_rejected", DeltaDvpBitWriteRejected));
        tests.Add(new TestCase("modbus-profile/as300_x_y_words", As300XYWords));
        tests.Add(new TestCase("modbus-profile/bad_address_is_point_quality", BadAddressIsPointQuality));
        tests.Add(new TestCase("modbus-profile/am_md_mx_read", AmMdMxRead));
    }

    private static (Channel Channel, Device Device, string Profile) Setup(string profile, int port) => (
        new Channel
        {
            Id = "ch-profile",
            Protocol = "modbus-tcp",
            Transport = "tcp",
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(800),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = "dev-profile",
            ChannelId = "ch-profile",
            Interval = TimeSpan.FromMilliseconds(200),
            UnitId = 1,
            Timeout = TimeSpan.FromMilliseconds(500),
            Labels = new Dictionary<string, string>(StringComparer.Ordinal) { ["profile"] = profile },
        },
        profile);

    private static ModbusTcpSlaveServer StartSlave(ModbusSlaveModel model)
    {
        var server = new ModbusTcpSlaveServer(System.Net.IPAddress.Loopback, 0, model);
        server.Start();
        return server;
    }

    private static PointRef Point(string id, string address, DataType type, int length = 1) =>
        new(id, address, type, DataFormat.ABCD, length);

    private static Task RunAsync(Func<Task> body) => body();

    private static Task DeltaDvpRoundTrip(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedHolding(4196, 1234);        // D100
            model.SeedDiscrete(1032, true);       // X10（八进制 10 = 8）

            await using var server = StartSlave(model);
            var (channel, device, _) = Setup("delta-dvp", server.Port);

            await using var conn = new DaqSession(ModbusFactory.Tcp().Create(device, channel), channel.Protocol);

            var points = new[]
            {
                Point("d100", "D100", DataType.UInt16),
                Point("x10", "X10", DataType.Bool),
            };

            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(1234d, byId["d100"].Value!.AsNumber(), "D100 maps to holding 4196");
            t.Equal(true, byId["x10"].Value!.Bool, "X10 maps to discrete 1032");

            // 写线圈：Y10 → 0x0500 + 8 = 1288。
            var write = await conn.WriteAsync(
                new[] { new WriteCommand(Point("y10", "Y10", DataType.Bool), DataValue.Boolean(true)) },
                t.Ct);

            t.Ok(write[0].Ok, "Y10 accepts the write");
            t.Equal(true, model.Coils[1288], "Y10 lands on coil 1288");
        });
    }

    private static Task DeltaDvpBitRead(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedHolding(4196, 0x0008);       // D100 = 0b1000

            await using var server = StartSlave(model);
            var (channel, device, _) = Setup("delta-dvp", server.Port);

            await using var conn = new DaqSession(ModbusFactory.Tcp().Create(device, channel), channel.Protocol);

            var samples = await conn.ReadAsync(
                new[]
                {
                    Point("bit3", "D100.3", DataType.Bool),
                    Point("bit2", "D100.2", DataType.Bool),
                },
                t.Ct);

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(true, byId["bit3"].Value!.Bool, "D100.3 reads bit 3");
            t.Equal(false, byId["bit2"].Value!.Bool, "D100.2 reads bit 2");
        });
    }

    private static Task DeltaDvpBitWriteRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedHolding(4196, 0x0004);

            await using var server = StartSlave(model);
            var (channel, device, _) = Setup("delta-dvp", server.Port);

            await using var conn = new DaqSession(ModbusFactory.Tcp().Create(device, channel), channel.Protocol);

            var result = await conn.WriteAsync(
                new[] { new WriteCommand(Point("bit3", "D100.3", DataType.Bool), DataValue.Boolean(true)) },
                t.Ct);

            // Modbus 没有「位写保持寄存器」：字内位写需要读改写，本版明确拒绝。
            t.Ok(!result[0].Ok, "a word-bit write is rejected");
            t.Contains(result[0].Error ?? string.Empty, "coil", "the reason explains what is writable");
            t.Equal((ushort)0x0004, model.Holding[4196], "the slave register is untouched");
        });
    }

    private static Task As300XYWords(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedInput(32769, 7);             // X1：输入字 0x8001
            model.SeedDiscrete(24595, true);       // X1.3：离散位 0x6000 + 19

            await using var server = StartSlave(model);
            var (channel, device, _) = Setup("delta-as300", server.Port);

            await using var conn = new DaqSession(ModbusFactory.Tcp().Create(device, channel), channel.Protocol);

            var samples = await conn.ReadAsync(
                new[]
                {
                    Point("x1", "X1", DataType.UInt16),
                    Point("x1_3", "X1.3", DataType.Bool),
                },
                t.Ct);

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(7d, byId["x1"].Value!.AsNumber(), "X1 is the input word 0x8001");
            t.Equal(true, byId["x1_3"].Value!.Bool, "X1.3 is discrete bit 24595");

            // Y1 的数值形态是保持寄存器 0xA001。
            var write = await conn.WriteAsync(
                new[] { new WriteCommand(Point("y1", "Y1", DataType.UInt16), DataValue.Number(DataType.UInt16, 9)) },
                t.Ct);

            t.Ok(write[0].Ok, "Y1 accepts the write");
            t.Equal((ushort)9, model.Holding[40961], "Y1 lands on holding 40961");
        });
    }

    private static Task BadAddressIsPointQuality(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedHolding(4196, 1234);

            await using var server = StartSlave(model);
            var (channel, device, _) = Setup("delta-dvp", server.Port);

            await using var conn = new DaqSession(ModbusFactory.Tcp().Create(device, channel), channel.Protocol);

            // 同一轮里一个好点 + 一个未知软元件：坏点标坏，好点照常返回值。
            var samples = await conn.ReadAsync(
                new[]
                {
                    Point("good", "D100", DataType.UInt16),
                    Point("bad", "Z0", DataType.UInt16),
                },
                t.Ct);

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(QualityType.Normal, byId["good"].Quality, "the good point is unaffected");
            t.Equal(1234d, byId["good"].Value!.AsNumber(), "the good point still carries its value");
            t.Equal(QualityType.DataTypeError, byId["bad"].Quality, "the bad address is an address error");
            t.Contains(byId["bad"].Error ?? string.Empty, "delta-dvp", "the reason names the profile");
        });
    }

    private static Task AmMdMxRead(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedHolding(200, 0x0001, 0x0002); // MD100：寄存器 200..201
            model.SeedHolding(50, 0x0800);          // MX101.3：寄存器 50 的 bit 11

            await using var server = StartSlave(model);
            var (channel, device, _) = Setup("inovance-am", server.Port);

            await using var conn = new DaqSession(ModbusFactory.Tcp().Create(device, channel), channel.Protocol);

            var samples = await conn.ReadAsync(
                new[]
                {
                    Point("md100", "MD100", DataType.Int32, 2),
                    Point("mx101_3", "MX101.3", DataType.Bool),
                },
                t.Ct);

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(65538d, byId["md100"].Value!.AsNumber(), "MD100 is the 32-bit value at 200..201");
            t.Equal(true, byId["mx101_3"].Value!.Bool, "MX101.3 is bit 11 of register 50");
        });
    }
}