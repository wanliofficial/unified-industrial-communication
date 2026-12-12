using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Iec104;
using Uic.Sim.Iec104;
using Uic.Codec.Iec104;

namespace Uic.Tests;

/// <summary>
/// IEC 104 主站读：总召唤快照 → 逐点位映射。
///
/// 驱动读不按「一次读一个 IOA」发帧，而是发一次总召唤（C_IC_NA_1）收整站快照，再逐点位从
/// 快照里取值——这是 IEC 104 的惯用读法，也是网关轮询模型下唯一能保证「同一时刻的一致性」的
/// 方式。每个用例都对着从站实际发出的线上字节断言：值用 <c>ValueCodec</c>（DataFormat.DCBA）
/// 解出，质量位逐位映射到 <c>QualityType</c>，缺失 IOA 记坏点而不猜。
/// </summary>
internal static class Iec104ReadTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("iec104/driver_reads_single_and_measured_points", ReadsSingleAndMeasured));
        tests.Add(new TestCase("iec104/driver_reads_numeric_array_with_value_codec", ReadsNumericArray));
        tests.Add(new TestCase("iec104/driver_marks_missing_ioa_as_bad", MarksMissingIoaAsBad));
        tests.Add(new TestCase("iec104/driver_read_quality_maps_bad_and_uncertain", ReadQualityMapsBadAndUncertain));
        tests.Add(new TestCase("iec104/driver_read_reconnects_on_link_failure", ReadReconnectsOnLinkFailure));
    }

    private static Task ReadsSingleAndMeasured(TestContext t) => RunAsync(async () =>
    {
        var model = new Iec104SlaveModel();
        model.SeedSinglePoint(1, on: true);
        model.SeedMeasuredFloat(2, 12.5f);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        var samples = await session.ReadAsync(
            new[] { Point("sp", "1:1", DataType.Bool), Point("m", "1:2", DataType.Float) },
            t.Ct);

        t.Equal(2, samples.Count, "one sample per requested point");
        var sp = samples.Single(s => s.PointId == "sp");
        t.Equal(QualityType.Normal, sp.Quality, "single point is good");
        t.Equal(true, sp.Value!.Bool, "single point SPI decodes to true");

        var m = samples.Single(s => s.PointId == "m");
        t.Equal(QualityType.Normal, m.Quality, "measured value is good");
        t.Equal(12.5, m.Value!.Num, "short float decodes little-endian");
    });

    private static Task ReadsNumericArray(TestContext t) => RunAsync(async () =>
    {
        // 数组点位 = 连续 IOA 各一个元素。ValueCodec 按 DCBA 逐元素归一，
        // 这里钉住「跨 IOA 拼接后仍按元素宽度切分」，而不是把整段字节反转。
        var model = new Iec104SlaveModel();
        model.SeedMeasuredFloat(3, 1.5f);
        model.SeedMeasuredFloat(4, 2.5f);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        var samples = await session.ReadAsync(
            new[] { Point("arr", "1:3", DataType.Float, count: 2) }, t.Ct);

        var arr = samples.Single();
        t.Equal(QualityType.Normal, arr.Quality, "array is good");
        t.Equal(2, arr.Value!.Array!.Count, "array has two elements");
        t.Equal(1.5, arr.Value.Array[0], "first element decodes");
        t.Equal(2.5, arr.Value.Array[1], "second element decodes from the next IOA");
    });

    private static Task MarksMissingIoaAsBad(TestContext t) => RunAsync(async () =>
    {
        // 快照里没有的 IOA 不能猜成 0：那是「设备还没采到这个点」，记 Address 质量。
        var model = new Iec104SlaveModel();
        model.SeedSinglePoint(1, on: true);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        var samples = await session.ReadAsync(
            new[] { Point("missing", "1:99", DataType.Bool) }, t.Ct);

        var missing = samples.Single();
        t.Equal(QualityType.DataTypeError, missing.Quality, "missing IOA is an address error");
        t.Ok(missing.Value is null, "missing IOA has no value");
        t.Ok(missing.Error?.Contains("99", StringComparison.Ordinal) == true, "the error names the missing IOA");
    });

    private static Task ReadQualityMapsBadAndUncertain(TestContext t) => RunAsync(async () =>
    {
        var model = new Iec104SlaveModel();
        // IV(bit7) → 坏；NT(bit6) → 非当前（Uncertain → QualityType.None）。
        model.SeedMeasuredFloat(5, 1f, quality: Iec104Constants.QualityInvalid);
        model.SeedMeasuredFloat(6, 2f, quality: Iec104Constants.QualityNotTopical);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        var samples = await session.ReadAsync(
            new[] { Point("iv", "1:5", DataType.Float), Point("nt", "1:6", DataType.Float) },
            t.Ct);

        t.Equal(QualityType.Exception, samples.Single(s => s.PointId == "iv").Quality, "IV maps to bad");
        t.Equal(QualityType.None, samples.Single(s => s.PointId == "nt").Quality, "NT maps to uncertain");
    });

    private static Task ReadReconnectsOnLinkFailure(TestContext t) => RunAsync(async () =>
    {
        // 从站在 STARTDT con 后立刻断开：驱动首次读会在收快照前撞上断链，必须重连并重做 STARTDT。
        var model = new Iec104SlaveModel { CloseAfterNextResponse = true };
        model.SeedSinglePoint(1, on: true);
        await using var server = Iec104SlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup(server.Port);
        var daq = new Iec104Factory().Create(device, channel);
        await using var session = new DaqSession(daq, channel.Protocol);

        var samples = await session.ReadAsync(
            new[] { Point("sp", "1:1", DataType.Bool) }, t.Ct);

        t.Equal(2, server.ConnectionCount, "the link was rebuilt after the peer closed");
        t.Equal(2, model.StartDtCount, "the reconnected session redid STARTDT");
        var sp = samples.Single();
        t.Equal(QualityType.Normal, sp.Quality, "the retried read returns a good value");
        t.Equal(true, sp.Value!.Bool, "the retried read decodes the value");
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
