using System.Diagnostics;
using Microsoft.Extensions.Logging.Abstractions;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Modbus;
using Uic.Engine;
using Uic.Obs;
using Uic.Sim.Modbus;

namespace Uic.Tests;

/// <summary>
/// 串口链路专项用例（T15–T18），跑在真实伪终端上。
///
/// 这几条无法用内存流复现：内存流没有内核 tty 层，也就没有 termios、
/// 没有 poller、没有「关闭 fd 打断阻塞读」的行为。伪造出来的通过比留白更糟。
///
/// pty 由 <see cref="PtyPair"/> 直接用 libc 开，不依赖 socat 之类的外部进程；
/// 非 Linux 上这些用例报 skip 而不是失败。
/// </summary>
internal static class SerialTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("serial/rtu_golden_frame_over_pty", RtuGoldenFrame));
        tests.Add(new TestCase("serial/ascii_golden_frame_over_pty", AsciiGoldenFrame));
        tests.Add(new TestCase("serial/silent_slave_times_out", SilentSlaveTimesOut));
        tests.Add(new TestCase("serial/read_returns_near_deadline", ReadReturnsNearDeadline));
        tests.Add(new TestCase("serial/close_interrupts_blocked_read", CloseInterruptsBlockedRead));
        tests.Add(new TestCase("serial/half_duplex_does_not_cross_responses", HalfDuplexDoesNotCrossResponses));
        tests.Add(new TestCase("serial/rtu_waits_between_frames", RtuWaitsBetweenFrames));
        tests.Add(new TestCase("serial/bus_rearms_frame_gap_on_mark", SerialBusRearmsFrameGapOnMark));
        tests.Add(new TestCase("serial/frame_gap_scales_then_floors_at_19200", FrameGapScalesThenFloors));
        tests.Add(new TestCase("serial/rtu_file_record_round_trip", RtuFileRecordRoundTrip));
    }

    private static Channel SerialChannel(PtyPair pty, string protocol, int readTimeoutMs = 300, int maxConcurrency = 1, int baud = 9600) => new()
    {
        Id = "ser-1",
        Protocol = protocol,
        Transport = "serial",
        MaxConcurrency = maxConcurrency,
        Timeout = TimeSpan.FromMilliseconds(readTimeoutMs + 500),
        ConnectTimeout = TimeSpan.FromSeconds(2),
        Serial = new SerialOptions
        {
            Port = pty.SlavePath,
            Baud = baud,
            DataBits = 8,
            Parity = "none",
            StopBits = "one",
            ReadTimeoutMs = readTimeoutMs,
        },
    };

    private static Device Unit(string id, int unitId, TimeSpan? interval = null) => new()
    {
        Id = id,
        ChannelId = "ser-1",
        UnitId = unitId,
        Interval = interval ?? TimeSpan.FromMilliseconds(20),
        Timeout = TimeSpan.FromMilliseconds(800),
        Points = new List<Point>
        {
            new() { Id = "p1", AddressName = AddressText.Format(PointAddress.Register("holding", 100)), DataType = DataType.UInt16 },
            new() { Id = "p2", AddressName = AddressText.Format(PointAddress.Register("holding", 101)), DataType = DataType.UInt16 },
        },
    };

    /// <summary>
    /// 建会话并直接读一轮：不探活。探活是 actor 的生命周期职责，golden-frame /
    /// deadline 用例要断言的是「读」这一帧在总线上的字节，先探活会往线上塞一帧
    /// 偏移 0 的连通性读，把 golden frame 顶掉（旧的 <see cref="IDriver.Open"/> 也不发帧）。
    /// </summary>
    private static async Task<IReadOnlyList<RawSample>> Open(Channel channel, Device device, ModbusLink link, CancellationToken ct)
    {
        var factory = link switch
        {
            ModbusLink.Rtu => ModbusFactory.Rtu(),
            ModbusLink.Ascii => ModbusFactory.Ascii(),
            _ => ModbusFactory.Tcp(),
        };

        var daq = factory.Create(device, channel);
        var session = new DaqSession(daq, factory.Protocol);
        return await session.ReadAsync(Plan(device), ct);
    }

    private static IReadOnlyList<PointRef> Plan(Device device) =>
        device.Points.Select(p => PointRef.Of(device, p)).ToArray();

    private static string Hex(byte[] bytes) => Convert.ToHexString(bytes);

    private static Task RtuGoldenFrame(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new ModbusSlaveModel();
            model.SeedHolding(100, 10, 11);

            using var slave = new RtuSlave(pty, (1, model));
            slave.Start();

            var channel = SerialChannel(pty, "modbus-rtu");
            var device = Unit("unit-1", 1);
            var samples = await Open(channel, device, ModbusLink.Rtu, t.Ct);

            t.Equal(2, samples.Count, "both registers come back over a real tty");
            t.Equal(QualityType.Normal, samples[0].Quality,
                $"quality is good (error: {samples[0].Error ?? "none"})");
            t.Equal(10d, samples[0].Value!.AsNumber(), "p1");
            t.Equal(11d, samples[1].Value!.AsNumber(), "p2");

            await WaitForAsync(() => slave.RequestCount >= 1, t);

            // 与 testdata/golden/rtu_read_holding_2_regs.json 的 request 逐字节一致。
            t.Equal("01030064000285D4", Hex(slave.Requests[0]),
                "the frame on the wire equals the RTU golden frame");

            t.Ok(slave.Fault is null, $"the fake slave stayed healthy: {slave.Fault}");
        });
    }

    private static Task AsciiGoldenFrame(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new ModbusSlaveModel();
            model.SeedHolding(100, 42, 43);

            using var slave = new AsciiSlave(pty, (1, model));
            slave.Start();

            var channel = SerialChannel(pty, "modbus-ascii");
            var device = Unit("unit-1", 1);
            var samples = await Open(channel, device, ModbusLink.Ascii, t.Ct);

            t.Equal(2, samples.Count, "both registers come back");
            t.Equal(QualityType.Normal, samples[0].Quality,
                $"quality is good (error: {samples[0].Error ?? "none"})");
            t.Equal(42d, samples[0].Value!.AsNumber(), "p1");
            t.Equal(43d, samples[1].Value!.AsNumber(), "p2");

            await WaitForAsync(() => slave.RequestCount >= 1, t);

            // 与 testdata/golden/ascii_read_holding_2_regs.json 的 request 逐字符一致。
            t.Equal(":01030064000296\r\n", slave.Requests[0],
                "the frame on the wire equals the ASCII golden frame");

            t.Ok(slave.Fault is null, $"the fake slave stayed healthy: {slave.Fault}");
        });
    }

    /// <summary>T16：总线上没有这个站号时探活必须超时返回，不能挂死。</summary>
    private static Task SilentSlaveTimesOut(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            using var slave = new RtuSlave(pty, (1, new ModbusSlaveModel())) { Silent = true };
            slave.Start();

            var channel = SerialChannel(pty, "modbus-rtu", readTimeoutMs: 300);
            var device = Unit("unit-1", 1);
            var factory = ModbusFactory.Rtu();
            var daq = factory.Create(device, channel);
            var session = new DaqSession(daq, factory.Protocol);

            // 沉默从站：底层读超时（serial/read Timeout）在 OnAsync 里被折成失败结果，
            // 会话边界统一报连接级故障——「没有这个站号」与「链路断了」在探活这一层无法区分，
            // 都属链路级，交给上层按 Status 重试/熔断。这里只钉「抛错而不是挂死」。
            var clock = Stopwatch.StartNew();
            try
            {
                await session.ProbeAsync(t.Ct);
                t.Fail("a silent slave must not answer");
            }
            catch (DriverException ex)
            {
                t.Equal(ErrorKind.Connection, ex.Kind, "a silent slave is a link-level failure");
            }

            clock.Stop();
            t.Ok(clock.Elapsed < TimeSpan.FromSeconds(2),
                $"the probe returns instead of hanging (took {clock.ElapsedMilliseconds} ms)");
        });
    }

    /// <summary>
    /// T17：无数据时读必须在 deadline 附近返回——不能立刻返回（会把「没读到」当成「读到空」），
    /// 也不能是 timeout 的若干倍（说明在重试或读取长度估算错了）。
    ///
    /// 全窗口链路超时在驱动里折成 Status=false（链路故障，供上层重试/熔断），会话再把它
    /// 摊成每点一个坏值样本——所以这里断言的是 QualityType.Exception 而非旧的逐点 Timeout。
    /// </summary>
    private static Task ReadReturnsNearDeadline(TestContext t)
    {
        return RunAsync(async () =>
        {
            const int readTimeoutMs = 400;

            using var pty = PtyPair.Open();
            using var slave = new RtuSlave(pty, (1, new ModbusSlaveModel())) { Silent = true };
            slave.Start();

            var channel = SerialChannel(pty, "modbus-rtu", readTimeoutMs);
            var device = Unit("unit-1", 1);
            var factory = ModbusFactory.Rtu();
            var daq = factory.Create(device, channel);
            var session = new DaqSession(daq, factory.Protocol);

            var clock = Stopwatch.StartNew();
            var samples = await session.ReadAsync(Plan(device), t.Ct);
            clock.Stop();

            t.Equal(2, samples.Count, "a failed window still yields one sample per point");
            t.Equal(QualityType.Exception, samples[0].Quality,
                $"a dead link yields bad samples, not values (got {samples[0].Quality}: {samples[0].Error ?? "none"})");

            t.Ok(clock.Elapsed >= TimeSpan.FromMilliseconds(readTimeoutMs * 0.6),
                $"the read does not return instantly (took {clock.ElapsedMilliseconds} ms, deadline {readTimeoutMs} ms)");

            t.Ok(clock.Elapsed <= TimeSpan.FromMilliseconds(readTimeoutMs + 900),
                $"the read returns near the deadline, not a multiple of it (took {clock.ElapsedMilliseconds} ms)");
        });
    }

    /// <summary>T18：关闭端口必须打断阻塞中的读，否则进程退出会卡在最后一次采集上。</summary>
    private static Task CloseInterruptsBlockedRead(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            using var slave = new RtuSlave(pty, (1, new ModbusSlaveModel())) { Silent = true };
            slave.Start();

            var channel = SerialChannel(pty, "modbus-rtu", readTimeoutMs: 5000);
            var device = Unit("unit-1", 1);
            var factory = ModbusFactory.Rtu();
            var daq = factory.Create(device, channel);
            var session = new DaqSession(daq, factory.Protocol);

            var read = Task.Run(async () =>
            {
                try
                {
                    await session.ReadAsync(Plan(device), CancellationToken.None);
                }
                catch
                {
                    // 关闭期的异常类型无关紧要，这里只关心「它有没有返回」。
                }
            });

            await Task.Delay(200, t.Ct);
            t.Ok(!read.IsCompleted, "the read is genuinely blocked on the silent slave");

            var clock = Stopwatch.StartNew();
            await session.DisposeAsync();

            var finished = await Task.WhenAny(read, Task.Delay(TimeSpan.FromSeconds(2), t.Ct));
            t.Ok(finished == read, "closing the port interrupts the blocked read");
            t.Ok(clock.Elapsed < TimeSpan.FromSeconds(2),
                $"the blocked read returns within 2s of closing (took {clock.ElapsedMilliseconds} ms)");
        });
    }

    /// <summary>
    /// T15：一条 RS-485 总线上挂两台从站，并发采集时响应不能张冠李戴。
    ///
    /// 从站侧在两个方向上都做了检查：值必须来自各自站号的寄存器；并且在响应发出前
    /// 总线上不允许出现第二个请求（真正的半双工）。
    /// </summary>
    private static Task HalfDuplexDoesNotCrossResponses(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var unit1 = new ModbusSlaveModel();
            unit1.SeedHolding(100, 10, 11);

            var unit2 = new ModbusSlaveModel();
            unit2.SeedHolding(100, 20, 21);

            using var slave = new RtuSlave(pty, (1, unit1), (2, unit2));
            slave.Start();

            var channel = SerialChannel(pty, "modbus-rtu", readTimeoutMs: 500, maxConcurrency: 2);
            var cache = new PointCache();
            using var gate = new ChannelGate(2);
            var factory = ModbusFactory.Rtu();
            var options = new SchedulerOptions { Tick = TimeSpan.FromMilliseconds(10) };

            var d1 = Unit("unit-1", 1);
            var d2 = Unit("unit-2", 2);

            await using var actor1 = Legacy.Actor(d1, channel, factory, cache, gate, NullLogger.Instance, options);
            await using var actor2 = Legacy.Actor(d2, channel, factory, cache, gate, NullLogger.Instance, options);

            actor1.Start();
            actor2.Start();
            await Task.Delay(500, t.Ct);

            t.Ok(slave.RequestCount >= 6,
                $"both devices really collected ({slave.RequestCount} requests on the shared bus)");

            t.Ok(!slave.Overlapped,
                "no request hit the bus while the previous response was still pending");

            t.Ok(slave.Fault is null, $"the fake slave stayed healthy: {slave.Fault}");

            foreach (var (deviceId, want1, want2) in new[] { ("unit-1", 10d, 11d), ("unit-2", 20d, 21d) })
            {
                var s1 = cache.Get(deviceId, "p1");
                var s2 = cache.Get(deviceId, "p2");

                t.Ok(s1 is not null && s2 is not null, $"{deviceId} has samples");
                t.Equal(QualityType.Normal, s1!.Quality, $"{deviceId}.p1 quality");

                t.Equal(want1, s1.Value!.AsNumber(),
                    $"{deviceId}.p1 comes from its own unit, not the other one");
                t.Equal(want2, s2!.Value!.AsNumber(),
                    $"{deviceId}.p2 comes from its own unit, not the other one");
            }
        });
    }

    /// <summary>
    /// Modbus over Serial Line 要求两帧之间至少 3.5 个字符时间的静默。
    /// 用 300 bps 把这段静默放大到约 128 ms：没有实现时两个事务间隔只有几毫秒，
    /// 有实现时至少 100 ms，断言不会受调度抖动影响。
    /// </summary>
    private static Task RtuWaitsBetweenFrames(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new ModbusSlaveModel();
            model.SeedHolding(100, 10, 11);

            using var slave = new RtuSlave(pty, (1, model)) { ReplyDelay = TimeSpan.Zero };
            slave.Start();

            var channel = SerialChannel(pty, "modbus-rtu", readTimeoutMs: 500, baud: 300);
            var device = Unit("unit-1", 1);
            var factory = ModbusFactory.Rtu();
            var daq = factory.Create(device, channel);
            var session = new DaqSession(daq, factory.Protocol);
            await session.ProbeAsync(t.Ct);

            var spans = Plan(device).ToArray();

            var first = await session.ReadAsync(spans, t.Ct);
            var second = await session.ReadAsync(spans, t.Ct);

            t.Equal(QualityType.Normal, first[0].Quality, "the first transaction succeeds");
            t.Equal(QualityType.Normal, second[0].Quality, "the second transaction succeeds");

            await WaitForAsync(() => slave.RequestCount >= 2, t);

            var stamps = slave.RequestStamps;
            var gap = Stopwatch.GetElapsedTime(stamps[0], stamps[1]);

            t.Ok(gap >= TimeSpan.FromMilliseconds(100),
                $"consecutive requests are separated by 3.5 character times at 300 bps " +
                $"(got {gap.TotalMilliseconds:F0} ms)");

            t.Ok(slave.Fault is null, $"the fake slave stayed healthy: {slave.Fault}");
        });
    }

    /// <summary>
    /// 帧间隔计时的状态机：<see cref="SerialBus.MarkFrameEnd"/> 之后，
    /// <see cref="SerialBus.WaitFrameGapAsync"/> 必须等满静默；连续两次 MarkFrameEnd
    /// 之间每次都从新时刻重新计时。
    ///
    /// 为什么单独立这一条：protocol-status.md 承诺帧间静默「超时后同样重新计时，避免迟到
    /// 响应撞进下一次事务」。成功路径的静默由 <see cref="RtuWaitsBetweenFrames"/> 在真实
    /// tty 上量过；而「超时→重发」这条路径的重新计时，在真实 PTY 上无法稳定断言——3.5 字符
    /// 时间（300 bps 下约 128 ms）这个信号被内核伪终端的调度噪声（约 50-100 ms）淹没，
    /// 退化与否的两次请求间隔分不开。所以这里直接钉状态机本身：它是「超时后重新计时」的
    /// 底层机制，RTU/ASCII 两条链路的 RoundTripAsync 都在 finally 里调 MarkFrameEnd
    /// （源码可见），超时路径自然覆盖。
    ///
    /// 退化方向：把「MarkFrameEnd 重置 _lastFrameEnd」退化成「不重置」，则第二次
    /// WaitFrameGapAsync 仍在旧的 _lastEff 上算 elapsed，要么跳过要么等错时长，
    /// 「连续两次各自等满 gap」这条断言失败。
    /// </summary>
    private static Task SerialBusRearmsFrameGapOnMark(TestContext t)
    {
        var bus = new SerialBus
        {
            Port = "test",
            Stream = null!,
            Mutex = new SemaphoreSlim(1),
        };
        var gap = TimeSpan.FromMilliseconds(120);

        // 从未 MarkFrameEnd：_lastFrameEnd 为 0，WaitFrameGapAsync 直接返回，不等待。
        var sw = Stopwatch.StartNew();
        bus.WaitFrameGapAsync(gap, t.Ct).GetAwaiter().GetResult();
        sw.Stop();
        t.Ok(sw.Elapsed < TimeSpan.FromMilliseconds(50),
            $"never marked: the wait returns immediately (took {sw.ElapsedMilliseconds} ms)");

        // 第一次 MarkFrameEnd 后：等满 gap。
        bus.MarkFrameEnd();
        sw.Restart();
        bus.WaitFrameGapAsync(gap, t.Ct).GetAwaiter().GetResult();
        sw.Stop();
        t.Ok(sw.Elapsed >= gap - TimeSpan.FromMilliseconds(30),
            $"after the first mark the wait honours the gap (took {sw.ElapsedMilliseconds} ms, gap {gap.TotalMilliseconds} ms)");

        // 紧接着第二次 MarkFrameEnd：重新计时，再次等满 gap（而不是在上一次的残量上等待）。
        bus.MarkFrameEnd();
        sw.Restart();
        bus.WaitFrameGapAsync(gap, t.Ct).GetAwaiter().GetResult();
        sw.Stop();
        t.Ok(sw.Elapsed >= gap - TimeSpan.FromMilliseconds(30),
            $"a second mark re-arms the gap from now (took {sw.ElapsedMilliseconds} ms, gap {gap.TotalMilliseconds} ms)");

        return Task.CompletedTask;
    }

    /// <summary>
    /// FC20/21 走 RTU 串口：这条用例专门盯分帧层。
    /// FC20 的响应是「功能码 + 后续字节数 + 数据」，长度由字节数决定；
    /// 若分帧层不认识 0x14 就会按「固定 6 字节」读，把文件记录读成帧错位。
    /// </summary>
    private static Task RtuFileRecordRoundTrip(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new ModbusSlaveModel();
            model.SeedFileRecord(1, 0, 111, 222, 333);

            using var slave = new RtuSlave(pty, (1, model));
            slave.Start();

            var channel = SerialChannel(pty, "modbus-rtu");
            var device = Unit("unit-1", 1);
            var factory = ModbusFactory.Rtu();
            var daq = factory.Create(device, channel);
            var session = new DaqSession(daq, factory.Protocol);

            var point = new PointRef("recipe", AddressText.Format(PointAddress.File(1, 0)), DataType.UInt16, DataFormat.ABCD,
                Length: 2, Count: 2);

            var samples = await session.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample over a real tty");
            t.Equal(QualityType.Normal, samples[0].Quality,
                $"file record read is good (error: {samples[0].Error ?? "none"})");
            t.Equal(111d, samples[0].Value!.NumberAt(0), "first register");
            t.Equal(222d, samples[0].Value!.NumberAt(1), "second register");

            await WaitForAsync(() => slave.RequestCount >= 1, t);

            // FC20 请求帧：站号 01 | 14 | 07 | 06 | 0001 | 0000 | 0002 | CRC(2)
            var sent = Hex(slave.Requests[0]);
            t.Equal("01140706000100000002", sent[..^4],
                "the FC20 request on the wire has the documented shape");

            t.Ok(slave.Fault is null, $"the fake slave stayed healthy: {slave.Fault}");
        });
    }

    /// <summary>
    /// 帧间静默的取值规则（FR-COL-02）：低速链路按 3.5 个字符时间随波特率缩放，
    /// 但 &gt;19200 bps 的链路规范规定固定 1.75 ms，不再缩放。
    ///
    /// 为什么单独立一条：<c>serial/rtu_waits_between_frames</c> 只在 300 bps 下量到
    /// 「两次请求间隔 ≥100 ms」，验证的是「按波特率缩放」那一半；矩阵里写着的
    /// 「&gt;19200 bps 固定 1.75 ms」这个上限分支此前没有任何断言——
    /// 把它删掉（让高速链路也按字符时间缩放，在 115200 bps 下只有 0.33 ms）不会有用例失败。
    /// </summary>
    private static Task FrameGapScalesThenFloors(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 300 bps：3.5 字符 × 11 位 / 300 bps ≈ 128.3 ms。
            var slow = ModbusSerialTiming.FrameGap(300);
            t.Close(128.3, slow.TotalMilliseconds, 0.5, "3.5 character times at 300 bps");

            // 19200 bps 仍在缩放区间：3.5 × 11 / 19200 ≈ 2.005 ms。
            var atFloor = ModbusSerialTiming.FrameGap(19200);
            t.Close(2.005, atFloor.TotalMilliseconds, 0.05, "19200 bps is still scaled");

            // >19200 bps：固定 1.75 ms，与波特率无关。
            t.Close(1.75, ModbusSerialTiming.FrameGap(38400).TotalMilliseconds, 0.0001,
                "38400 bps is floored at 1.75 ms");
            t.Close(1.75, ModbusSerialTiming.FrameGap(921600).TotalMilliseconds, 0.0001,
                "921600 bps is floored at 1.75 ms");

            await Task.CompletedTask;
        });
    }

    private static async Task WaitForAsync(Func<bool> condition, TestContext t, int timeoutMs = 2000)
    {
        var clock = Stopwatch.StartNew();
        while (!condition())
        {
            if (clock.ElapsedMilliseconds > timeoutMs)
                t.Fail($"condition was not met within {timeoutMs} ms");

            await Task.Delay(10, t.Ct);
        }
    }

    private static Task RunAsync(Func<Task> body) => body();
}
