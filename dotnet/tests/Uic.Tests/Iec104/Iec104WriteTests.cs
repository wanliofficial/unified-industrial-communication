using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Iec104;
using Uic.Sim.Iec104;

namespace Uic.Tests;

/// <summary>
/// IEC 104 主站写：单点/设定命令 + 等激活确认。
///
/// 写不经过快照：<c>WriteAsync</c> 直接发控制命令 I 帧（Bool→C_SC_NA_1，Float→C_SE_NC_1），
/// 等从站回激活确认（COT=7 且 P/N=0）才算成功；否定确认（P/N=1）或错误原因（如 COT=47
/// IOA 未知）记失败。命令有副作用（合闸/分闸），**绝不自动重发**——同一帧重发等于两次命令。
/// </summary>
internal static class Iec104WriteTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("iec104/driver_writes_single_command", WritesSingleCommand));
        tests.Add(new TestCase("iec104/driver_writes_setpoint_float", WritesSetpointFloat));
        tests.Add(new TestCase("iec104/driver_write_rejects_negative_confirm", RejectsNegativeConfirm));
        tests.Add(new TestCase("iec104/driver_write_does_not_autoretry", DoesNotAutoRetry));
    }

    private static Task WritesSingleCommand(TestContext t) => RunAsync(async () =>
    {
        var model = new Iec104SlaveModel();
        model.SeedSinglePoint(1, on: false);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        var results = await session.WriteAsync(
            new[] { new WriteCommand(Point("sp", "1:1", DataType.Bool), DataValue.Boolean(true)) }, t.Ct);

        t.Equal(true, results.Single().Ok, "the slave confirmed the single command");
        t.Ok(model.TryGetSinglePoint(1, out var on) && on, "the slave applied the command to the process value");

        // 回读确认：重新总召唤，快照里的 IOA 1 已是合位。
        var read = await session.ReadAsync(new[] { Point("sp", "1:1", DataType.Bool) }, t.Ct);
        t.Equal(true, read.Single().Value!.Bool, "read-back returns the applied value");
    });

    private static Task WritesSetpointFloat(TestContext t) => RunAsync(async () =>
    {
        var model = new Iec104SlaveModel();
        model.SeedMeasuredFloat(2, 0f);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        var results = await session.WriteAsync(
            new[] { new WriteCommand(Point("sp", "1:2", DataType.Float), DataValue.Number(DataType.Float, 42.5)) },
            t.Ct);

        t.Equal(true, results.Single().Ok, "the slave confirmed the setpoint");
        t.Ok(model.TryGetMeasuredFloat(2, out var value), "the slave stored a float setpoint");
        t.Close(42.5, value, 1e-6, "the setpoint value round-trips through float32");

        var read = await session.ReadAsync(new[] { Point("sp", "1:2", DataType.Float) }, t.Ct);
        t.Close(42.5, read.Single().Value!.Num!.Value, 1e-6, "read-back returns the applied setpoint");
    });

    private static Task RejectsNegativeConfirm(TestContext t) => RunAsync(async () =>
    {
        var model = new Iec104SlaveModel { RejectNextCommand = true };
        model.SeedSinglePoint(1, on: false);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        var results = await session.WriteAsync(
            new[] { new WriteCommand(Point("sp", "1:1", DataType.Bool), DataValue.Boolean(true)) }, t.Ct);

        var result = results.Single();
        t.Equal(false, result.Ok, "a negative confirmation is a failed write");
        t.Ok(result.Error is not null, "the failure carries a reason");
    });

    private static Task DoesNotAutoRetry(TestContext t) => RunAsync(async () =>
    {
        // 命令有副作用：否定确认后绝不能自动重发，否则会下两次命令。
        var model = new Iec104SlaveModel { RejectNextCommand = true };
        model.SeedSinglePoint(1, on: false);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        await session.WriteAsync(
            new[] { new WriteCommand(Point("sp", "1:1", DataType.Bool), DataValue.Boolean(true)) }, t.Ct);

        t.Equal(1, model.ReceivedCommandCount, "exactly one command frame was sent (no auto-retry)");
    });

    private static PointRef Point(string id, string addressName, DataType type, int count = 0) =>
        new(id, addressName, type, DataFormat.DCBA, Length: 1, Count: count);

    private static (Channel Channel, Device Device) Setup(int port) => (
        new Channel
        {
            Id = "iec104-ch",
            Protocol = "iec104",
            Transport = "tcp",
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(700),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = "iec104-device",
            ChannelId = "iec104-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(600),
            Labels = new Dictionary<string, string>(StringComparer.Ordinal),
            Points = new List<Point>(),
        });

    private static Task RunAsync(Func<Task> body) => body();
}
