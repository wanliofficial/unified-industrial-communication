using System.Diagnostics;
using System.Text;
using Microsoft.Extensions.Logging.Abstractions;
using Uic.Codec.Mqtt;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mqtt;

namespace Uic.Tests;

/// <summary>
/// MQTT 南向订阅驱动的验收（Snet <c>IDaq</c> 形态）。
///
/// 取值规则（JSON 字段、类型转换、质量归属）是纯函数，不依赖网络；订阅与重连用测试内的
/// 最小 <see cref="FakeMqttBroker"/> 走真回环。驱动由 <see cref="MqttFactory"/> 经单例池
/// 取实例，与 Modbus/S7/Bacnet/OPC UA 的迁移同一条路径。
///
/// 1b 迁移改变了质量的对外取值（Snet 只有 6 态 QualityType，旧模型的 Stale 收敛到
/// Exception），因此过期/未收到/坏报文三类用例断言的是收敛后的语义，而不是旧枚举值。
/// </summary>
internal static class MqttDriverTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mqtt/topic_matcher_follows_wildcard_rules", TopicMatcherFollowsWildcardRules));
        tests.Add(new TestCase("mqtt/payload_decodes_fields_and_types", PayloadDecodesFieldsAndTypes));
        tests.Add(new TestCase("mqtt/options_from_channel_and_labels", OptionsFromChannelAndLabels));
        tests.Add(new TestCase("mqtt/options_reject_credentials", OptionsRejectCredentials));
        tests.Add(new TestCase("mqtt/options_reject_out_of_range_labels", OptionsRejectOutOfRangeLabels));
        tests.Add(new TestCase("mqtt/driver_is_stale_before_first_message", DriverIsStaleBeforeFirstMessage));
        tests.Add(new TestCase("mqtt/driver_reads_qos1_message_into_cache", DriverReadsQos1MessageIntoCache));
        tests.Add(new TestCase("mqtt/driver_reads_qos0_message_into_cache", DriverReadsQos0MessageIntoCache));
        tests.Add(new TestCase("mqtt/driver_uses_point_field_override", DriverUsesPointFieldOverride));
        tests.Add(new TestCase("mqtt/driver_reports_bad_payload_and_recovers", DriverReportsBadPayloadAndRecovers));
        tests.Add(new TestCase("mqtt/driver_resubscribes_after_broker_drop", DriverResubscribesAfterBrokerDrop));
        tests.Add(new TestCase("mqtt/driver_marks_value_stale_after_window", DriverMarksValueStaleAfterWindow));
        tests.Add(new TestCase("mqtt/driver_stale_ignores_a_clock_jump", DriverStaleIgnoresAClockJump));
        tests.Add(new TestCase("mqtt/driver_probe_fails_when_subscription_rejected", DriverProbeFailsWhenSubscriptionRejected));
        tests.Add(new TestCase("mqtt/driver_rebinds_subscriptions_when_point_table_changes", DriverRebindsSubscriptionsWhenThePointTableChanges));
    }

    // ------------------------------------------------------------------
    // 纯函数
    // ------------------------------------------------------------------

    private static Task TopicMatcherFollowsWildcardRules(TestContext t)
    {
        t.Ok(MqttTopic.Matches("plant/line1/temp", "plant/line1/temp"), "an exact topic matches");
        t.Ok(MqttTopic.Matches("plant/+/temp", "plant/line1/temp"), "+ matches exactly one level");
        t.Ok(!MqttTopic.Matches("plant/+/temp", "plant/a/b/temp"), "+ does not match two levels");
        t.Ok(MqttTopic.Matches("plant/#", "plant"), "# matches zero trailing levels");
        t.Ok(MqttTopic.Matches("plant/#", "plant/a/b"), "# matches any trailing depth");
        t.Ok(!MqttTopic.Matches("plant/+", "plant"), "a level wildcard still needs its level");
        t.Ok(!MqttTopic.Matches("plant/+", "plant/a/b"), "a filter never matches a deeper topic");
        t.Ok(!MqttTopic.Matches("plant/line1/temp", "plant/line1/hum"), "different text does not match");
        t.Ok(!MqttTopic.Matches("plant/Temp", "plant/temp"), "topics are case sensitive");

        t.Ok(MqttTopic.TryValidate("plant/line1/temp", out _), "a plain topic is valid");
        t.Ok(MqttTopic.TryValidate("plant/+/temp", out _), "a single-level wildcard is valid");
        t.Ok(MqttTopic.TryValidate("plant/#", out _), "a trailing multi-level wildcard is valid");

        t.Ok(!MqttTopic.TryValidate("", out var empty) && empty is not null, "an empty filter is rejected");
        t.Ok(!MqttTopic.TryValidate("plant//temp", out var hole) && hole is not null,
            "an empty level is rejected");
        t.Ok(!MqttTopic.TryValidate("plant/#/temp", out var hash) && hash is not null,
            "# must be the last level");
        t.Ok(!MqttTopic.TryValidate("plant/te+mp", out var plus) && plus is not null,
            "+ must be a whole level");

        return Task.CompletedTask;
    }

    private static Task PayloadDecodesFieldsAndTypes(TestContext t)
    {
        var number = Decode("""{"value":21.5}""", DataType.Float64);
        t.Equal(QualityType.Normal, number.Quality, "a matching field is good");
        t.Close(21.5, number.Value!.AsNumber(), 1e-9, "the number survives");

        var nested = Decode("""{"data":{"temp":3}}""", DataType.Int16, field: "data.temp");
        t.Equal(QualityType.Normal, nested.Quality, "a dotted field path descends into objects");
        t.Close(3, nested.Value!.AsNumber(), 1e-9, "the nested number survives");

        var pointer = Decode("""{"data":{"temp":4}}""", DataType.Int16, field: "/data/temp");
        t.Equal(QualityType.Normal, pointer.Quality, "a JSON pointer selects the same node");

        var whole = Decode("42.25", DataType.Float64, field: string.Empty);
        t.Equal(QualityType.Normal, whole.Quality, "an empty field path means the whole payload");
        t.Close(42.25, whole.Value!.AsNumber(), 1e-9, "a bare number payload decodes");

        // 级联网关的载荷就是北向 Sample JSON：值在 value 里，且是 {"type","num"} 信封。
        var envelope = Decode(
            """{"value":{"type":"float64","num":7.5},"quality":"good"}""", DataType.Float64);
        t.Equal(QualityType.Normal, envelope.Quality, "the northbound value envelope is unwrapped");
        t.Close(7.5, envelope.Value!.AsNumber(), 1e-9, "the enveloped number survives");

        var boolean = Decode("""{"value":1}""", DataType.Bool);
        t.Equal(QualityType.Normal, boolean.Quality, "0/1 is accepted as a boolean");
        t.Ok(boolean.Value!.AsBool(), "1 becomes true");

        var text = Decode("""{"value":"hello"}""", DataType.String);
        t.Equal(QualityType.Normal, text.Quality, "a string is accepted");
        t.Equal("hello", text.Value!.Text, "the text survives");

        var array = Decode("""{"value":[1,2,3]}""", DataType.Float64, count: 3);
        t.Equal(QualityType.Normal, array.Quality, "an array payload decodes");
        t.Equal(3, array.Value!.Array?.Count ?? 0, "all elements are present");

        var missing = Decode("""{"other":1}""", DataType.Float64);
        t.Equal(QualityType.DataTypeError, missing.Quality, "a missing field is an address error");

        var notJson = MqttValues.Decode(Encoding.UTF8.GetBytes("not json"), "value", DataType.Float64, 0);
        t.Equal(QualityType.Exception, notJson.Quality, "a non-JSON payload is a bad value");

        var wrongType = Decode("""{"value":"abc"}""", DataType.Float64);
        t.Equal(QualityType.DataTypeError, wrongType.Quality,
            "a payload that cannot be a number is a contract error, not a link error");

        var wrongCount = Decode("""{"value":[1,2]}""", DataType.Float64, count: 3);
        t.Equal(QualityType.DataTypeError, wrongCount.Quality, "array length must match the point");

        return Task.CompletedTask;
    }

    private static MqttValues.DecodeResult Decode(
        string json, DataType type, string field = "value", int count = 0)
        => MqttValues.Decode(Encoding.UTF8.GetBytes(json), field, type, count);

    private static Task OptionsFromChannelAndLabels(TestContext t)
    {
        var (channel, device) = Model("10.0.0.5", 0, new Dictionary<string, string>(StringComparer.Ordinal)
        {
            ["payloadField"] = ".",
            ["qos"] = "0",
            ["staleAfterSeconds"] = "7",
            ["clientId"] = "edge-1",
            ["keepAliveSeconds"] = "15",
            ["reconnectDelayMs"] = "750",
            ["tlsEnabled"] = "true",
            ["tlsCaFile"] = "broker.pem",
            ["tlsInsecureSkipVerify"] = "true",
        });

        var options = MqttConnOptions.From(device, channel);

        t.Equal("10.0.0.5", options.Client.Host, "the channel host is the broker");
        t.Equal(1883, options.Client.Port, "port 0 falls back to 1883");
        t.Equal(string.Empty, options.PayloadField, "'.' means the whole payload");
        t.Equal(0, options.Client.Qos, "the subscribe QoS comes from labels");
        t.Equal(7, options.StaleAfterSeconds, "the freshness window comes from labels");
        t.Equal("edge-1", options.Client.ClientId, "the client id comes from labels");
        t.Equal(15, options.Client.KeepAliveSeconds, "keepalive comes from labels");
        t.Equal(750, options.Client.ReconnectDelayMs, "reconnect delay comes from labels");
        t.Ok(options.Client.Tls.Enabled, "TLS is enabled");
        t.Equal("broker.pem", options.Client.Tls.CaFile, "the CA file is passed through");
        t.Ok(options.Client.Tls.InsecureSkipVerify, "skip-verify is passed through");

        var (plainChannel, plainDevice) = Model("broker.local", 1884);
        var plain = MqttConnOptions.From(plainDevice, plainChannel);
        t.Equal(1884, plain.Client.Port, "an explicit port wins");
        t.Equal("value", plain.PayloadField, "the default field is value");
        t.Equal(1, plain.Client.Qos, "the default QoS is 1");
        t.Equal("uic-meter-1", plain.Client.ClientId, "the default client id includes the device id");
        t.Ok(!plain.Client.Tls.Enabled, "TLS is off by default");

        return Task.CompletedTask;
    }

    private static Task OptionsRejectCredentials(TestContext t)
    {
        var (channel, device) = Model("broker.local", 1883,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["username"] = "ops" });

        var ex = t.Throws<DriverException>(
            () => MqttConnOptions.From(device, channel),
            "southbound credentials are rejected");

        t.Equal(ErrorKind.Unsupported, ex.Kind, "credentials are an unsupported feature");

        var (caChannel, caDevice) = Model("broker.local", 1883,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["tlsCaFile"] = "ca.pem" });

        var ca = t.Throws<DriverException>(
            () => MqttConnOptions.From(caDevice, caChannel),
            "a CA without TLS is rejected instead of ignored");

        t.Equal(ErrorKind.Unsupported, ca.Kind, "an unused CA file is a configuration error");

        return Task.CompletedTask;
    }

    /// <summary>
    /// 设备标签越界（订阅 QoS 填 2、心跳周期填成 4 或 601、重连间隔越界等）必须由驱动明确
    /// 拒绝，而不是被静默截断成另一个合法值或透传给协议层。比如 qos=2 若被吞掉，南向会按
    /// 不存在的 QoS 等级订阅，现象是「订阅登记了但 Broker 那边行为怪」，比当场报错难查得多。
    ///
    /// 这些范围检查由 <see cref="MqttConnOptions"/> 的解析方法（ParseInt/ParseBool）完成，
    /// 是南向配置唯一的守卫（模型校验器不认南向私有标签）。纯构造、不连 Broker，便宜。
    /// </summary>
    private static Task OptionsRejectOutOfRangeLabels(TestContext t)
    {
        // 每条越界标签都点名是哪个、错在哪；消息带范围，运维一眼能定位。
        var badQos = Model("broker.local", 1883,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["qos"] = "2" });
        var qosEx = t.Throws<DriverException>(() => MqttConnOptions.From(badQos.Device, badQos.Channel),
            "qos 越界被拒");
        t.Equal(ErrorKind.Unsupported, qosEx.Kind, "越界标签报 Unsupported，不当成通讯故障");
        t.Contains(qosEx.Message, "labels.qos", "消息点名是哪个标签");
        t.Contains(qosEx.Message, "0..1", "消息给出合法范围");

        var badKeep = Model("broker.local", 1883,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["keepAliveSeconds"] = "4" });
        var keepEx = t.Throws<DriverException>(() => MqttConnOptions.From(badKeep.Device, badKeep.Channel),
            "keepAlive 越界被拒");
        t.Contains(keepEx.Message, "labels.keepAliveSeconds", "keepAlive 越界点名");
        t.Contains(keepEx.Message, "5..600", "keepAlive 合法范围");

        var badReconnect = Model("broker.local", 1883,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["reconnectDelayMs"] = "499" });
        var reconnectEx = t.Throws<DriverException>(() => MqttConnOptions.From(badReconnect.Device, badReconnect.Channel),
            "reconnect 越界被拒");
        t.Contains(reconnectEx.Message, "labels.reconnectDelayMs", "reconnect 越界点名");
        t.Contains(reconnectEx.Message, "500..300000", "reconnect 合法范围");

        var badStale = Model("broker.local", 1883,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["staleAfterSeconds"] = "-1" });
        var staleEx = t.Throws<DriverException>(() => MqttConnOptions.From(badStale.Device, badStale.Channel),
            "staleAfter 越界被拒");
        t.Contains(staleEx.Message, "labels.staleAfterSeconds", "staleAfter 越界点名");
        t.Contains(staleEx.Message, "0..86400", "staleAfter 合法范围");

        // 布尔标签不是 true/false 也要明确报错，而不是被当成 false 静默忽略。
        var badBool = Model("broker.local", 1883,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["tlsEnabled"] = "maybe" });
        var boolEx = t.Throws<DriverException>(() => MqttConnOptions.From(badBool.Device, badBool.Channel),
            "非布尔 tlsEnabled 被拒");
        t.Contains(boolEx.Message, "labels.tlsEnabled", "非布尔点名");
        t.Contains(boolEx.Message, "true or false", "消息说明要布尔值");

        // 边界值本身合法：构造不应抛（From 只算参数，不连 Broker）。
        foreach (var (qos, keep, reconnect, stale) in new[]
                 {
                     (0, 5, 500, 0),
                     (1, 600, 300_000, 86_400),
                 })
        {
            var labels = new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["qos"] = qos.ToString(),
                ["keepAliveSeconds"] = keep.ToString(),
                ["reconnectDelayMs"] = reconnect.ToString(),
                ["staleAfterSeconds"] = stale.ToString(),
            };
            var (ch, dev) = Model("broker.local", 1883, labels);
            var options = MqttConnOptions.From(dev, ch);
            t.Equal(qos, options.Client.Qos, $"qos={qos} 边界值应被接受");
            t.Equal(keep, options.Client.KeepAliveSeconds, $"keepAlive={keep} 边界值应被接受");
            t.Equal(reconnect, options.Client.ReconnectDelayMs, $"reconnect={reconnect} 边界值应被接受");
            t.Equal(stale, options.StaleAfterSeconds, $"staleAfter={stale} 边界值应被接受");
        }

        return Task.CompletedTask;
    }

    // ------------------------------------------------------------------
    // 回环
    // ------------------------------------------------------------------

    private static async Task DriverIsStaleBeforeFirstMessage(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var (daq, device, point) = Connect(t, broker.Port);

        await using (daq)
        {
            var session = new DaqSession(daq, MqttConnOptions.Protocol);
            await session.ProbeAsync(t.Ct);

            var sample = await ReadOneAsync(session, device, point);
            t.Equal(QualityType.Exception, sample.Quality,
                "no message yet is a data-side problem (Snet Exception), not a link fault");
            t.Ok(sample.Value is null, "a stale point carries no invented value");
            t.Ok(sample.Error is not null, "the reason is reported");
        }
    }

    private static async Task DriverReadsQos1MessageIntoCache(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var (daq, device, point) = Connect(t, broker.Port);

        await using (daq)
        {
            var session = new DaqSession(daq, MqttConnOptions.Protocol);
            await session.ProbeAsync(t.Ct);

            await broker.PublishToClientAsync("plant/line1/temp", """{"value":21.5}""", qos: 1);

            var sample = await WaitForQualityAsync(t, session, device, point, QualityType.Normal);
            t.Close(21.5, sample.Value!.AsNumber(), 1e-9, "the published value reaches the point");
            t.Ok(sample.DeviceTime is not null, "the receive time is exposed as the device time");
        }
    }

    private static async Task DriverReadsQos0MessageIntoCache(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var (daq, device, point) = Connect(
            t, broker.Port, new Dictionary<string, string>(StringComparer.Ordinal) { ["qos"] = "0" });

        await using (daq)
        {
            var session = new DaqSession(daq, MqttConnOptions.Protocol);
            await session.ProbeAsync(t.Ct);

            await broker.PublishToClientAsync("plant/line1/temp", """{"value":8}""", qos: 0);

            var sample = await WaitForQualityAsync(t, session, device, point, QualityType.Normal);
            t.Close(8, sample.Value!.AsNumber(), 1e-9, "a QoS0 message is collected too");
        }
    }

    private static async Task DriverUsesPointFieldOverride(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var (daq, device, point) = Connect(
            t, broker.Port,
            labels: new Dictionary<string, string>(StringComparer.Ordinal) { ["payloadField"] = "value" },
            field: "data.temp");

        await using (daq)
        {
            var session = new DaqSession(daq, MqttConnOptions.Protocol);
            await session.ProbeAsync(t.Ct);

            await broker.PublishToClientAsync("plant/line1/temp", """{"value":1,"data":{"temp":9}}""", qos: 1);

            var sample = await WaitForQualityAsync(t, session, device, point, QualityType.Normal);
            t.Close(9, sample.Value!.AsNumber(), 1e-9, "address.property overrides the device field");
        }
    }

    private static async Task DriverReportsBadPayloadAndRecovers(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var (daq, device, point) = Connect(t, broker.Port);

        await using (daq)
        {
            var session = new DaqSession(daq, MqttConnOptions.Protocol);
            await session.ProbeAsync(t.Ct);

            await broker.PublishToClientAsync("plant/line1/temp", "not json", qos: 1);
            // 不能只等 QualityType.Exception：上线后还没收到报文时读到的也是 Bad，两者必须靠原因区分。
            var bad = await WaitForErrorAsync(t, session, device, point, "not valid JSON");
            t.Equal(QualityType.Exception, bad.Quality, "a broken payload is a data-side problem (Snet Exception)");
            t.Ok(bad.Value is null, "a broken payload does not keep a made-up value");

            // 字段缺失是点表与发布方的契约问题（DataTypeError），与链路无关。
            await broker.PublishToClientAsync("plant/line1/temp", """{"other":2}""", qos: 1);
            var address = await WaitForQualityAsync(t, session, device, point, QualityType.DataTypeError);
            t.Ok(address.Error is not null, "the missing field is named in the error");

            await broker.PublishToClientAsync("plant/line1/temp", """{"value":5}""", qos: 1);
            var good = await WaitForQualityAsync(t, session, device, point, QualityType.Normal);
            t.Close(5, good.Value!.AsNumber(), 1e-9, "a good payload recovers the point");
        }
    }

    private static async Task DriverResubscribesAfterBrokerDrop(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var (daq, device, point) = Connect(
            t, broker.Port,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["reconnectDelayMs"] = "500" });

        await using (daq)
        {
            var session = new DaqSession(daq, MqttConnOptions.Protocol);
            await session.ProbeAsync(t.Ct);

            await broker.PublishToClientAsync("plant/line1/temp", """{"value":1}""", qos: 1);
            await WaitForQualityAsync(t, session, device, point, QualityType.Normal);

            broker.DropConnections();

            // 重连之后必须重新发 SUBSCRIBE：clean session 下 Broker 不会记得上一次的订阅。
            await WaitUntil(t, () => broker.Connects.Count >= 2 && broker.Subscriptions.Count >= 2,
                "the driver reconnects and re-subscribes");

            await broker.PublishToClientAsync("plant/line1/temp", """{"value":2}""", qos: 1);
            var sample = await WaitForValueAsync(t, session, device, point, 2);
            t.Close(2, sample.Value!.AsNumber(), 1e-9, "messages flow again after the reconnect");
        }
    }

    private static async Task DriverMarksValueStaleAfterWindow(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var (daq, device, point) = Connect(
            t, broker.Port,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["staleAfterSeconds"] = "1" });

        await using (daq)
        {
            var session = new DaqSession(daq, MqttConnOptions.Protocol);
            await session.ProbeAsync(t.Ct);

            await broker.PublishToClientAsync("plant/line1/temp", """{"value":3}""", qos: 1);
            await WaitForQualityAsync(t, session, device, point, QualityType.Normal);

            // 值本身不会消失，只是不再新鲜：过期后引擎侧报 Bad（旧 Stale 收敛到 Snet Exception），
            // 值仍保留以便界面显示最后读数。
            var stale = await WaitForQualityAsync(t, session, device, point, QualityType.Exception, timeoutMs: 10_000);
            t.Close(3, stale.Value!.AsNumber(), 1e-9, "the last value is kept when it turns stale");
            t.Ok(stale.Error is not null, "the reason says the message is too old");
        }
    }

    /// <summary>
    /// 南向过期判定必须用单调时钟，绝不能用墙钟。
    ///
    /// 它回答的是「多久没收到发布方的报文」。用墙钟算：前跳一小时会让所有点位瞬间误报
    /// stale（数据其实刚到）；后跳则让过期点位无限期报 Good——把旧数据当新鲜值，正是
    /// 这套代码反复警惕的那种假象。判定只看真实流逝了多久。
    /// </summary>
    private static async Task DriverStaleIgnoresAClockJump(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var clock = new FakeClock();
        var (daq, device, point) = Connect(
            t, broker.Port,
            new Dictionary<string, string>(StringComparer.Ordinal) { ["staleAfterSeconds"] = "1" },
            time: clock);

        await using (daq)
        {
            var session = new DaqSession(daq, MqttConnOptions.Protocol);
            await session.ProbeAsync(t.Ct);

            await broker.PublishToClientAsync("plant/line1/temp", """{"value":3}""", qos: 1);
            await WaitForQualityAsync(t, session, device, point, QualityType.Normal);

            // 只拨墙钟一小时、单调时钟不动：真实上没过多久，值必须仍然新鲜。
            clock.Advance(TimeSpan.FromHours(1), TimeSpan.Zero);
            var afterJump = await ReadOneAsync(session, device, point);
            t.Equal(QualityType.Normal, afterJump.Quality,
                "a wall-clock jump must not make a fresh value look stale");

            // 真实（单调）时间越过过期窗口，这时才过期：Snet 侧是 Exception，
            // 经 DaqSession 映回引擎侧的 Bad（旧模型的 Stale）。
            clock.Advance(TimeSpan.Zero, TimeSpan.FromSeconds(2));
            var stale = await ReadOneAsync(session, device, point);
            t.Equal(QualityType.Exception, stale.Quality,
                "the value turns stale only after the real window elapses");
        }
    }

    /// <summary>
    /// 单例池按配置复用实例：同一台设备（basics 相等）在配置重载后拿回的是同一条连接，
    /// 但点位表换了主题。这时必须重新计算订阅主题——否则复用出来的实例还订阅着旧主题，
    /// 「改了点位表」在采集侧表现为「新主题永远收不到数、旧主题的数据还在往里灌」，
    /// 而且不报错，最难查。
    /// </summary>
    private static async Task DriverRebindsSubscriptionsWhenThePointTableChanges(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var factory = new MqttFactory(NullLoggerFactory.Instance);

        var (channelA, deviceA) = Model("127.0.0.1", broker.Port, pointId: "tempA", topic: "plant/a");
        var daqA = (MqttDaq)factory.Create(deviceA, channelA);
        try
        {
            var sessionA = new DaqSession(daqA, MqttConnOptions.Protocol);
            await sessionA.ProbeAsync(t.Ct);

            await broker.PublishToClientAsync("plant/a", """{"value":1}""", qos: 1);
            var first = await WaitForQualityAsync(t, sessionA, deviceA, deviceA.Points[0], QualityType.Normal);
            t.Close(1, first.Value!.AsNumber(), 1e-9, "the first point table reads its own topic");

            // 刻意不释放 sessionA：单例池把同一台设备的两次 Create 认成同一条连接，
            // 若这时点位表换了主题而旧客户端没被关掉，复用出来的实例会一边订阅旧主题、
            // 一边按新主题答题。这正是「一条连接服务一台设备的点位」要挡住的串台。
            var (channelB, deviceB) = Model("127.0.0.1", broker.Port, pointId: "tempB", topic: "plant/b");
            await using (var daqB = (MqttDaq)factory.Create(deviceB, channelB))
            {
                var sessionB = new DaqSession(daqB, MqttConnOptions.Protocol);
                await sessionB.ProbeAsync(t.Ct);

                await broker.PublishToClientAsync("plant/a", """{"value":9}""", qos: 1);
                var retired = await ReadOneAsync(sessionB, deviceB, deviceB.Points[0]);
                t.Equal(QualityType.Exception, retired.Quality,
                    "the reused connection drops the retired topic");

                await broker.PublishToClientAsync("plant/b", """{"value":2}""", qos: 1);
                var second = await WaitForQualityAsync(t, sessionB, deviceB, deviceB.Points[0], QualityType.Normal);
                t.Close(2, second.Value!.AsNumber(), 1e-9, "the rebound instance reads the new topic");
            }
        }
        finally
        {
            await daqA.OffAsync();
        }
    }

    private static async Task DriverProbeFailsWhenSubscriptionRejected(TestContext t)    {
        await using var broker = new FakeMqttBroker { RefuseSubscription = true };
        var (daq, _, _) = Connect(t, broker.Port);

        await using (daq)
        {
            var session = new DaqSession(daq, MqttConnOptions.Protocol);
            var ex = await t.ThrowsAsync<DriverException>(() => session.ProbeAsync(t.Ct),
                "a rejected subscription fails the probe");

            // Snet 的失败信封不带错误分类：适配器只按 Status 判成败，SUBACK 0x80
            // 一律落 Connection（细节保留在异常消息里）。
            t.Equal(ErrorKind.Connection, ex.Kind,
                "a rejected subscription fails the probe as a connection problem");
            t.Contains(ex.Message, "rejected the subscription",
                "the reason names the refused topic instead of a bare 'disconnected'");
        }
    }

    // ------------------------------------------------------------------
    // 辅助
    // ------------------------------------------------------------------

    private static (Channel Channel, Device Device) Model(
        string host,
        int port,
        Dictionary<string, string>? labels = null,
        string field = "value",
        string pointId = "temp",
        string topic = "plant/line1/temp")
    {
        var channel = new Channel
        {
            Id = "broker",
            Protocol = MqttConnOptions.Protocol,
            Transport = "tcp",
            Host = host,
            Port = port,
        };

        var device = new Device
        {
            Id = "meter-1",
            Name = "MQTT 电表",
            ChannelId = channel.Id,
            Labels = labels ?? new Dictionary<string, string>(StringComparer.Ordinal),
            Points =
            {
                new Point
                {
                    Id = pointId,
                    Address = Address.Symbol(topic) with { Property = field == "value" ? null : field },
                    DataType = DataType.Float64,
                },
            },
        };

        return (channel, device);
    }

    /// <summary>
    /// 走生产同一条链路建连：<see cref="MqttFactory"/> → 单例池里的 <see cref="MqttDaq"/>。
    /// 返回的 <see cref="MqttDaq"/> 需 dispose（池实例），<see cref="DaqSession"/> 随 using 释放。
    /// </summary>
    private static (MqttDaq Daq, Device Device, Point Point) Connect(
        TestContext t,
        int port,
        Dictionary<string, string>? labels = null,
        string field = "value",
        TimeProvider? time = null)
    {
        var (channel, device) = Model("127.0.0.1", port, labels, field);
        var factory = new MqttFactory(NullLoggerFactory.Instance, time);
        var daq = (MqttDaq)factory.Create(device, channel);
        return (daq, device, device.Points[0]);
    }

    private static async Task<RawSample> ReadOneAsync(IDeviceSession session, Device device, Point point)
    {
        var spans = new[] { new ReadSpan("span-0", new[] { PointRef.Of(device, point) }) };
        var samples = await session.ReadAsync(spans, CancellationToken.None);
        return samples[0];
    }

    private static async Task<RawSample> WaitForQualityAsync(
        TestContext t, IDeviceSession session, Device device, Point point, QualityType quality, int timeoutMs = 8000)
    {
        var clock = Stopwatch.StartNew();
        RawSample sample;

        do
        {
            sample = await ReadOneAsync(session, device, point);
            if (sample.Quality == quality) return sample;
            await Task.Delay(20, t.Ct);
        } while (clock.ElapsedMilliseconds <= timeoutMs);

        t.Fail($"{point.Id} never reached {quality}; last was {sample.Quality} ({sample.Error})");
        return sample;
    }

    private static async Task<RawSample> WaitForValueAsync(
        TestContext t, IDeviceSession session, Device device, Point point, double expected, int timeoutMs = 8000)
    {
        var clock = Stopwatch.StartNew();
        RawSample sample;

        do
        {
            sample = await ReadOneAsync(session, device, point);
            if (sample.Quality == QualityType.Normal &&
                sample.Value is not null &&
                Math.Abs(sample.Value.AsNumber() - expected) < 1e-9)
            {
                return sample;
            }

            await Task.Delay(20, t.Ct);
        } while (clock.ElapsedMilliseconds <= timeoutMs);

        t.Fail($"{point.Id} never reached {expected}; last was {sample.Value?.AsNumber()} ({sample.Quality})");
        return sample;
    }

    /// <summary>
    /// 等到某条样本的原因里出现指定文字。用于区分「同一质量、不同原因」的读数：
    /// 例如上线后尚未收到报文与收到坏载荷，在引擎侧都是 Bad，只有错误文字不同。
    /// </summary>
    private static async Task<RawSample> WaitForErrorAsync(
        TestContext t, IDeviceSession session, Device device, Point point, string needle, int timeoutMs = 8000)
    {
        var clock = Stopwatch.StartNew();
        RawSample sample;

        do
        {
            sample = await ReadOneAsync(session, device, point);
            if (sample.Error is not null && sample.Error.Contains(needle)) return sample;
            await Task.Delay(20, t.Ct);
        } while (clock.ElapsedMilliseconds <= timeoutMs);

        t.Fail($"{point.Id} never reported an error containing '{needle}'; last was {sample.Quality} ({sample.Error})");
        return sample;
    }

    private static async Task WaitUntil(TestContext t, Func<bool> condition, string what, int timeoutMs = 8000)
    {
        var clock = Stopwatch.StartNew();
        while (!condition())
        {
            if (clock.ElapsedMilliseconds > timeoutMs)
                t.Fail($"{what} (waited {clock.ElapsedMilliseconds} ms)");

            await Task.Delay(20, t.Ct);
        }
    }
}
