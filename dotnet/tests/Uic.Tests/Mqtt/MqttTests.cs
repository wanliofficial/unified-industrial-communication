using System.Diagnostics;
using System.Text;
using System.Text.Json.Nodes;
using Microsoft.Extensions.Logging.Abstractions;
using Uic.Codec.Mqtt;
using Uic.Domain;
using Uic.Northbound;
using Uic.Outbox;

namespace Uic.Tests;

/// <summary>
/// MQTT 发布侧的协议级验收。
///
/// 这一层原先只做过代码评审：报文是手工拼的，没有真实 broker 对过。
/// 用例跑在测试内的最小 broker（<see cref="FakeMqttBroker"/>）上，它独立
/// 解析字节、不复用客户端任何代码——这样「客户端拼错了」和「测试照着错」
/// 是两件事，不会互相掩护。
///
/// 仍然不等于与 mosquitto 互操作：这里只覆盖 3.1.1 的发布侧最短路径。
/// </summary>
internal static class MqttTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mqtt/connect_frame_carries_will_and_credentials", ConnectFrameCarriesWillAndCredentials));
        tests.Add(new TestCase("mqtt/publish_qos1_waits_for_puback", PublishQos1WaitsForPuback));
        tests.Add(new TestCase("mqtt/publish_qos0_has_no_packet_id", PublishQos0HasNoPacketId));
        tests.Add(new TestCase("mqtt/inbound_publish_is_not_mistaken_for_puback", InboundPublishIsNotPuback));
        tests.Add(new TestCase("mqtt/sink_renders_topic_and_injects_schema_version", SinkRendersTopic));
        tests.Add(new TestCase("mqtt/reconnect_republishes_birth_and_state", ReconnectRepublishesBirthAndState));
        tests.Add(new TestCase("mqtt/snapshot_replay_can_be_disabled", SnapshotReplayCanBeDisabled));
        tests.Add(new TestCase("mqtt/refused_connack_keeps_retrying_without_connecting", RefusedConnackKeepsRetrying));
        tests.Add(new TestCase("mqtt/idle_connection_sends_pingreq", IdleConnectionSendsPingreq));
        tests.Add(new TestCase("mqtt/subscribe_receives_inbound_and_sends_puback", SubscribeReceivesInboundAndSendsPuback));
        tests.Add(new TestCase("mqtt/forgets_removed_device_state", ForgetsRemovedDeviceState));
        tests.Add(new TestCase("mqtt/reconnect_backoff_doubles_then_caps", ReconnectBackoffDoublesThenCaps));
    }

    /// <summary>
    /// 重连退避的算术：当前间隔翻倍，封顶 30 秒。
    ///
    /// protocol-status.md §3.5 与驱动字段帮助都写「指数退避上限 30 秒」，但这段
    /// <c>Math.Min(30_000, delay * 2)</c> 此前零断言：把 30000 改成别的值、或去掉翻倍，
    /// 既有的重连用例（它们只关心「重连后补发了什么」）全都照常通过。退避坏了不会立刻可见——
    /// 上限太小，Broker 重启时会被整批网关瞬间打崩；上限太大（或不封顶），断网恢复后要白等很久。
    /// 这段是纯算术，抽成 <see cref="MqttClient.NextReconnectDelay"/> 后直接断言，不去等真实时钟。
    /// 两条断言各钉一件事（翻倍 vs 封顶），可分别扰动证明。
    /// </summary>
    private static Task ReconnectBackoffDoublesThenCaps(TestContext t)
    {
        // 翻倍：500 ms（驱动标签下限）→ 1000 ms。去掉 *2 只保留原值就会失败。
        t.Equal(TimeSpan.FromMilliseconds(1000), MqttClient.NextReconnectDelay(TimeSpan.FromMilliseconds(500)),
            "the backoff doubles the current wait");

        // 封顶：16s×2=32s 必须被截到 30s，而不是继续涨到 32s（或把上限改成任意别的值）。
        t.Equal(TimeSpan.FromSeconds(30), MqttClient.NextReconnectDelay(TimeSpan.FromSeconds(16)),
            "a doubling that would exceed 30s is capped at 30s");

        return Task.CompletedTask;
    }

    /// <summary>
    /// 设备下线后，broker 上那条 retained 的 <c>$state</c> 必须被清掉，
    /// 并且重连时不再补发它。
    ///
    /// 只删内存里的副本是不够的：retained 是 broker 上的东西，新订阅者一上来
    /// 就会读到一台配置里已经不存在的设备的「最后状态」。清它的协议动作是
    /// 往同一主题发一个空载荷并置 retain。
    /// </summary>
    private static async Task ForgetsRemovedDeviceState(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        await using var sink = new MqttSink(Options(broker.Port), "site-a", NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => sink.Client.IsConnected, "the sink connects");

        // 等 $birth 落地再发状态：IsConnected 只表示 CONNACK 已收到，
        // 此时 $birth 可能还在路上；PublishStateAsync 会把发送异常吞掉，
        // 抢跑会表现为「等了 8 秒也没等到」，而不是一条清楚的失败。
        await WaitUntil(t, () => Count(broker, "uic/site-a/$birth") == 1, "the first $birth is published");

        await sink.PublishStateAsync("d1", "online", previous: null, error: null, t.Ct);
        await WaitUntil(t, () => Count(broker, "uic/site-a/d1/$state") == 1, "the state is published");

        await sink.ForgetStateAsync("d1", t.Ct);

        var clearing = broker.Published.Last(p => p.Topic == "uic/site-a/d1/$state");
        t.Equal(string.Empty, clearing.Payload, "an empty payload with retain clears the topic");
        t.Equal(true, clearing.Retain, "the clearing message must itself be retained");

        // 重连后不能把已删设备的状态又补发回去。
        var before = Count(broker, "uic/site-a/d1/$state");
        broker.DropConnections();
        await WaitUntil(t, () => broker.Connects.Count >= 2, "the client reconnects");
        await WaitUntil(t, () => Count(broker, "uic/site-a/$birth") >= 2, "the reconnect republishes $birth");

        t.Equal(before, Count(broker, "uic/site-a/d1/$state"),
            "a forgotten device is not republished after a reconnect");
    }

    private static MqttOptions Options(int port, int qos = 1, string? username = null, string? password = null, int keepAliveSeconds = 30) => new()
    {
        Enabled = true,
        Host = "127.0.0.1",
        Port = port,
        Qos = qos,
        Retain = false,
        KeepAliveSeconds = keepAliveSeconds,
        ReconnectDelayMs = 500,
        Username = username,
        Password = password,
        ClientId = "uic-test",
        TopicPrefix = "uic",
        Topic = "uic/{site}/{device}/{point}/value",
    };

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

    /// <summary>
    /// CONNECT 最容易出错也最难在事后发现的地方：协议名与级别、clean session、
    /// 遗嘱（主题/载荷/QoS/retain）、凭据。任何一项拼错，broker 只会回一个
    /// 「已拒绝」，现场看不出原因。
    /// </summary>
    private static async Task ConnectFrameCarriesWillAndCredentials(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        await using var client = new MqttClient(
            Options(broker.Port, username: "ops", password: "s3cret"), "plant/1", NullLogger.Instance);

        client.Start();
        await WaitUntil(t, () => client.IsConnected && broker.Connects.Count > 0, "the client connects");

        var connect = broker.Connects[0];

        t.Equal("MQTT", connect.Protocol, "protocol name is MQTT (not MQIsdp)");
        t.Equal((byte)4, connect.Level, "protocol level 4 means 3.1.1");

        t.Ok((connect.Flags & 0x02) != 0, "clean session is set: we have no server-side state to resume");
        t.Ok((connect.Flags & 0x04) != 0, "will flag is set, otherwise a crashed gateway looks online forever");
        t.Ok((connect.Flags & 0x20) != 0, "will is retained, so a late subscriber still sees it");
        t.Equal((byte)0x08, (byte)(connect.Flags & 0x18), "will QoS matches the configured QoS 1");

        t.Equal((ushort)30, connect.KeepAliveSeconds, "keep alive comes from the config");
        t.Equal("uic-test", connect.ClientId, "client id comes from the config");

        // 站点名里的斜杠必须被清洗：否则 /plant/1 会把遗嘱发到 uic/plant/1/$death。
        t.Equal("uic/plant_1/$death", connect.WillTopic, "will topic is the sanitised $death topic");
        t.Ok(connect.WillPayload is not null, "will payload is present");
        t.Contains(connect.WillPayload!, "\"online\":false", "will marks the gateway offline");
        t.Contains(connect.WillPayload!, "\"schemaVersion\":1", "will carries the schema version");

        t.Equal("ops", connect.Username, "username is forwarded");
        t.Equal("s3cret", connect.Password, "password is forwarded");
        t.Ok((connect.Flags & 0xC0) == 0xC0, "username and password flags are both set");
    }

    /// <summary>
    /// QoS1 的语义是「broker 收下了才算投递成功」。如果发布在发出后立刻返回，
    /// Outbox 会推进位点，broker 重启时那一段消息就永久丢了。
    /// </summary>
    private static async Task PublishQos1WaitsForPuback(TestContext t)
    {
        await using var broker = new FakeMqttBroker { PubackDelay = TimeSpan.FromMilliseconds(150) };
        await using var client = new MqttClient(Options(broker.Port, qos: 1), "site-a", NullLogger.Instance);

        client.Start();
        await WaitUntil(t, () => client.IsConnected, "the client connects");

        var payload = Encoding.UTF8.GetBytes("{\"value\":42}");
        var clock = Stopwatch.StartNew();
        await client.PublishAsync("uic/site-a/d1/p1/value", payload, retain: false, t.Ct);
        clock.Stop();

        t.Ok(clock.Elapsed >= TimeSpan.FromMilliseconds(100),
            $"publish waits for the PUBACK (took {clock.ElapsedMilliseconds} ms, broker delay 150 ms)");

        await WaitUntil(t, () => broker.Published.Count > 0, "the broker receives the PUBLISH");
        var published = broker.Published[0];

        t.Equal("uic/site-a/d1/p1/value", published.Topic, "topic is sent verbatim");
        t.Equal("{\"value\":42}", published.Payload, "payload is not re-encoded");
        t.Equal(1, published.Qos, "the PUBLISH header says QoS 1");
        t.Ok(published.PacketId != 0, "a QoS1 PUBLISH carries a non-zero packet id");
        t.Equal(false, published.Retain, "retain follows the config (off)");
    }

    private static async Task PublishQos0HasNoPacketId(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        await using var client = new MqttClient(Options(broker.Port, qos: 0), "site-a", NullLogger.Instance);

        client.Start();
        await WaitUntil(t, () => client.IsConnected, "the client connects");

        var clock = Stopwatch.StartNew();
        await client.PublishAsync("uic/site-a/d1/p1/value", Encoding.UTF8.GetBytes("{}"), retain: true, t.Ct);
        clock.Stop();

        t.Ok(clock.Elapsed < TimeSpan.FromMilliseconds(500),
            $"QoS0 does not wait for an acknowledgement (took {clock.ElapsedMilliseconds} ms)");

        await WaitUntil(t, () => broker.Published.Count > 0, "the broker receives the PUBLISH");
        var published = broker.Published[0];

        t.Equal(0, published.Qos, "the PUBLISH header says QoS 0");
        t.Equal((ushort)0, published.PacketId, "a QoS0 PUBLISH must not carry a packet id");
        t.Equal(true, published.Retain, "retain follows the config (on)");
    }

    /// <summary>
    /// 读循环会把入站报文分流。Broker 发来一条 QoS1 PUBLISH 时，绝不能把它
    /// 当成「发布成功」的确认——否则 PUBACK 丢了也看不出来，Outbox 会推进位点。
    /// </summary>
    private static async Task InboundPublishIsNotPuback(TestContext t)
    {
        await using var broker = new FakeMqttBroker
        {
            StrayPublishOnConnect = true,
            PubackDelay = TimeSpan.FromMilliseconds(150),
        };

        await using var client = new MqttClient(Options(broker.Port, qos: 1), "site-a", NullLogger.Instance);
        client.Start();
        await WaitUntil(t, () => client.IsConnected, "the client connects");

        var clock = Stopwatch.StartNew();
        await client.PublishAsync("uic/site-a/d1/p1/value", Encoding.UTF8.GetBytes("{}"), retain: false, t.Ct);
        clock.Stop();

        t.Ok(clock.Elapsed >= TimeSpan.FromMilliseconds(100),
            $"the publish still waits for the real PUBACK (took {clock.ElapsedMilliseconds} ms)");

        await WaitUntil(t, () => broker.Published.Count > 0, "the broker receives the PUBLISH");
        t.Equal("uic/site-a/d1/p1/value", broker.Published[0].Topic, "the stray PUBLISH is not confused with ours");
    }

    /// <summary>值主题与载荷都来自 Outbox 的记录：主题要渲染，载荷要补 schemaVersion。</summary>
    private static async Task SinkRendersTopic(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        await using var sink = new MqttSink(Options(broker.Port), "plant/1", NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => sink.Client.IsConnected, "the sink connects");

        var record = new OutboxRecord(
            7,
            "{\"device\":\"d1\",\"point\":\"p1\",\"value\":42.5,\"quality\":\"good\"}",
            DateTimeOffset.UtcNow);

        await sink.DeliverAsync(new[] { record }, t.Ct);

        await WaitUntil(t, () => Count(broker, "uic/plant_1/d1/p1/value") > 0, "the broker receives the sample");

        // 不能取 Published[0]：连接建立时 OnConnected 会先补发 $birth，谁先到不确定。
        var published = broker.Published.Last(p => p.Topic == "uic/plant_1/d1/p1/value");

        t.Equal("uic/plant_1/d1/p1/value", published.Topic,
            "the {site}/{device}/{point} placeholders are rendered and sanitised");

        var body = JsonNode.Parse(published.Payload)!.AsObject();
        t.Equal(1, body["schemaVersion"]!.GetValue<int>(), "schemaVersion is injected");
        t.Equal("d1", body["device"]!.GetValue<string>(), "the payload is passed through unchanged");
        t.Close(42.5, body["value"]!.GetValue<double>(), 1e-9, "the value survives the round trip");
    }

    /// <summary>
    /// Broker 重启会丢掉 retained，所以每次重连都必须补发 $birth 与全部已知 $state。
    /// 这条同时验证断线重连本身：客户端要自己回去，而不是等人重启网关。
    /// </summary>
    private static async Task ReconnectRepublishesBirthAndState(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        await using var sink = new MqttSink(Options(broker.Port), "site-a", NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => sink.Client.IsConnected, "the sink connects");
        await WaitUntil(t, () => Count(broker, "uic/site-a/$birth") == 1, "the first $birth is published");

        await sink.PublishStateAsync("d1", "online", previous: null, error: null, t.Ct);
        await WaitUntil(t, () => Count(broker, "uic/site-a/d1/$state") == 1, "the first $state is published");

        broker.DropConnections();
        await WaitUntil(t, () => broker.Connects.Count >= 2, "the client reconnects on its own");

        await WaitUntil(t, () => Count(broker, "uic/site-a/$birth") >= 2,
            "the reconnected client republishes $birth");
        await WaitUntil(t, () => Count(broker, "uic/site-a/d1/$state") >= 2,
            "the reconnected client republishes the last known $state");

        var birth = broker.Published.Last(p => p.Topic == "uic/site-a/$birth");
        t.Equal(true, birth.Retain, "$birth is retained");
        t.Contains(birth.Payload, "\"online\":true", "$birth marks the gateway online");

        var state = broker.Published.Last(p => p.Topic == "uic/site-a/d1/$state");
        t.Equal(true, state.Retain, "$state is retained");
        t.Contains(state.Payload, "\"state\":\"online\"", "$state carries the device state");
    }

    /// <summary>
    /// `publishedSnapshotOnStart` 是 configuration.md 里写明的开关（默认 true），
    /// 但此前 MqttSink 从不读它：每次连上 Broker 都无条件回放全部已知 $state。
    /// 点位多的现场，重连就会在 Broker 上形成一波突发；文档承诺的「可关」也就不存在。
    ///
    /// 关掉之后仍然要补发 $birth（Broker 重启会清 retained，$birth 是网关在线的唯一标记），
    /// 只是不再回放已知状态——订阅者可以自己拉一次快照，或等设备下一次采集。
    /// </summary>
    private static async Task SnapshotReplayCanBeDisabled(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        await using var sink = new MqttSink(
            Options(broker.Port) with { PublishedSnapshotOnStart = false },
            "site-a", NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => sink.Client.IsConnected, "the sink connects");
        await WaitUntil(t, () => Count(broker, "uic/site-a/$birth") == 1, "the first $birth is published");

        await sink.PublishStateAsync("d1", "online", previous: null, error: null, t.Ct);
        await WaitUntil(t, () => Count(broker, "uic/site-a/d1/$state") == 1, "the state is published once");

        broker.DropConnections();
        await WaitUntil(t, () => broker.Connects.Count >= 2, "the client reconnects on its own");
        await WaitUntil(t, () => Count(broker, "uic/site-a/$birth") >= 2,
            "the reconnected client still republishes $birth");

        // 回放是「连上后立刻做」的动作；给足一个重连周期再确认它确实没发生，
        // 而不是在恰好没跑到的瞬间取样。
        var window = Stopwatch.StartNew();
        await Task.Delay(2500, t.Ct);

        t.Equal(1, Count(broker, "uic/site-a/d1/$state"),
            $"the disabled snapshot replay leaves the last known state alone (waited {window.ElapsedMilliseconds} ms)");
    }

    /// <summary>Broker 拒绝连接时不能报告「已连接」，但必须继续重试而不是退出。</summary>
    private static async Task RefusedConnackKeepsRetrying(TestContext t)
    {
        await using var broker = new FakeMqttBroker { ConnackCode = 5 }; // 5 = not authorized
        await using var client = new MqttClient(Options(broker.Port), "site-a", NullLogger.Instance);

        client.Start();

        await WaitUntil(t, () => broker.Connects.Count >= 2, "the client retries after a refused CONNACK");

        t.Ok(!client.IsConnected, "a refused CONNACK must not be reported as connected");
        t.Ok(broker.Published.Count == 0, "no PUBLISH is attempted before the session is accepted");
    }

    /// <summary>
    /// CONNECT 里声明的 keepalive 是承诺：连接空闲时必须发 PINGREQ，
    /// 否则 broker 会在 1.5×keepalive 后单方面断开。有流量时这个缺陷看不出来。
    /// </summary>
    private static async Task IdleConnectionSendsPingreq(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        await using var client = new MqttClient(
            Options(broker.Port, keepAliveSeconds: 5), "site-a", NullLogger.Instance);

        client.Start();
        await WaitUntil(t, () => client.IsConnected, "the client connects");
        t.Equal((ushort)5, broker.Connects[0].KeepAliveSeconds, "keepalive is negotiated as configured");

        // 实现按 keepalive 的一半发心跳，5s 的 keepalive 应该在 ~2.5s 内出现。
        await WaitUntil(t, () => broker.PingCount >= 1, "an idle connection is kept alive", timeoutMs: 6000);

        t.Ok(client.IsConnected, "PINGRESP is consumed and the client stays connected");
    }

    /// <summary>
    /// 订阅的协议细节：SUBSCRIBE 必须带 packet id 与 QoS，SUBACK 要被消费掉；
    /// 入站 QoS1 消息必须回 PUBACK——漏了这条，broker 会一直重投同一条命令。
    /// </summary>
    private static async Task SubscribeReceivesInboundAndSendsPuback(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        await using var client = new MqttClient(Options(broker.Port), "site-a", NullLogger.Instance);

        var received = new TaskCompletionSource<MqttMessage>(TaskCreationOptions.RunContinuationsAsynchronously);
        client.OnMessage = (_, message, _) =>
        {
            received.TrySetResult(message);
            return Task.CompletedTask;
        };

        client.Subscribe("uic/site-a/$command", qos: 1);
        client.Start();

        await WaitUntil(t, () => broker.Subscriptions.Count > 0, "the SUBSCRIBE reaches the broker");
        t.Equal("uic/site-a/$command", broker.Subscriptions[0].Topic, "the topic filter is sent verbatim");
        t.Equal(1, broker.Subscriptions[0].Qos, "the requested QoS is forwarded");
        t.Ok(broker.Subscriptions[0].PacketId != 0, "SUBSCRIBE carries a non-zero packet id");

        var packetId = await broker.PublishToClientAsync(
            "uic/site-a/$command", "{\"id\":\"x\"}", qos: 1);

        await WaitUntil(t, () => received.Task.IsCompleted, "the inbound PUBLISH is delivered");
        var message = await received.Task;

        t.Equal("uic/site-a/$command", message.Topic, "the topic is decoded");
        t.Equal((byte)1, message.Qos, "the QoS is decoded from the fixed header");
        t.Equal("{\"id\":\"x\"}", Encoding.UTF8.GetString(message.Payload), "the payload is passed through");

        await WaitUntil(t, () => broker.Pubacks.Contains(packetId),
            "the inbound QoS1 message is acknowledged");
    }

    private static int Count(FakeMqttBroker broker, string topic) =>
        broker.Published.Count(p => p.Topic == topic);
}
