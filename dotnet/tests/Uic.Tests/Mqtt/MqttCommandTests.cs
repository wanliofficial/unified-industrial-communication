using System.Diagnostics;
using System.Text.Json;
using System.Text.Json.Nodes;
using Microsoft.Extensions.Logging.Abstractions;
using Uic.Codec.Mqtt;
using Uic.Domain;
using Uic.Northbound;

namespace Uic.Tests;

/// <summary>
/// MQTT 下行命令通道的端到端验收。
///
/// 覆盖的不是「能收到消息」，而是运营上真正会出问题的几件事：
/// 结果必须回到约定主题、重复 id 不能执行两次、特权动作不能被匿名通道执行、
/// 断线重连后订阅要自己回来。
/// </summary>
internal static class MqttCommandTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mqtt/command_executes_and_publishes_result", ExecutesAndPublishesResult));
        tests.Add(new TestCase("mqtt/command_unknown_action_returns_error", UnknownActionReturnsError));
        tests.Add(new TestCase("mqtt/command_duplicate_id_executes_once", DuplicateIdExecutesOnce));
        tests.Add(new TestCase("mqtt/command_privileged_action_is_forbidden", PrivilegedActionIsForbidden));
        tests.Add(new TestCase("mqtt/command_destructive_drop_is_forbidden", DestructiveDropIsForbidden));
        tests.Add(new TestCase("mqtt/command_missing_id_is_rejected", MissingIdIsRejected));
        tests.Add(new TestCase("mqtt/command_resubscribes_after_reconnect", ResubscribesAfterReconnect));
        tests.Add(new TestCase("mqtt/command_outbox_flush_forwards_sink", OutboxFlushForwardsSink));
        tests.Add(new TestCase("mqtt/command_diag_bundle_is_whitelisted", DiagBundleIsWhitelisted));
        tests.Add(new TestCase("mqtt/command_log_level_is_whitelisted", LogLevelIsWhitelisted));
        tests.Add(new TestCase("mqtt/command_selftest_reports_the_result", SelfTestReportsTheResult));
        tests.Add(new TestCase("mqtt/command_dedup_ignores_clock_jump", DedupIgnoresClockJump));
    }

    /// <summary>
    /// 去重窗口必须用单调时钟算。
    ///
    /// 这条钉的是「命令被重复执行」：窗口如果看墙钟，一次 NTP 前跳会让所有在途
    /// 条目瞬间超出 5 分钟窗口而被清掉，同一个 id 再来一次就会**真的再执行一遍**
    /// ——对一个写点位的命令，那就是重复的物理动作。反方向的跳变则让窗口永不失效，
    /// 缓存只增不减。
    /// </summary>
    private static async Task DedupIgnoresClockJump(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);
        var clock = new FakeClock();

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance, audit: null, time: clock);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        var payload = Payload("jump-1", "driver.restart", new { device = "d1" });

        await broker.PublishToClientAsync(commands.Topic, payload);
        await AwaitResult(t, broker, commands.ResultTopic);
        t.Equal(1, control.Restarts, "the command executes once");

        // 只拨墙钟：真实的 5 分钟窗口并没有过去。
        clock.Advance(TimeSpan.FromHours(1), TimeSpan.Zero);

        // Sweep 只在 TryAdd 成功时调用，而且每 32 条命令才真正扫一次
        // （低频通道不值得起计时器）。所以要让清扫**在时钟跳变之后**发生，
        // 必须在校时之后再发足够多的 filler：这样扫到 jump-1 的条目时，
        // 墙钟实现会认为它已经放了 1 小时而把它清掉。
        // filler 用 device.selftest：它们各自是新 id 会真的执行，
        // 用 driver.restart 会把 control.Restarts 本身推高。
        for (var i = 0; i < 70; i++)
        {
            await broker.PublishToClientAsync(commands.Topic,
                Payload($"filler-{i}", "device.selftest", new { device = "filler" }));
        }

        await WaitUntil(t, () => broker.Published.Count(p => p.Topic == commands.ResultTopic) >= 71,
            "all filler commands are answered");
        t.Equal(1, control.Restarts, "the fillers did not restart anything");

        // 同一 id 再来一次：窗口没真的过期，就只能重放结果。
        await broker.PublishToClientAsync(commands.Topic, payload);
        await AwaitResult(t, broker, commands.ResultTopic, count: 72);

        t.Equal(1, control.Restarts,
            "a wall-clock jump must not expire the dedup window and re-execute the command");

        var replay = JsonNode.Parse(
            broker.Published.Last(p => p.Topic == commands.ResultTopic).Payload)!.AsObject();
        t.Equal(true, replay["replayed"]!.GetValue<bool>(),
            "the duplicate is still answered as a replay, not an error");
    }

    private static MqttOptions Options(int port) => new()
    {
        Enabled = true,
        Host = "127.0.0.1",
        Port = port,
        Qos = 1,
        Retain = false,
        KeepAliveSeconds = 30,
        ReconnectDelayMs = 500,
        ClientId = "uic-test",
        TopicPrefix = "uic",
        Topic = "uic/{site}/{device}/{point}/value",
        Commands = true,
        CommandTopic = "uic/{site}/$command",
        CommandResultTopic = "uic/{site}/$command/result",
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

    private static string Payload(string id, string action, object? parameters = null, bool confirm = false)
        => JsonSerializer.Serialize(new { id, action, @params = parameters, confirm });

    private static async Task<JsonObject> AwaitResult(
        TestContext t, FakeMqttBroker broker, string topic, int count = 1)
    {
        await WaitUntil(t, () => broker.Published.Count(p => p.Topic == topic) >= count,
            $"the result is published to {topic}");

        var payload = broker.Published.Last(p => p.Topic == topic).Payload;
        return JsonNode.Parse(payload)!.AsObject();
    }

    /// <summary>请求 → 执行 → 结果回到结果主题，字段可被操作员直接消费。</summary>
    private static async Task ExecutesAndPublishesResult(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => sink.Client.IsConnected, "the client connects");
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        t.Equal("uic/site-a/$command", commands.Topic, "the default command topic is rendered and sanitised");
        t.Equal("uic/site-a/$command/result", commands.ResultTopic, "the result topic is rendered");
        t.Equal(1, broker.Subscriptions.First(s => s.Topic == commands.Topic).Qos,
            "the subscription asks for QoS 1, otherwise a reconnecting broker may drop commands");

        await broker.PublishToClientAsync(commands.Topic,
            Payload("cmd-1", "driver.restart", new { device = "d1" }));

        var result = await AwaitResult(t, broker, commands.ResultTopic);

        t.Equal("cmd-1", result["id"]!.GetValue<string>(), "the result echoes the request id");
        t.Equal("driver.restart", result["action"]!.GetValue<string>(), "the result echoes the action");
        t.Equal(true, result["ok"]!.GetValue<bool>(), "the command succeeds");
        t.Equal(false, result["replayed"]!.GetValue<bool>(), "a first delivery is not a replay");
        t.Equal(1, result["schemaVersion"]!.GetValue<int>(), "the result carries a schema version");
        t.Ok(result["error"] is null, "a successful result has no error object");

        t.Equal(1, control.Restarts, "the control surface was invoked exactly once");
        t.Equal("d1", control.LastRestartDevice, "the device parameter is forwarded");
    }

    private static async Task UnknownActionReturnsError(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        await broker.PublishToClientAsync(commands.Topic, Payload("cmd-2", "device.reboot"));

        var result = await AwaitResult(t, broker, commands.ResultTopic);
        var error = result["error"]!.AsObject();

        t.Equal(false, result["ok"]!.GetValue<bool>(), "an unknown action fails");
        t.Equal("request.unknown_action", error["code"]!.GetValue<string>(), "the error code is machine readable");
        t.Contains(error["message"]!.GetValue<string>(), "device.reboot", "the error names the rejected action");
    }

    /// <summary>
    /// 重连与人工重投都会造成重复。同一个 id 只能执行一次，第二次必须
    /// 拿到首次结果（而不是再重启一次设备）。
    /// </summary>
    private static async Task DuplicateIdExecutesOnce(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        var payload = Payload("dup-1", "driver.restart", new { device = "d1" });

        await broker.PublishToClientAsync(commands.Topic, payload);
        await AwaitResult(t, broker, commands.ResultTopic);

        await broker.PublishToClientAsync(commands.Topic, payload);
        await AwaitResult(t, broker, commands.ResultTopic, count: 2);

        t.Equal(1, control.Restarts, "the duplicate id is not executed a second time");

        var results = broker.Published
            .Where(p => p.Topic == commands.ResultTopic)
            .Select(p => JsonNode.Parse(p.Payload)!.AsObject())
            .ToArray();

        t.Equal(false, results[0]["replayed"]!.GetValue<bool>(), "the first result is not marked as replay");
        t.Equal(true, results[1]["replayed"]!.GetValue<bool>(), "the duplicate result is marked as replay");
        t.Equal("dup-1", results[1]["id"]!.GetValue<string>(), "the replay keeps the original id");
    }

    /// <summary>
    /// MQTT 这一版只有匿名明文。回滚会切换整份配置，绝不能和重启设备
    /// 拥有同样的可达性——即使请求带了 confirm。
    /// </summary>
    private static async Task PrivilegedActionIsForbidden(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        await broker.PublishToClientAsync(commands.Topic,
            Payload("cmd-3", "config.rollback", new { version = "v1" }, confirm: true));

        var result = await AwaitResult(t, broker, commands.ResultTopic);
        var error = result["error"]!.AsObject();

        t.Equal(false, result["ok"]!.GetValue<bool>(), "the privileged action is refused");
        t.Equal("command.forbidden", error["code"]!.GetValue<string>(), "the refusal has a stable error code");
        t.Equal(0, control.Rollbacks, "the control surface is never reached");
    }

    /// <summary>
    /// outbox.drop 和 config.rollback 一样，必须在匿名 MQTT 通道上被固定拒绝。
    ///
    /// 文档（northbound-api.md 下行命令一节）明列「config.rollback 与 outbox.drop 固定返回
    /// command.forbidden：这一版 MQTT 命令没有用户身份……丢弃队列必须留在可挂 Bearer Token
    /// 的 REST 上」。但既有的 PrivilegedActionIsForbidden 只发了 config.rollback 一条，
    /// outbox.drop 从未被 MQTT 用例点过名——删掉 CommandExecutor 里那道
    /// Require(scope, OutboxDrop) 守卫，匿名通道就能清空待投递数据，而整套命令测试照样全绿。
    ///
    /// 这里带 confirm:true 发：Require 在 confirm 检查之前触发，所以拒绝原因只能是
    /// 「通道无权」，不能退化成 confirm_required 把真实缺口盖住。
    /// </summary>
    private static async Task DestructiveDropIsForbidden(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        await broker.PublishToClientAsync(commands.Topic,
            Payload("cmd-drop", "outbox.drop", new { }, confirm: true));

        var result = await AwaitResult(t, broker, commands.ResultTopic);

        t.Equal(false, result["ok"]!.GetValue<bool>(), "the destructive drop is refused");
        t.Equal("command.forbidden", result["error"]?["code"]?.GetValue<string>(),
            "the refusal names command.forbidden, not confirm_required or another code");
    }

    private static async Task MissingIdIsRejected(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        await broker.PublishToClientAsync(commands.Topic,
            JsonSerializer.Serialize(new { action = "driver.restart", @params = new { device = "d1" } }));

        var result = await AwaitResult(t, broker, commands.ResultTopic);

        t.Equal(false, result["ok"]!.GetValue<bool>(), "a command without an id is rejected");
        t.Equal("request.invalid", result["error"]!.AsObject()["code"]!.GetValue<string>(),
            "the rejection is explicitly about the payload");
        t.Equal(0, control.Restarts, "nothing is executed without an idempotency key");
    }

    /// <summary>Broker 重启后客户端要自己重新订阅，否则命令通道会静默失效。</summary>
    private static async Task ResubscribesAfterReconnect(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the first connection subscribes");

        broker.DropConnections();
        await WaitUntil(t, () => broker.Connects.Count >= 2, "the client reconnects on its own");
        await WaitUntil(t, () => broker.Subscriptions.Count(s => s.Topic == commands.Topic) >= 2,
            "the reconnected client re-subscribes to the command topic");

        await broker.PublishToClientAsync(commands.Topic,
            Payload("after-reconnect", "outbox.flush"));

        var result = await AwaitResult(t, broker, commands.ResultTopic);

        t.Equal(true, result["ok"]!.GetValue<bool>(), "commands work after a reconnect");
        t.Equal(1, control.Flushes, "the command reaches the control surface on the new session");
    }

    /// <summary>
    /// outbox.flush 的 sink 参数必须透传：操作员只想补 MQTT 时，
    /// 不能顺手把 journal 也推一遍（那会改变 journal 的位点）。
    /// </summary>
    private static async Task OutboxFlushForwardsSink(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        await broker.PublishToClientAsync(commands.Topic,
            Payload("flush-1", "outbox.flush", new { sink = "mqtt" }));

        var result = await AwaitResult(t, broker, commands.ResultTopic);

        t.Equal(true, result["ok"]!.GetValue<bool>(), "the flush succeeds");
        t.Equal(1, control.Flushes, "the control surface is invoked once");
        t.Equal("mqtt", control.LastFlushSink, "the sink filter is forwarded instead of being ignored");
    }

    /// <summary>诊断包是白名单动作，且返回值里要有落盘路径（否则操作员不知道去哪拿）。</summary>
    private static async Task DiagBundleIsWhitelisted(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        await broker.PublishToClientAsync(commands.Topic, Payload("diag-1", "diag.bundle"));

        var result = await AwaitResult(t, broker, commands.ResultTopic);

        t.Equal(true, result["ok"]!.GetValue<bool>(), "diag.bundle is allowed on the command channel");
        t.Equal(1, control.Bundles, "the bundle is generated exactly once");
        t.Contains(result["detail"]!.GetValue<string>(), "uic-diagnostics", "the detail names the written file");
    }

    /// <summary>
    /// `log.level` 是 MQTT 通道明确放行的五个动作之一（§3.2 白名单：driver.restart /
    /// device.selftest / outbox.flush / log.level / diag.bundle），但此前端到端零断言——
    /// stub 的 `SetLogLevel` 甚至直接抛「not used by this test」。这条钉住两件事：level
    /// 参数原样透传到控制面（不是被丢掉或写死），且它在匿名通道上仍被放行而不是被挡成
    /// `command.forbidden`——后者才是运维真正会踩的坑：有人给它加一道提权守卫，远程改
    /// 日志级别就悄悄失效，这套用例要立刻发现。
    /// </summary>
    private static async Task LogLevelIsWhitelisted(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        await broker.PublishToClientAsync(commands.Topic,
            Payload("level-1", "log.level", new { level = "Debug" }));

        var result = await AwaitResult(t, broker, commands.ResultTopic);

        t.Equal(true, result["ok"]!.GetValue<bool>(), "log.level is allowed on the command channel");
        t.Equal("Debug", control.LastLogLevel,
            "the level parameter is forwarded to the control plane verbatim, not dropped or hardcoded");
        t.Contains(result["detail"]!.GetValue<string>(), "Debug", "the detail names the level that was set");
    }

    /// <summary>
    /// `device.selftest` 是 MQTT 通道放行的五个动作之一，但此前只被当成去重用例里的
    /// filler 用——`SelfTestAsync` 的返回值从不被断言。这条钉住它真正的语义：
    /// `SelfTestAsync` 返回 true → 结果 `ok:true`、detail 说 passed；返回 false →
    /// 结果 `ok:false`、detail 说 failed。失败必须如实回 false，不能凭空写成成功——
    /// 否则一台自检不过的设备在结果主题上显示「通过」，值班的人就被骗过去了。
    /// </summary>
    private static async Task SelfTestReportsTheResult(TestContext t)
    {
        await using var broker = new FakeMqttBroker();
        var options = Options(broker.Port);

        await using var sink = new MqttSink(options, "site-a", NullLogger.Instance);
        var control = new StubControl();
        await using var commands = new MqttCommandSink(
            sink.Client, options, "site-a", control, NullLogger.Instance);

        sink.Start();
        await WaitUntil(t, () => broker.Subscriptions.Any(s => s.Topic == commands.Topic),
            "the command topic is subscribed");

        await broker.PublishToClientAsync(commands.Topic,
            Payload("st-1", "device.selftest", new { device = "d1" }));
        var pass = await AwaitResult(t, broker, commands.ResultTopic);

        t.Equal(true, pass["ok"]!.GetValue<bool>(), "a passing self test reports ok");
        t.Equal("d1", control.LastSelfTestDevice, "the device id is forwarded, not dropped");

        await broker.PublishToClientAsync(commands.Topic,
            Payload("st-2", "device.selftest", new { device = "broken" }));
        var fail = await AwaitResult(t, broker, commands.ResultTopic, count: 2);

        t.Equal(false, fail["ok"]!.GetValue<bool>(),
            "a failing self test reports ok:false, not a fabricated success");
        t.Contains(fail["detail"]!.GetValue<string>(), "failed", "the detail says the self test failed");
    }

    /// <summary>只统计被调用的控制面动作，用来证明「没有第二次执行」。</summary>
    private sealed class StubControl : IGatewayControl
    {
        private int _restarts;
        private int _rollbacks;
        private int _flushes;
        private int _selfTests;
        private int _bundles;

        public int Restarts => Volatile.Read(ref _restarts);
        public int Rollbacks => Volatile.Read(ref _rollbacks);
        public int Flushes => Volatile.Read(ref _flushes);
        public int SelfTests => Volatile.Read(ref _selfTests);
        public int Bundles => Volatile.Read(ref _bundles);

        public string? LastFlushSink { get; private set; }
        public string? LastRestartDevice { get; private set; }
        public string? LastSelfTestDevice { get; private set; }

        public ConfigDocument CurrentConfig { get; } = new();
        public string ConfigVersion => "stub-1";

        public Task<ApplyOutcome> ApplyConfigAsync(ConfigDocument doc, string? comment, CancellationToken ct)
            => throw new NotSupportedException("not used by the command channel");

        public Task<ApplyOutcome> RollbackAsync(string versionId, CancellationToken ct)
        {
            Interlocked.Increment(ref _rollbacks);
            throw new NotSupportedException("the command channel must refuse this before reaching here");
        }

        public Task RestartDeviceAsync(string deviceId, CancellationToken ct)
        {
            LastRestartDevice = deviceId;
            Interlocked.Increment(ref _restarts);
            return Task.CompletedTask;
        }

        public Task<bool> SelfTestAsync(string deviceId, CancellationToken ct)
        {
            LastSelfTestDevice = deviceId;
            Interlocked.Increment(ref _selfTests);
            return Task.FromResult(deviceId != "broken");
        }

        public Task FlushOutboxAsync(string? sink, CancellationToken ct)
        {
            LastFlushSink = sink;
            Interlocked.Increment(ref _flushes);
            return Task.CompletedTask;
        }

        public Task<string> GenerateDiagnosticsAsync(CancellationToken ct)
        {
            Interlocked.Increment(ref _bundles);
            return Task.FromResult("/tmp/uic-diagnostics-test.zip");
        }

        public string? LastLogLevel { get; private set; }

        public void SetLogLevel(string level) => LastLogLevel = level;
    }
}
