using Uic.Domain;
using Uic.Northbound;

namespace Uic.Tests;

/// <summary>
/// SSE 扇出队列的背压行为。
///
/// <see cref="SseHub"/> 的注释承诺三件事：**每个连接一个有界队列**、**慢了就丢最旧**、
/// **绝不因为一个慢客户端把采集主链路堵住**。这三条此前零断言——既有 SSE 用例走的都是
/// REST 端到端路径，客户端一直在读，队列永远填不满，丢最旧那条分支从未被执行过。
///
/// 为什么这三条值得单独钉：
/// - 队列无界 → 一个不读的客户端会让进程内存随采集速率线性增长，最终 OOM，
///   而监控上只表现为「内存缓慢上涨」，看不出根因是某个断掉的 SSE 客户端；
/// - 不丢最旧而是丢最新（<c>FullMode.Wait</c> 下 <c>TryWrite</c> 直接返回 false）→
///   客户端恢复读取后拿到的是一段**陈旧**数据，却以为是当前状态；
/// - 发布端若用阻塞写而不是 <c>TryWrite</c>，一个慢客户端就能把整个采集链路卡住。
///
/// 直接驱动真实的 <see cref="SseHub"/>（不经 Kestrel）：要触发「队列满」需要上千条事件，
/// 走真实采样要等上百秒；而这里断言的正是 hub 自身的入队语义，不起 Web 宿主的开销。
/// </summary>
internal static class SseHubTests
{
    /// <summary>文档与 SseHub 注释共同承诺的单连接队列容量。</summary>
    private const int QueueCapacity = 1000;

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("sse/queue_drops_oldest_when_full", QueueDropsOldestWhenFull));
        tests.Add(new TestCase("sse/publish_never_blocks_on_a_slow_subscriber", PublishNeverBlocksOnSlowSubscriber));
        tests.Add(new TestCase("sse/finished_subscription_releases_its_slot", FinishedSubscriptionReleasesItsSlot));
    }

    private static Task QueueDropsOldestWhenFull(TestContext t)
    {
        using var hub = new HubScope();

        // 预热一条并清空：第一条样本会额外产生一条 quality 事件（质量从「未知」变成 good），
        // 先把它排掉，后续每条样本就只对应一条事件，序号算术才干净。
        hub.Publish(1);
        Drain(hub.Subscription.Reader);

        // 再灌 1500 条 > 容量 1000。质量没有变化，每条只入队一条 sample 事件。
        const ulong published = 1500;
        for (ulong seq = 2; seq <= published + 1; seq++)
            hub.Publish(seq);

        var events = Drain(hub.Subscription.Reader);

        // 有界：不能把 1500 条全存下来（无界队列会让内存随采集线性增长）。
        t.Equal(QueueCapacity, events.Count,
            "the queue holds exactly the documented capacity, not every published event");

        // 丢最旧、留最新：读完拿到的必须是**最后** 1000 条。
        // 若实现退化成长度满时 TryWrite 返回 false（FullMode.Wait 的默认行为），
        // 留下的是最旧的 1000 条，客户端恢复后会看到一段陈旧数据却以为是当前状态。
        var firstSeq = SequenceOf(events[0]);
        var lastSeq = SequenceOf(events[^1]);
        t.Equal(published + 1 - QueueCapacity + 1, firstSeq,
            "the oldest events are the ones dropped");
        t.Equal(published + 1, lastSeq,
            "the newest event survives, so a recovering client resumes at the head");

        return Task.CompletedTask;
    }

    private static Task PublishNeverBlocksOnSlowSubscriber(TestContext t)
    {
        using var hub = new HubScope();

        // 订阅者一条都不读：队列会被灌满并一直保持在满的状态。
        const ulong published = 5000;
        var started = System.Diagnostics.Stopwatch.StartNew();
        for (ulong seq = 1; seq <= published; seq++)
            hub.Publish(seq);
        started.Stop();

        // 发布端用的是 TryWrite：队列满时立即返回，不等待。
        // 一旦改成阻塞写，这里会在第 1001 条上挂死，采集主链路随之停摆。
        // 阈值给得很宽（5 s）只为排除「挂住」这种情况，不参与性能评判。
        t.Ok(started.Elapsed < TimeSpan.FromSeconds(5),
            $"publishing into a subscriber that never reads must not block (took {started.Elapsed})");

        // 队列仍然只有容量那么大：慢订阅者占用的内存是有上限的。
        var events = Drain(hub.Subscription.Reader);
        t.Equal(QueueCapacity, events.Count,
            "a stalled subscriber's queue stays bounded instead of growing with every sample");
        t.Equal(published, SequenceOf(events[^1]),
            "the stalled subscriber's queue still holds the newest sample");

        return Task.CompletedTask;
    }

    private static Task FinishedSubscriptionReleasesItsSlot(TestContext t)
    {
        var hub = new SseHub();
        var first = hub.Subscribe(Array.Empty<string>(), null, 15);
        var second = hub.Subscribe(Array.Empty<string>(), null, 15);
        t.Equal(2, hub.ConnectionCount, "both subscriptions are counted while they are open");

        // 连接数就是 SSE 的并发上限判据（超过 50 条拒绝）。关掉一条必须把它占的名额还回去，
        // 否则客户端反复断线重连会把名额耗光，之后所有连接都被拒——而看板显示的是「满员」。
        first.Dispose();
        t.Equal(1, hub.ConnectionCount, "disposing one subscription frees its slot");
        t.Equal(1, hub.ConnectionCount, "releasing the same subscription twice must not free a second slot");

        // 已关闭的订阅再发布不得抛异常：订阅者是在采集线程上被遍历的，
        // 一个已 Dispose 的队列写入失败不能让采集链路炸掉。
        hub.Publish(new Sample(
            "d1", "p1", DataValue.Number(DataType.Float64, 1), QualityType.Normal, "°C",
            null, DateTimeOffset.UnixEpoch, 1));
        t.Equal(1, hub.ConnectionCount, "publishing after a close still sees the remaining subscriber");

        second.Dispose();
        t.Equal(0, hub.ConnectionCount, "closing the last subscription leaves no phantom connections");

        return Task.CompletedTask;
    }

    /// <summary>把一个订阅者队列里当前可读的事件全部取出。</summary>
    private static List<SseEvent> Drain(System.Threading.Channels.ChannelReader<SseEvent> reader)
    {
        var events = new List<SseEvent>();
        while (reader.TryRead(out var e))
            events.Add(e);
        return events;
    }

    /// <summary>从 <c>device:point:seq</c> 的 id 里取出 seq。</summary>
    private static ulong SequenceOf(SseEvent e)
    {
        var id = e.Id ?? throw new InvalidOperationException("a sample event must carry an id");
        return ulong.Parse(id[(id.LastIndexOf(':') + 1)..]);
    }

    /// <summary>一个 hub + 一个订阅者的组合，负责成对释放。</summary>
    private sealed class HubScope : IDisposable
    {
        public SseHub Hub { get; } = new();
        public SseHub.Subscription Subscription { get; }

        public HubScope() => Subscription = Hub.Subscribe(Array.Empty<string>(), null, 15);

        public void Publish(ulong seq) => Hub.Publish(new Sample(
            "d1", "p1", DataValue.Number(DataType.Float64, seq), QualityType.Normal, "°C",
            null, DateTimeOffset.UnixEpoch, seq));

        public void Dispose() => Subscription.Dispose();
    }
}