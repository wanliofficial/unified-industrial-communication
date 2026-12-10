using Uic.Codec.Bacnet;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Bacnet;
using Uic.Engine;
using Uic.Sim.Bacnet;
using SnetData = Snet.Model.data;

namespace Uic.Tests;

/// <summary>
/// BACnet/IP 主站 ↔ 内置从站回环。
///
/// 用真 UDP 端口而不是假字节流：BVLC 长度、NPDU 版本、invoke-id 配对、数据报边界
/// 这几处只有在真套接字上才会暴露问题。特别是 invoke-id：假流里「按顺序一问一答」
/// 永远是对的，而 UDP 上迟到的响应是常态，配错了就静默读到别的点位的值。
/// </summary>
internal static class BacnetLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("bacnet/probe_gets_i_am", ProbeGetsIAm));
        tests.Add(new TestCase("bacnet/read_present_value_as_real", ReadPresentValueAsReal));
        tests.Add(new TestCase("bacnet/read_multiple_objects", ReadMultipleObjects));
        tests.Add(new TestCase("bacnet/read_bool_and_string", ReadBoolAndString));
        tests.Add(new TestCase("bacnet/write_then_read_back", WriteThenReadBack));
        tests.Add(new TestCase("bacnet/write_array_point_is_rejected", WriteArrayPointIsRejected));
        tests.Add(new TestCase("bacnet/read_array_element", ReadArrayElement));
        tests.Add(new TestCase("bacnet/write_array_element_and_priority", WriteArrayElementAndPriority));
        tests.Add(new TestCase("bacnet/read_with_priority_is_rejected", ReadWithPriorityIsRejected));
        tests.Add(new TestCase("bacnet/array_point_with_index_is_rejected", ArrayPointWithIndexIsRejected));
        tests.Add(new TestCase("bacnet/rpm_reads_multiple_properties_in_one_request", RpmReadsMultiplePropertiesInOneRequest));
        tests.Add(new TestCase("bacnet/rpm_partial_failure_marks_only_that_point", RpmPartialFailureMarksOnlyThatPoint));
        tests.Add(new TestCase("bacnet/rpm_falls_back_when_device_rejects", RpmFallsBackWhenDeviceRejects));
        tests.Add(new TestCase("bacnet/rpm_require_does_not_fall_back", RpmRequireDoesNotFallBack));
        tests.Add(new TestCase("bacnet/rpm_off_uses_read_property", RpmOffUsesReadProperty));
        tests.Add(new TestCase("bacnet/rpm_chunks_large_request", RpmChunksLargeRequest));
        tests.Add(new TestCase("bacnet/rpm_invalid_address_is_point_error", RpmInvalidAddressIsPointError));
        tests.Add(new TestCase("bacnet/segmented_response_reassembles", SegmentedResponseReassembles));
        tests.Add(new TestCase("bacnet/segmented_response_timeout_does_not_hang", SegmentedResponseTimeoutDoesNotHang));
        tests.Add(new TestCase("bacnet/cov_subscription_delivers_initial_and_update", CovSubscriptionDeliversInitialAndUpdate));
        tests.Add(new TestCase("bacnet/cov_unsubscribe_stops_notifications", CovUnsubscribeStopsNotifications));
        tests.Add(new TestCase("bacnet/cov_notification_ignores_other_subscriber", CovNotificationIgnoresOtherSubscriber));
        tests.Add(new TestCase("bacnet/cov_subscribe_twice_is_rejected", CovSubscribeTwiceIsRejected));
        tests.Add(new TestCase("bacnet/cov_subscribe_failure_rolls_back_partial", CovSubscribeFailureRollsBackPartial));
        tests.Add(new TestCase("bacnet/unknown_object_is_address_error", UnknownObjectIsAddressError));
        tests.Add(new TestCase("bacnet/unknown_property_is_address_error", UnknownPropertyIsAddressError));
        tests.Add(new TestCase("bacnet/silent_device_times_out", SilentDeviceTimesOut));
        tests.Add(new TestCase("bacnet/all_points_down_is_a_link_failure", AllPointsDownIsALinkFailure));
        tests.Add(new TestCase("bacnet/stray_response_is_not_taken_as_value", StrayResponseIsNotTaken));
        tests.Add(new TestCase("bacnet/probe_with_wrong_device_instance_times_out", ProbeWithWrongInstance));
        tests.Add(new TestCase("bacnet/device_instance_out_of_range_is_rejected", DeviceInstanceOutOfRangeIsRejected));
    }

    private static (Channel Channel, Device Device) Setup(int port, Dictionary<string, string>? labels = null) => (
        new Channel
        {
            Id = "bacnet-ch",
            Protocol = "bacnet",
            Transport = "udp",
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(700),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = "ahu-1",
            ChannelId = "bacnet-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(600),
            Labels = labels ?? new Dictionary<string, string>(StringComparer.Ordinal),
            Points = new List<Point>(),
        });

    private static DaqSession Open(Channel channel, Device device)
    {
        // 走真实的 BacnetFactory → BacnetDaq（单例池）→ DaqSession：
        // 与调度器在 1b 的路径一致，避免「测试绿、生产走的是另一条缝」。
        return new DaqSession(new BacnetFactory().Create(device, channel), channel.Protocol);
    }

    private static PointRef Point(string id, int objectType, int instance, int property, DataType type) =>
        new(id, AddressText.Format(PointAddress.Object(objectType.ToString(), instance, property.ToString())), type, DataFormat.ABCD, 1);

    /// <summary>带数组索引/写优先级的标量点位（读/写单个元素时用）。</summary>
    private static PointRef PointAt(
        string id, int objectType, int instance, int property, DataType type,
        int arrayIndex = -1, int writePriority = 0) =>
        new(id, AddressText.Format(PointAddress.Object(
                objectType.ToString(), instance, property.ToString(), arrayIndex, writePriority)),
            type, DataFormat.ABCD, 1);

    private static Task ProbeGetsIAm(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel { DeviceInstance = 2002 };
            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port, new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["deviceInstance"] = "2002",
            });

            await using var conn = Open(channel, device);
            await conn.ProbeAsync(t.Ct);

            t.Ok(model.RequestCount >= 1, $"the probe sent a Who-Is ({model.RequestCount} request(s))");
            t.Contains(server.LastTrace ?? string.Empty, "i-am", "the slave answered with an I-Am");
        });
    }

    private static Task ReadPresentValueAsReal(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 21.5), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var point = Point("supply-temp", BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyPresentValue, DataType.Float);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample per point");
            t.Equal(QualityType.Normal, samples[0].Quality, $"quality ({samples[0].Error})");
            t.Close(21.5, samples[0].Value!.AsNumber(), 1e-6, "present-value");
        });
    }

    private static Task ReadMultipleObjects(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 0, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 1.25), DataType.Float);
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 2.5), DataType.Float);
            model.Set(BacnetConstants.ObjectTypeAnalogValue, 5, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 3.75), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var points = new[]
            {
                Point("ai0", BacnetConstants.ObjectTypeAnalogInput, 0, BacnetConstants.PropertyPresentValue, DataType.Float),
                Point("ai1", BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue, DataType.Float),
                Point("av5", BacnetConstants.ObjectTypeAnalogValue, 5, BacnetConstants.PropertyPresentValue, DataType.Float),
            };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(3, samples.Count, "one sample per point");
            t.Close(1.25, byId["ai0"].Value!.AsNumber(), 1e-6, "analog-input:0");
            t.Close(2.5, byId["ai1"].Value!.AsNumber(), 1e-6, "analog-input:1");
            t.Close(3.75, byId["av5"].Value!.AsNumber(), 1e-6, "analog-value:5");

            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality");
        });
    }

    private static Task ReadBoolAndString(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeBinaryInput, 3, BacnetConstants.PropertyPresentValue,
                DataValue.Boolean(true), DataType.Bool);
            model.Set(BacnetConstants.ObjectTypeAnalogValue, 9, BacnetConstants.PropertyObjectName,
                DataValue.String("AHU-1"), DataType.String);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var points = new[]
            {
                Point("fan-run", BacnetConstants.ObjectTypeBinaryInput, 3,
                    BacnetConstants.PropertyPresentValue, DataType.Bool),
                Point("name", BacnetConstants.ObjectTypeAnalogValue, 9,
                    BacnetConstants.PropertyObjectName, DataType.String),
            };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(true, byId["fan-run"].Value!.Bool, "binary-input present-value");
            t.Equal("AHU-1", byId["name"].Value!.Text, "object-name as a character string");
        });
    }

    private static Task WriteThenReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            // 先放一个不同的值：写进去的不一样，才能证明「写生效了」而不是「读到的是旧值」。
            model.Set(BacnetConstants.ObjectTypeAnalogOutput, 2, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 10), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var point = Point("damper", BacnetConstants.ObjectTypeAnalogOutput, 2,
                BacnetConstants.PropertyPresentValue, DataType.Float);

            await using var conn = Open(channel, device);

            var writes = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Number(DataType.Float, 62.5)),
            }, t.Ct);

            t.Equal(1, writes.Count, "one result");
            t.Ok(writes[0].Ok, $"write accepted ({writes[0].Error})");
            t.Equal(QualityType.Normal, writes[0].Quality, "write quality");

            // 从站内存里必须真的是新值：对 62.5 的 IEEE754 编码逐字节核对，
            // 这样「驱动写对了」与「驱动以为写对了」才分得开。
            t.Ok(model.TryGet(BacnetConstants.ObjectTypeAnalogOutput, 2,
                BacnetConstants.PropertyPresentValue, out var stored), "the slave stored the value");
            t.Equal("44427A0000", Convert.ToHexString(stored), "real 62.5 with its application tag");

            var samples = await conn.ReadAsync(new[] { point }, t.Ct);
            t.Close(62.5, samples[0].Value!.AsNumber(), 1e-6, "read back");
        });
    }

    /// <summary>
    /// BACnet 写数组点位必须被明确拒绝，而不是把数组写到整个属性上。
    ///
    /// 数组点位需要「属性标识符 + 数组索引」两个要素，本实现不带索引；若这条守卫被删掉，
    /// 写下去会落在整个数组属性上，设备要么报错要么只改第一个元素——两种结果都不是调用方
    /// 想要的，而且「看起来写成功了」会让上层误以为一处故障已修复。所以这里钉住：数组写的
    /// 结果是「逐点失败、QualityType.Exception、消息说明不支持」，而不是抛异常中断整批或静默成功。
    ///
    /// 这条检查在建立连接之前就发生（不需要 UDP 服务器），纯构造即可验证。
    /// </summary>
    private static async Task WriteArrayPointIsRejected(TestContext t)
    {
        var (channel, device) = Setup(0);

        // Count=2 让 PointRef.IsArray 为真（BACnet 对象没声明过数组，但契约层允许，
        // 驱动必须自己拒绝，不能靠「配置里不会出现」来回避）。
        var arrayPoint = new PointRef(
            "av-array",
            AddressText.Format(PointAddress.Object(BacnetConstants.ObjectTypeAnalogValue.ToString(), 3, BacnetConstants.PropertyPresentValue.ToString())),
            DataType.Float, DataFormat.ABCD, 1, Count: 2);

        await using var conn = Open(channel, device);

        var writes = await conn.WriteAsync(new[]
        {
            new WriteCommand(arrayPoint, DataValue.Numbers(DataType.Float, new[] { 1d, 2d })),
        }, t.Ct);

        t.Equal(1, writes.Count, "one result per command");
        t.Ok(!writes[0].Ok, "the array write is refused");
        // Snet 的 6 态 QualityType 没有「Disabled」；本条守卫真正要钉的是「明确拒绝 + 说清原因」，
        // !Ok 与消息已经覆盖。质量码在过渡期折成 Bad（1c 收口 9 态时成为唯一表述）。
        t.Equal(QualityType.Exception, writes[0].Quality, "unsupported array write is reported as a failed write");
        t.Contains(writes[0].Error ?? string.Empty, "array",
            "the reason names the array limitation");
    }

    /// <summary>
    /// 读数组元素：地址带索引时，请求要带 [2] 索引，回包索引必须与请求一致。
    /// 元素值故意与「整段属性」不同，读错层就会拿到别的数。
    /// </summary>
    private static Task ReadArrayElement(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            // 索引 2 上放 7.5；索引 1 放 1.0，读错索引能立刻分辨。
            model.SetElement(BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyPresentValue, 1, DataValue.Number(DataType.Float, 1), DataType.Float);
            model.SetElement(BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyPresentValue, 2, DataValue.Number(DataType.Float, 7.5), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var point = PointAt("pv2", BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyPresentValue, DataType.Float, arrayIndex: 2);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample");
            t.Equal(QualityType.Normal, samples[0].Quality, $"read succeeded ({samples[0].Error})");
            t.Close(7.5, samples[0].Value!.AsNumber(), 1e-6, "the addressed element, not the sibling or the array");
        });
    }

    /// <summary>
    /// 写数组元素并带写优先级：地址里的索引要进请求的 [2]，优先级要进 [4]。
    /// 从站落盘后，「写到哪个元素」「优先级是多少」都必须被如实记录。
    /// </summary>
    private static Task WriteArrayElementAndPriority(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.SetElement(BacnetConstants.ObjectTypeAnalogOutput, 2,
                BacnetConstants.PropertyPresentValue, 2, DataValue.Number(DataType.Float, 1), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var point = PointAt("out2", BacnetConstants.ObjectTypeAnalogOutput, 2,
                BacnetConstants.PropertyPresentValue, DataType.Float, arrayIndex: 2, writePriority: 8);

            await using var conn = Open(channel, device);

            var writes = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Number(DataType.Float, 1.5)),
            }, t.Ct);

            t.Equal(1, writes.Count, "one result");
            t.Ok(writes[0].Ok, $"write accepted ({writes[0].Error})");

            t.Equal(2, model.LastWriteArrayIndex, "the slave saw the element index");
            t.Equal(8, model.LastWritePriority, "the slave saw the write priority");

            t.Ok(model.TryGet(BacnetConstants.ObjectTypeAnalogOutput, 2,
                BacnetConstants.PropertyPresentValue, 2, out var stored), "the element was stored");
            t.Equal("443FC00000", Convert.ToHexString(stored), "real 1.5 at element 2");

            // 回读用不带优先级的点：写点带第 6 段，读它会被当成点表错误（见 read_with_priority_is_rejected）。
            var readPoint = PointAt("out2-read", BacnetConstants.ObjectTypeAnalogOutput, 2,
                BacnetConstants.PropertyPresentValue, DataType.Float, arrayIndex: 2);
            var samples = await conn.ReadAsync(new[] { readPoint }, t.Ct);
            t.Equal(QualityType.Normal, samples[0].Quality, $"read back ({samples[0].Error})");
            t.Close(1.5, samples[0].Value!.AsNumber(), 1e-6, "read back the written element");
        });
    }

    /// <summary>
    /// 读点带写优先级是点表错误：优先级只对写有意义，读时出现说明地址段落配错了。
    /// 必须逐点拒绝为地址错误，而不是把第 6 段当索引发出去。
    /// </summary>
    private static async Task ReadWithPriorityIsRejected(TestContext t)
    {
        var (channel, device) = Setup(0);
        var point = PointAt("pv-prio", BacnetConstants.ObjectTypeAnalogInput, 1,
            BacnetConstants.PropertyPresentValue, DataType.Float, writePriority: 8);

        // 拒绝发生在建链路/发帧之前（纯构造），不需要 UDP 服务器。
        await using var conn = Open(channel, device);
        var samples = await conn.ReadAsync(new[] { point }, t.Ct);

        t.Equal(1, samples.Count, "the failing point still yields a sample");
        t.Equal(QualityType.DataTypeError, samples[0].Quality, "a read priority is an address problem");
        t.Ok(samples[0].Value is null, "a bad sample carries no value");
        t.Contains(samples[0].Error ?? string.Empty, "priority",
            "the reason names the write-priority segment");
    }

    /// <summary>
    /// 声明为数组（Count&gt;1）却又带元素索引：两者对「要几个值」的说法自相矛盾。
    /// 必须逐点拒绝为地址错误，而不是猜一个（读整段或读第一个元素）把错值标成正常。
    /// </summary>
    private static async Task ArrayPointWithIndexIsRejected(TestContext t)
    {
        var (channel, device) = Setup(0);
        var point = new PointRef(
            "arr-with-index",
            AddressText.Format(PointAddress.Object(
                BacnetConstants.ObjectTypeAnalogInput.ToString(), 1,
                BacnetConstants.PropertyPresentValue.ToString(), propIndex: 2)),
            DataType.Float, DataFormat.ABCD, 1, Count: 2);

        await using var conn = Open(channel, device);
        var samples = await conn.ReadAsync(new[] { point }, t.Ct);

        t.Equal(1, samples.Count, "the failing point still yields a sample");
        t.Equal(QualityType.DataTypeError, samples[0].Quality, "an array point with an index is an address problem");
        t.Ok(samples[0].Value is null, "a bad sample carries no value");
        t.Contains(samples[0].Error ?? string.Empty, "element index",
            "the reason explains the array/index contradiction");
    }

    /// <summary>同对象两个属性合并成一条 RPM：请求数增量应为 1。</summary>
    private static Task RpmReadsMultiplePropertiesInOneRequest(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 21.5), DataType.Float);
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyEventState,
                DataValue.Number(DataType.UInt16, 0), DataType.UInt16);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var points = new[]
            {
                Point("pv", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyPresentValue, DataType.Float),
                Point("event", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyEventState, DataType.UInt16),
            };

            await using var conn = Open(channel, device);

            var before = model.RequestCount;
            var samples = await conn.ReadAsync(points, t.Ct);
            var delta = model.RequestCount - before;

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(2, samples.Count, "one sample per point");
            t.Close(21.5, byId["pv"].Value!.AsNumber(), 1e-6, "present-value in the batch");
            t.Equal(0, byId["event"].Value!.AsNumber(), "event-state in the batch");
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality");

            t.Equal(1, delta, "two properties read with a single ReadPropertyMultiple request");
        });
    }

    /// <summary>一个属性坏、另一个好：批量读不能把整组拖下水。</summary>
    private static Task RpmPartialFailureMarksOnlyThatPoint(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 21.5), DataType.Float);
            // event-state 故意不种：RPM 里该属性回 [5] 错误，另一个属性仍正常。

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var points = new[]
            {
                Point("pv", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyPresentValue, DataType.Float),
                Point("event", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyEventState, DataType.UInt16),
            };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(QualityType.Normal, byId["pv"].Quality, "the good property is unaffected");
            t.Close(21.5, byId["pv"].Value!.AsNumber(), 1e-6, "good property value");

            t.Equal(QualityType.DataTypeError, byId["event"].Quality, "the missing property is an address problem");
            t.Ok(byId["event"].Value is null, "the failed property carries no value");
            t.Contains(byId["event"].Error ?? string.Empty, "unknown-property",
                "the per-property error is preserved");
        });
    }

    /// <summary>设备 Reject、rpm=auto：回退到逐点 ReadProperty，两点仍成功；增量 = 1+2。</summary>
    private static Task RpmFallsBackWhenDeviceRejects(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel { RejectReadPropertyMultiple = true };
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 21.5), DataType.Float);
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyEventState,
                DataValue.Number(DataType.UInt16, 0), DataType.UInt16);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port, new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["rpm"] = "auto",
            });
            var points = new[]
            {
                Point("pv", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyPresentValue, DataType.Float),
                Point("event", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyEventState, DataType.UInt16),
            };

            await using var conn = Open(channel, device);

            var before = model.RequestCount;
            var samples = await conn.ReadAsync(points, t.Ct);
            var delta = model.RequestCount - before;

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} reads after falling back");
            t.Close(21.5, byId["pv"].Value!.AsNumber(), 1e-6, "present-value after fallback");
            t.Equal(0, byId["event"].Value!.AsNumber(), "event-state after fallback");

            t.Ok(delta >= 3, $"the driver retried with ReadProperty after the reject ({delta} request(s))");
        });
    }

    /// <summary>rpm=require 且设备 Reject：不回退，逐点失败；增量只有 1。</summary>
    private static Task RpmRequireDoesNotFallBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel { RejectReadPropertyMultiple = true };
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 21.5), DataType.Float);
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyEventState,
                DataValue.Number(DataType.UInt16, 0), DataType.UInt16);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port, new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["rpm"] = "require",
            });
            var points = new[]
            {
                Point("pv", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyPresentValue, DataType.Float),
                Point("event", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyEventState, DataType.UInt16),
            };

            await using var conn = Open(channel, device);

            var before = model.RequestCount;
            var samples = await conn.ReadAsync(points, t.Ct);
            var delta = model.RequestCount - before;

            foreach (var s in samples) t.Equal(QualityType.Exception, s.Quality, $"{s.PointId} fails under rpm=require");
            t.Equal(1, delta, "rpm=require must not fall back to ReadProperty");
        });
    }

    /// <summary>rpm=off：同对象两个属性也逐点读，增量 = 2。</summary>
    private static Task RpmOffUsesReadProperty(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 21.5), DataType.Float);
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyEventState,
                DataValue.Number(DataType.UInt16, 0), DataType.UInt16);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port, new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["rpm"] = "off",
            });
            var points = new[]
            {
                Point("pv", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyPresentValue, DataType.Float),
                Point("event", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyEventState, DataType.UInt16),
            };

            await using var conn = Open(channel, device);

            var before = model.RequestCount;
            var samples = await conn.ReadAsync(points, t.Ct);
            var delta = model.RequestCount - before;

            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} reads after rpm=off");
            t.Equal(2, delta, "rpm=off uses one ReadProperty per point");
        });
    }

    /// <summary>同对象 20 个属性仍应在 APDU 预算内合并成一条 RPM（不是 20 条）。</summary>
    private static Task RpmChunksLargeRequest(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            var points = new List<PointRef>();
            for (var property = 0; property < 20; property++)
            {
                model.Set(BacnetConstants.ObjectTypeAnalogValue, 7, property,
                    DataValue.Number(DataType.UInt16, property), DataType.UInt16);
                points.Add(Point($"p{property}", BacnetConstants.ObjectTypeAnalogValue, 7, property, DataType.UInt16));
            }

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            await using var conn = Open(channel, device);

            var before = model.RequestCount;
            var samples = await conn.ReadAsync(points, t.Ct);
            var delta = model.RequestCount - before;

            t.Equal(20, samples.Count, "one sample per property");
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} read in the batch");
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(19, byId["p19"].Value!.AsNumber(), "the last property is present");
            t.Equal(1, delta, "20 properties fit in a single ReadPropertyMultiple request");
        });
    }

    private static async Task RpmInvalidAddressIsPointError(TestContext t)
    {
        var (channel, device) = Setup(0);
        var point = new PointRef("bad-address", "not-an-object-address", DataType.Float, DataFormat.ABCD, 1);
        await using var conn = Open(channel, device);

        var samples = await conn.ReadAsync(new[] { point }, t.Ct);

        t.Equal(1, samples.Count, "the invalid point still yields a sample");
        t.Equal(QualityType.DataTypeError, samples[0].Quality, "invalid BACnet address is a point error");
        t.Ok(samples[0].Value is null, "invalid point carries no value");
    }

    private static Task SegmentedResponseReassembles(TestContext t)
    {
        return RunAsync(async () =>
        {
            var text = new string('S', 1200);
            var model = new BacnetSlaveModel
            {
                ForceSegmentation = true,
                SegmentPayloadBytes = 200,
            };
            model.Set(BacnetConstants.ObjectTypeAnalogValue, 9, BacnetConstants.PropertyObjectName,
                DataValue.String(text), DataType.String);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var point = Point("long-name", BacnetConstants.ObjectTypeAnalogValue, 9,
                BacnetConstants.PropertyObjectName, DataType.String);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, $"the segmented string read ({samples[0].Error})");
            t.Equal(text, samples[0].Value!.Text, "all characters survive segment reassembly");
            t.Ok(model.SegmentAckCount > 0, "the slave received SegmentACK");
        });
    }

    private static Task SegmentedResponseTimeoutDoesNotHang(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel
            {
                ForceSegmentation = true,
                SegmentPayloadBytes = 200,
                StopAfterFirstSegment = true,
            };
            model.Set(BacnetConstants.ObjectTypeAnalogValue, 9, BacnetConstants.PropertyObjectName,
                DataValue.String(new string('T', 1200)), DataType.String);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var point = Point("incomplete-name", BacnetConstants.ObjectTypeAnalogValue, 9,
                BacnetConstants.PropertyObjectName, DataType.String);

            await using var conn = Open(channel, device);
            var clock = System.Diagnostics.Stopwatch.StartNew();
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);
            clock.Stop();

            t.Equal(QualityType.Exception, samples[0].Quality,
                "an incomplete segmented response is a failed sample, not a truncated good value");
            t.Ok(clock.Elapsed < TimeSpan.FromSeconds(5),
                $"the incomplete response times out instead of hanging ({clock.ElapsedMilliseconds}ms)");
            t.Ok(model.SegmentAckCount > 0,
                "the first segment was accepted and acknowledged before the timeout");
        });
    }

    private static Task CovSubscriptionDeliversInitialAndUpdate(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 1), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);
            var (channel, device) = Setup(server.Port);
            var point = Point("cov-pv", BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyPresentValue, DataType.Float);
            var samples = System.Threading.Channels.Channel.CreateUnbounded<RawSample>();

            await using var conn = Open(channel, device);
            await using var subscription = await conn.SubscribeAsync(new[] { point }, sample =>
            {
                samples.Writer.TryWrite(sample);
                return ValueTask.CompletedTask;
            }, t.Ct);

            var initial = await ReadCovSampleAsync(samples.Reader, t.Ct);
            t.Equal("cov-pv", initial.PointId, "the initial notification maps to the point id");
            t.Equal(QualityType.Normal, initial.Quality, "initial COV quality");
            t.Close(1, initial.Value!.AsNumber(), 1e-6, "initial COV value");

            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 2), DataType.Float);
            await server.PublishCov(BacnetConstants.ObjectTypeAnalogInput, 1);

            var update = await ReadCovSampleAsync(samples.Reader, t.Ct);
            t.Equal(QualityType.Normal, update.Quality, "updated COV quality");
            t.Close(2, update.Value!.AsNumber(), 1e-6, "updated COV value");
        });
    }

    private static Task CovUnsubscribeStopsNotifications(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 1), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);
            var (channel, device) = Setup(server.Port);
            var point = Point("cov-pv", BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyPresentValue, DataType.Float);
            var samples = System.Threading.Channels.Channel.CreateUnbounded<RawSample>();

            await using var conn = Open(channel, device);
            var subscription = await conn.SubscribeAsync(new[] { point }, sample =>
            {
                samples.Writer.TryWrite(sample);
                return ValueTask.CompletedTask;
            }, t.Ct);
            _ = await ReadCovSampleAsync(samples.Reader, t.Ct); // consume initial notification

            await subscription.DisposeAsync();
            await server.PublishCovToLastEndpoint(BacnetConstants.ObjectTypeAnalogInput, 1);
            await Task.Delay(300, t.Ct);

            t.Ok(!samples.Reader.TryRead(out _),
                "a late notification is ignored after unsubscribe has cleared the driver state");

            await using var replacement = await conn.SubscribeAsync(new[] { point }, sample =>
            {
                samples.Writer.TryWrite(sample);
                return ValueTask.CompletedTask;
            }, t.Ct);
            _ = await ReadCovSampleAsync(samples.Reader, t.Ct);
        });
    }

    private static Task CovNotificationIgnoresOtherSubscriber(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 1), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);
            var (channel, device) = Setup(server.Port);
            var point = Point("cov-pv", BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyPresentValue, DataType.Float);
            var samples = System.Threading.Channels.Channel.CreateUnbounded<RawSample>();

            await using var conn = Open(channel, device);
            await using var subscription = await conn.SubscribeAsync(new[] { point }, sample =>
            {
                samples.Writer.TryWrite(sample);
                return ValueTask.CompletedTask;
            }, t.Ct);
            _ = await ReadCovSampleAsync(samples.Reader, t.Ct); // consume correctly addressed initial notification

            await server.PublishCov(BacnetConstants.ObjectTypeAnalogInput, 1, subscriberProcessIdOverride: 99);
            await Task.Delay(300, t.Ct);

            t.Ok(!samples.Reader.TryRead(out _), "a notification for another subscriber is ignored");
        });
    }

    private static Task CovSubscribeTwiceIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 1), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);
            var (channel, device) = Setup(server.Port);
            var point = Point("cov-pv", BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyPresentValue, DataType.Float);
            var samples = System.Threading.Channels.Channel.CreateUnbounded<RawSample>();

            await using var conn = Open(channel, device);
            await using var subscription = await conn.SubscribeAsync(new[] { point }, sample =>
            {
                samples.Writer.TryWrite(sample);
                return ValueTask.CompletedTask;
            }, t.Ct);
            _ = await ReadCovSampleAsync(samples.Reader, t.Ct);

            await t.ThrowsAsync<DriverException>(
                () => conn.SubscribeAsync(new[] { point }, _ => ValueTask.CompletedTask, t.Ct),
                "a second active COV subscription is rejected");
        });
    }

    private static Task CovSubscribeFailureRollsBackPartial(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 1), DataType.Float);
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 2, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 2), DataType.Float);
            model.RejectSubscribeCovFor =
                new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 2);

            await using var server = BacnetUdpSlaveServer.Start(model);
            var (channel, device) = Setup(server.Port);
            var points = new[]
            {
                Point("cov-1", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyPresentValue, DataType.Float),
                Point("cov-2", BacnetConstants.ObjectTypeAnalogInput, 2,
                    BacnetConstants.PropertyPresentValue, DataType.Float),
            };

            await using var conn = Open(channel, device);
            await t.ThrowsAsync<DriverException>(
                () => conn.SubscribeAsync(points, _ => ValueTask.CompletedTask, t.Ct),
                "a failed object subscription fails the whole operation");

            t.Equal(0, model.CovSubscriptionCount,
                "the successful first object was unsubscribed during rollback");
        });
    }

    private static async Task<RawSample> ReadCovSampleAsync(
        System.Threading.Channels.ChannelReader<RawSample> reader, CancellationToken ct)
        => await reader.ReadAsync(ct).AsTask().WaitAsync(TimeSpan.FromSeconds(3), ct);

    private static Task UnknownObjectIsAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            // 只放 analog-input:1，点位却指向 99：从站回 unknown-object。
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 1), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);
            var point = Point("typo", BacnetConstants.ObjectTypeAnalogInput, 99,
                BacnetConstants.PropertyPresentValue, DataType.Float);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "the failing point still yields a sample");
            // 点表写错与链路故障必须分开：前者重试无意义，后者才该熔断。
            t.Equal(QualityType.DataTypeError, samples[0].Quality,
                "an unknown object is a configuration problem, not a comm problem");
            t.Ok(samples[0].Value is null, "a bad sample carries no value");
            t.Contains(samples[0].Error ?? string.Empty, "unknown-object", "the device's reason is preserved");
        });
    }

    private static Task UnknownPropertyIsAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 1), DataType.Float);

            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port);

            // 对象存在，但属性 36（event-state）没配。
            var point = Point("event", BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyEventState, DataType.UInt16);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(QualityType.DataTypeError, samples[0].Quality, "an unknown property is an address problem");
            t.Contains(samples[0].Error ?? string.Empty, "unknown-property", "the reason is preserved");
        });
    }

    private static Task SilentDeviceTimesOut(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 端口开着但没人回：模拟「IP 通、设备不在」这种最常见的误判场景。
            var socket = new System.Net.Sockets.UdpClient(new System.Net.IPEndPoint(
                System.Net.IPAddress.Loopback, 0));
            var port = ((System.Net.IPEndPoint)socket.Client.LocalEndPoint!).Port;

            try
            {
                var (channel, device) = Setup(port);
                await using var conn = Open(channel, device);

                var point = Point("dead", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyPresentValue, DataType.Float);

                var clock = System.Diagnostics.Stopwatch.StartNew();
                var samples = await conn.ReadAsync(new[] { point }, t.Ct);
                clock.Stop();

                t.Equal(1, samples.Count, "one sample");
                // 读请求超时是链路级失败：DaqSession 把 Status=false 统一折成 Bad，
                // 而不是保留 9 态的 Timeout。
                t.Equal(QualityType.Exception, samples[0].Quality, "a silent device yields no value");
                t.Ok(clock.Elapsed < TimeSpan.FromSeconds(5),
                    $"the read returned in {clock.ElapsedMilliseconds}ms instead of hanging");
            }
            finally
            {
                socket.Dispose();
            }
        });
    }

    /// <summary>
    /// 「所有点位都栽在链路级」与「个别点位是坏值」必须是两种结果：前者这一轮读根本
    /// 没发生，要返回 <c>Status=false</c> 交上层重试/熔断；后者保留成功信封与逐点质量。
    /// <see cref="DaqSession"/> 把 <c>Status=false</c> 统一折成 <c>Bad</c>，从这个视角看不出
    /// 两者的区别，所以这里直接调 <see cref="BacnetDaq.ReadAsync"/>，钉住这条分支。
    /// </summary>
    private static Task AllPointsDownIsALinkFailure(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 端口开着但没人回：整条链路上每个点位都会超时。
            var socket = new System.Net.Sockets.UdpClient(new System.Net.IPEndPoint(
                System.Net.IPAddress.Loopback, 0));
            var port = ((System.Net.IPEndPoint)socket.Client.LocalEndPoint!).Port;
            BacnetDaq? daq = null;

            try
            {
                var (channel, device) = Setup(port);
                daq = (BacnetDaq)BacnetDaq.InstanceAsync(BacnetBasics.From(device, channel))
                    .GetAwaiter().GetResult();

                var point = Point("dead", BacnetConstants.ObjectTypeAnalogInput, 1,
                    BacnetConstants.PropertyPresentValue, DataType.Float);
                var address = new SnetData.Address
                {
                    AddressArray =
                    {
                        new SnetData.AddressDetails
                        {
                            AddressName = "dead",
                            AddressExtendParam = point,
                        },
                    },
                };

                var result = await daq.ReadAsync(address, t.Ct);

                t.Ok(!result.Status,
                    "a read with no reachable device is a link failure, not per-point bad values " +
                    $"({result.Message})");
                t.Ok(result.ResultData is null, "a link failure carries no per-point values");
            }
            finally
            {
                // 单例池里的实例常驻：这条用例不等 DaqSession 收尾，得自己把流关掉。
                if (daq is not null) await daq.OffAsync().ConfigureAwait(false);
                socket.Dispose();
            }
        });
    }

    private static Task StrayResponseIsNotTaken(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 从站先故意回一条 invoke-id 不对的响应，再回正确的。
            // 驱动若只看「收到了一条 ComplexAck」，就会把前一条的值当成这个点位的值——
            // 而质量仍然是 good，现场极难发现。
            var model = new BacnetSlaveModel();
            model.Set(BacnetConstants.ObjectTypeAnalogInput, 1, BacnetConstants.PropertyPresentValue,
                DataValue.Number(DataType.Float, 77.5), DataType.Float);

            await using var server = new StrayingServer(model, strayInvokeId: 200);

            var (channel, device) = Setup(server.Port);
            var point = Point("value", BacnetConstants.ObjectTypeAnalogInput, 1,
                BacnetConstants.PropertyPresentValue, DataType.Float);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample");
            t.Equal(QualityType.Normal, samples[0].Quality, $"the real response was used ({samples[0].Error})");
            t.Close(77.5, samples[0].Value!.AsNumber(), 1e-6,
                "the value came from the matching response, not the stray one");
            t.Equal(1, server.StraySent, "the stray response was actually sent");
        });
    }

    private static Task ProbeWithWrongInstance(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 同网段常有多台设备。配置里指定了实例号，就要核对——回错一台同样是「通」。
            var model = new BacnetSlaveModel { DeviceInstance = 1001 };
            await using var server = BacnetUdpSlaveServer.Start(model);

            var (channel, device) = Setup(server.Port, new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["deviceInstance"] = "9999",
            });

            await using var conn = Open(channel, device);

            var ex = await t.ThrowsAsync<DriverException>(
                () => conn.ProbeAsync(t.Ct), "the wrong device does not satisfy the probe");
            // 新链路经 DaqSession.ProbeAsync：OnAsync 返回失败（探活超时）时统一折成 Connection
            // ——它仍是链路级错误，而不是协议/配置错误；消息里保留期望的实例号。
            t.Equal((int)ErrorKind.Connection, (int)ex.Kind, "it reports a link failure, not a protocol error");
            t.Contains(ex.Message, "9999", "the message names the expected instance");
        });
    }

    private static Task DeviceInstanceOutOfRangeIsRejected(TestContext t)
    {
        const int maxInstance = 0x3FFFFF; // 与 BacnetObjectId.MaxInstance 一致：22 位

        // 越界：比上限大 1，必须被拒，且消息点名是哪个标签、给出合法范围。
        var overMax = Setup(0, new Dictionary<string, string>(StringComparer.Ordinal)
        {
            ["deviceInstance"] = (maxInstance + 1).ToString(),
        });
        var overEx = t.Throws<DriverException>(() => Open(overMax.Channel, overMax.Device),
            "deviceInstance 越界被拒");
        t.Equal(ErrorKind.Unsupported, overEx.Kind, "越界标签报 Unsupported，不当成通讯故障");
        t.Contains(overEx.Message, "labels.deviceInstance", "消息点名是哪个标签");
        // 下界 -1 是「没配」哨兵，上界是 22 位实例号上限；消息把整个合法区间都给出。
        t.Contains(overEx.Message, $"-1..{maxInstance}", "消息给出合法范围");

        // 非数字也要明确报错，而不是被当成「没配」静默跳过核对。
        var notNumber = Setup(0, new Dictionary<string, string>(StringComparer.Ordinal)
        {
            ["deviceInstance"] = "abc",
        });
        var nnEx = t.Throws<DriverException>(() => Open(notNumber.Channel, notNumber.Device),
            "非数字 deviceInstance 被拒");
        t.Contains(nnEx.Message, "labels.deviceInstance", "非数字也点名标签");

        // -1 是「没配、不核对」的哨兵值，必须被接受；上限本身也合法。
        foreach (var ok in new[] { "-1", maxInstance.ToString(), "0", "2002" })
        {
            var (ch, dev) = Setup(0, new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["deviceInstance"] = ok,
            });
            t.Ok(Open(ch, dev) is not null, $"deviceInstance={ok} 应被接受");
        }

        return Task.CompletedTask;
    }

    /// <summary>
    /// 会先发一条「invoke-id 不匹配」响应的从站。
    ///
    /// 这是真实 UDP 链路上会发生的事：上一条请求超时了，它的响应晚到。用它做故障注入，
    /// 验证驱动是按 invoke-id 配对，而不是「收到什么就用什么」。
    /// </summary>
    private sealed class StrayingServer : IAsyncDisposable
    {
        private readonly BacnetSlaveModel _model;
        private readonly byte _strayInvokeId;
        private readonly System.Net.Sockets.UdpClient _socket;
        private readonly CancellationTokenSource _cts = new();
        private readonly Task _loop;

        public StrayingServer(BacnetSlaveModel model, byte strayInvokeId)
        {
            _model = model;
            _strayInvokeId = strayInvokeId;
            _socket = new System.Net.Sockets.UdpClient(new System.Net.IPEndPoint(
                System.Net.IPAddress.Loopback, 0));
            Port = ((System.Net.IPEndPoint)_socket.Client.LocalEndPoint!).Port;
            _loop = Task.Run(() => ServeAsync(_cts.Token));
        }

        public int Port { get; }

        public int StraySent { get; private set; }

        private async Task ServeAsync(CancellationToken ct)
        {
            while (!ct.IsCancellationRequested)
            {
                System.Net.Sockets.UdpReceiveResult received;
                try
                {
                    received = await _socket.ReceiveAsync(ct).ConfigureAwait(false);
                }
                catch (OperationCanceledException) { return; }
                catch (ObjectDisposedException) { return; }
                catch (System.Net.Sockets.SocketException) { continue; }

                try
                {
                    var apdu = BacnetFrame.Payload(received.Buffer);
                    if (apdu.IsEmpty) continue;

                    if ((apdu[0] & 0xF0) == BacnetConstants.ApduConfirmedRequest
                        && apdu.Length >= 4
                        && apdu[3] == BacnetConstants.ServiceReadProperty)
                    {
                        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);

                        // 1) 一条值完全不同的「迟到响应」，invoke-id 故意不对。
                        var strayValue = BacnetTags.EncodeValue(
                            DataValue.Number(DataType.Float, -1), DataType.Float);
                        var stray = BacnetFrame.Build(
                            BacnetApdu.BuildReadPropertyAck(_strayInvokeId, id,
                                BacnetConstants.PropertyPresentValue, strayValue),
                            broadcast: false);

                        await _socket.SendAsync(stray, received.RemoteEndPoint, ct).ConfigureAwait(false);
                        StraySent++;

                        // 2) 再回正确的那条。
                        var reply = BacnetSlaveHandler.Handle(_model, received.Buffer, out _);
                        if (reply is not null)
                            await _socket.SendAsync(reply, received.RemoteEndPoint, ct).ConfigureAwait(false);
                        continue;
                    }

                    var other = BacnetSlaveHandler.Handle(_model, received.Buffer, out _);
                    if (other is not null)
                        await _socket.SendAsync(other, received.RemoteEndPoint, ct).ConfigureAwait(false);
                }
                catch (Exception)
                {
                    // 故障注入夹具：坏包丢弃。
                }
            }
        }

        public async ValueTask DisposeAsync()
        {
            await _cts.CancelAsync().ConfigureAwait(false);
            _socket.Dispose();
            try { await _loop.ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
            _cts.Dispose();
        }
    }

    private static Task RunAsync(Func<Task> body) => body();
}
