using System.Buffers.Binary;
using System.Diagnostics;
using System.Net;
using System.Net.Sockets;
using Microsoft.Extensions.Logging.Abstractions;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Modbus;
using Uic.Engine;
using Uic.Obs;
using Uic.Sim.Modbus;

namespace Uic.Tests;

/// <summary>
/// 主站 ↔ 从站回环（用例 T1/T3/T4/T6/T9/T10/T16）。
///
/// 用内置从站而不是假字节流：这才会同时走 TCP 分帧、事务号匹配、
/// 超时与异常码映射这几条真实路径。假字节流只能验证「我以为的字节」。
///
/// 串口专属的 T15/T17/T18 在 `Serial/SerialTests.cs` 里，跑在真实伪终端上；
/// 这里只保留一条 TCP 侧的沉默从站用例（T16），两条链路都要覆盖超时语义。
/// </summary>
internal static class LoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("loopback/probe_succeeds", ProbeSucceeds));
        tests.Add(new TestCase("loopback/read_returns_values_in_order", ReadReturnsValuesInOrder));
        tests.Add(new TestCase("loopback/read_maps_exception_to_quality", ReadMapsExceptionToQuality));
        tests.Add(new TestCase("loopback/write_then_read_back", WriteThenReadBack));
        tests.Add(new TestCase("loopback/write_to_missing_register_is_rejected", WriteRejectsMissingRegister));
        tests.Add(new TestCase("loopback/silent_slave_times_out", SilentSlaveTimesOut));
        tests.Add(new TestCase("loopback/write_to_silent_slave_times_out", WriteToSilentSlaveTimesOut));
        tests.Add(new TestCase("loopback/cancellation_returns_promptly", CancellationReturnsPromptly));
        tests.Add(new TestCase("loopback/close_is_idempotent", CloseIsIdempotent));
        tests.Add(new TestCase("loopback/planner_windows_round_trip", PlannerWindowsRoundTrip));
        tests.Add(new TestCase("loopback/probe_times_out", ProbeTimesOut));
        tests.Add(new TestCase("loopback/connection_refused_is_a_comm_error", ConnectionRefusedIsACommError));
        tests.Add(new TestCase("loopback/empty_batch_is_a_no_op", EmptyBatchIsANoOp));
        tests.Add(new TestCase("loopback/fragmented_response_is_reassembled", FragmentedResponseIsReassembled));
        tests.Add(new TestCase("loopback/wrong_transaction_is_rejected", WrongTransactionIsRejected));
        tests.Add(new TestCase("loopback/file_record_read_and_write_round_trip", FileRecordRoundTrip));
        tests.Add(new TestCase("loopback/file_record_write_past_length_is_rejected", FileRecordWritePastLengthIsRejected));
        tests.Add(new TestCase("loopback/missing_file_record_maps_to_address_error", MissingFileRecordMapsToAddressError));
        tests.Add(new TestCase("loopback/file_offset_is_rejected", FileOffsetIsRejected));
        tests.Add(new TestCase("loopback/bcd_round_trip", BcdRoundTrip));
        tests.Add(new TestCase("loopback/byte_order_cdab_round_trip", ByteOrderCdabRoundTrip));
    }

    private static (Channel Channel, Device Device) Setup(int port) => (
        new Channel
        {
            Id = "ch-1",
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
            Id = "slave-1",
            ChannelId = "ch-1",
            Interval = TimeSpan.FromMilliseconds(200),
            UnitId = 1,
            Timeout = TimeSpan.FromMilliseconds(500),
            Points = new List<Point>(),
        });

    private static DaqSession Open(Channel channel, Device device)
    {
        // 走真实的 ModbusFactory → ModbusDaq（Singleton 池）→ DaqSession：
        // 与调度器在 1b 的路径一致，避免「测试绿、生产走的是另一条缝」。
        return new DaqSession(ModbusFactory.Tcp().Create(device, channel), channel.Protocol);
    }

    /// <summary>
    /// 取与 <see cref="Open"/> 同一个 Singleton 实例：工厂按配置值复用 <c>ModbusDaq</c>，
    /// 这里直接按同样的 basics 拿回它，才能读到 <c>RoundTrips</c> 诊断计数。
    /// </summary>
    private static ModbusDaq DaqOf(Channel channel, Device device)
        => (ModbusDaq)ModbusDaq.InstanceAsync(
            ModbusBasics.From(device, channel, ModbusLink.Tcp)).GetAwaiter().GetResult();

    private static async Task<ModbusTcpSlaveServer> StartSlaveAsync(TestContext t, ModbusSlaveModel model)
    {
        var server = new ModbusTcpSlaveServer(IPAddress.Loopback, 0, model);
        server.Start();
        t.Ok(server.Port > 0, "the slave picked a port");
        return await Task.FromResult(server);
    }

    private static PointRef U16(string id, int offset) =>
        new(id, Address.Register("holding", offset, 1), DataType.UInt16, ByteOrder.ABCD, 1);

    private static Task ProbeSucceeds(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            await using var conn = Open(channel, device);
            await conn.ProbeAsync(t.Ct);

            // 探活读的是 0 号保持寄存器，值本身不重要，能读通就说明链路可用。
        });
    }

    private static Task ReadReturnsValuesInOrder(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedHolding(100, 10, 11, 12);
            model.SeedInput(0, 1, 2);
            model.SeedCoils(0, true, false, true, true);

            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            var points = new[]
            {
                U16("a", 100),
                U16("b", 101),
                U16("c", 102),
                new PointRef("in-0", Address.Register("input", 0, 1), DataType.UInt16, ByteOrder.ABCD, 1),
                new PointRef("coil-0", Address.Register("coil", 0, 1), DataType.Bool, ByteOrder.ABCD, 1),
                new PointRef("coil-3", Address.Register("coil", 3, 1), DataType.Bool, ByteOrder.ABCD, 1),
            };

            await using var conn = Open(channel, device);

            var spans = ReadPlanner.Plan(points);

            // holding 三点连续 → 1 个窗口；input → 1 个；coil 0 与 coil 3 之间有间隔 → 2 个。
            t.Equal(4, spans.Count, "holding / input / non-adjacent coils produce four windows");

            var samples = await conn.ReadAsync(spans, t.Ct);

            // 结果数量必须与点位数量一致，顺序也必须对齐——上层按位置分配，不做按 id 查找。
            t.Equal(points.Length, samples.Count, "one sample per point");

            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(10d, byId["a"].Value!.AsNumber(), "a");
            t.Equal(11d, byId["b"].Value!.AsNumber(), "b");
            t.Equal(12d, byId["c"].Value!.AsNumber(), "c");
            t.Equal(1d, byId["in-0"].Value!.AsNumber(), "input register");
            t.Equal(true, byId["coil-0"].Value!.Bool, "coil 0");
            t.Equal(true, byId["coil-3"].Value!.Bool, "coil 3");

            foreach (var sample in samples)
            {
                t.Equal(QualityType.Normal, sample.Quality, $"{sample.PointId}: quality");
            }
        });
    }

    private static Task ReadMapsExceptionToQuality(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            // 65535 起读 2 个寄存器越过从站地址空间：从站回异常码 02。
            var bad = new[]
            {
                new PointRef("beyond", Address.Register("holding", 65535, 2), DataType.UInt32, ByteOrder.ABCD, 2),
            };
            var spans = ReadPlanner.Plan(bad);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(spans, t.Ct);

            // 单点失败不抛异常：驱动把错误折成质量码，整轮采集继续。
            t.Equal(1, samples.Count, "the failing point still yields a sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality, "an out-of-range window maps to address_error");
            t.Ok(samples[0].Value is null, "a bad sample carries no value");

            // 越界在编码阶段就被拦住了（连一帧都不发）：这比让从站回异常码更安全。
            t.Contains(samples[0].Error ?? string.Empty, "address space", "the reason is preserved for the UI");
        });
    }

    private static Task WriteThenReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedHolding(20, 7);

            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            var point = U16("setpoint", 20);
            await using var conn = Open(channel, device);

            var write = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Number(DataType.UInt16, 42)),
            }, t.Ct);

            t.Equal(1, write.Count, "one write result");
            t.Ok(write[0].Ok, "write is accepted");
            t.Equal(QualityType.Normal, write[0].Quality, "write quality");
            t.Equal((ushort)42, model.Holding[20], "the slave actually holds the new value");

            // T7：写后回读必须一致。
            var samples = await conn.ReadAsync(ReadPlanner.Plan(new[] { point }), t.Ct);
            t.Equal(42d, samples[0].Value!.AsNumber(), "read-back matches what was written");
        });
    }

    private static Task WriteRejectsMissingRegister(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            await using var conn = Open(channel, device);

            // 写只读区（输入寄存器）必须在驱动层就被拦下，不能发到线上。
            var readOnly = new PointRef("in", Address.Register("input", 0, 1), DataType.UInt16, ByteOrder.ABCD, 1);
            var results = await conn.WriteAsync(new[]
            {
                new WriteCommand(readOnly, DataValue.Number(DataType.UInt16, 1)),
            }, t.Ct);

            t.Equal(1, results.Count, "the point still gets a result");
            t.Ok(!results[0].Ok, "write is rejected");
            t.Equal(QualityType.Exception, results[0].Quality, "a rejected write surfaces as a bad value");
            t.Contains(results[0].Error ?? string.Empty, "read-only", "the reason names the read-only area");
        });
    }

    private static Task SilentSlaveTimesOut(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 一个只 accept、永不回包的监听器：模拟地址不存在的从站（T16）。
            var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();

            var accept = Task.Run(async () =>
            {
                try
                {
                    var client = await listener.AcceptTcpClientAsync();
                    await Task.Delay(TimeSpan.FromSeconds(10));
                    client.Dispose();
                }
                catch
                {
                    // 测试结束时会打断。
                }
            });

            try
            {
                var (channel, device) = Setup(((IPEndPoint)listener.LocalEndpoint).Port);
                channel = new Channel
                {
                    Id = channel.Id,
                    Protocol = channel.Protocol,
                    Transport = channel.Transport,
                    Host = channel.Host,
                    Port = channel.Port,
                    Timeout = TimeSpan.FromMilliseconds(300),
                    ConnectTimeout = channel.ConnectTimeout,
                    MaxConcurrency = 1,
                };

                await using var conn = Open(channel, device);

                var clock = Stopwatch.StartNew();
                var samples = await conn.ReadAsync(ReadPlanner.Plan(new[] { U16("p", 0) }), t.Ct);
                clock.Stop();

                t.Equal(QualityType.Exception, samples[0].Quality,
                    "a silent slave fails the whole batch, so every point is bad");
                t.Ok(clock.Elapsed < TimeSpan.FromSeconds(5),
                    $"the read returns near the configured timeout (took {clock.ElapsedMilliseconds} ms)");
            }
            finally
            {
                listener.Stop();
                await Task.WhenAny(accept, Task.Delay(100));
            }
        });
    }

    /// <summary>
    /// 向一个只 accept、永不回包的从站写入 → 逐条结果里 <c>ok=false</c>、<c>QualityType.Exception</c>，
    /// 而不是把 <c>DriverException.Timeout</c> 抛到调用方。
    ///
    /// 写入有三态：成功（<c>ok</c>）、不可写（<c>disabled</c>）、超时（<c>timeout</c>）。
    /// 前两态各有用例（<see cref="WriteThenReadBack"/>、<see cref="WriteRejectsMissingRegister"/>），
    /// 但「写超时」此前零断言——<see cref="SilentSlaveTimesOut"/> 只测了读。写超时是最容易退化成
    /// 「整批抛异常 / 整批 500」的路径：驱动若把传输层的 <c>DriverException.Timeout</c> 直接往上抛，
    /// 调用方拿到的就是异常而不是一条带 <c>timeout</c> 质量的结果，前端无法逐点显示「这台从站慢了」，
    /// 运维也无从区分「写命令没发出去」和「命令发了但对端没回」。
    /// 用真实 TCP 沉默从站走完整分帧与超时路径，断言质量折成 <c>timeout</c> 且没有抛异常。
    /// </summary>
    private static Task WriteToSilentSlaveTimesOut(TestContext t)
    {
        return RunAsync(async () =>
        {
            var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();

            var accept = Task.Run(async () =>
            {
                try
                {
                    var client = await listener.AcceptTcpClientAsync();
                    await Task.Delay(TimeSpan.FromSeconds(10));
                    client.Dispose();
                }
                catch
                {
                    // 测试结束时会打断。
                }
            });

            try
            {
                var (channel, device) = Setup(((IPEndPoint)listener.LocalEndpoint).Port);
                channel = new Channel
                {
                    Id = channel.Id,
                    Protocol = channel.Protocol,
                    Transport = channel.Transport,
                    Host = channel.Host,
                    Port = channel.Port,
                    Timeout = TimeSpan.FromMilliseconds(300),
                    ConnectTimeout = channel.ConnectTimeout,
                    MaxConcurrency = 1,
                };

                await using var conn = Open(channel, device);

                var clock = Stopwatch.StartNew();
                var results = await conn.WriteAsync(new[]
                {
                    new WriteCommand(U16("setpoint", 0), DataValue.Number(DataType.UInt16, 7)),
                }, t.Ct);
                clock.Stop();

                t.Equal(1, results.Count, "the point still gets a per-point result");
                t.Ok(!results[0].Ok, "a write that never gets a response is not ok");
                t.Equal(QualityType.Exception, results[0].Quality,
                    "a silent slave during a write maps to a bad value, not an exception");
                t.Ok(clock.Elapsed < TimeSpan.FromSeconds(5),
                    $"the write returns near the configured timeout (took {clock.ElapsedMilliseconds} ms)");
            }
            finally
            {
                listener.Stop();
                await Task.WhenAny(accept, Task.Delay(100));
            }
        });
    }

    private static Task CancellationReturnsPromptly(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 连接到不存在的端口会快速失败；这里要验证的是「已取消的令牌不会被忽略」。
            var model = new ModbusSlaveModel();
            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            await using var conn = Open(channel, device);

            using var cts = new CancellationTokenSource();
            await cts.CancelAsync();

            var clock = Stopwatch.StartNew();
            try
            {
                await conn.ReadAsync(ReadPlanner.Plan(new[] { U16("p", 0) }), cts.Token);
                t.Fail("a cancelled read must not succeed silently");
            }
            catch (OperationCanceledException)
            {
                // 预期路径。
            }

            clock.Stop();
            t.Ok(clock.Elapsed < TimeSpan.FromMilliseconds(500),
                $"cancellation is observed promptly (took {clock.ElapsedMilliseconds} ms)");
        });
    }

    private static Task CloseIsIdempotent(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            var conn = Open(channel, device);
            await conn.ProbeAsync(t.Ct);

            await conn.DisposeAsync();
            await conn.DisposeAsync();
            await conn.DisposeAsync();

            // T10：连续关闭不得抛异常。
        });
    }

    private static Task PlannerWindowsRoundTrip(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            for (var i = 0; i < 200; i++) model.Holding[i] = (ushort)i;

            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            var points = Enumerable.Range(0, 200).Select(i => U16("p" + i, i)).ToArray();
            var spans = ReadPlanner.Plan(points);

            t.Equal(2, spans.Count, "200 registers need two windows");

            await using var conn = Open(channel, device);

            var samples = await conn.ReadAsync(spans, t.Ct);

            t.Equal(200, samples.Count, "every point is read");

            // 每个值都必须落在自己的地址上：窗口切分错了，这里会整体错位。
            foreach (var sample in samples)
            {
                var expected = double.Parse(sample.PointId[1..], System.Globalization.CultureInfo.InvariantCulture);
                t.Equal(expected, sample.Value!.AsNumber(), $"{sample.PointId}");
            }

            // 往返次数不退化：200 个连续寄存器必须被合并成 2 个窗口（125 + 75）。
            // 若驱动把 ReadSpan 的边界当成窗口、或退化成「一点一帧」，这里会 FAIL。
            var daq = DaqOf(channel, device);
            var before = daq.RoundTrips;
            var again = await conn.ReadAsync(ReadPlanner.Plan(
                Enumerable.Range(0, 200).Select(i => U16("p" + i, i)).ToArray()), t.Ct);
            t.Equal(2, (int)(daq.RoundTrips - before),
                "200 registers are still merged into two windows, not one point-one-frame");
            t.Equal(200, again.Count, "the second pass reads every point again");
        });
    }

    /// <summary>
    /// 连不上必须折成 `comm_error`，且**可重试**。
    ///
    /// 故障注入矩阵第 1 类「连接拒绝」此前没有真实注入点——`probe_times_out` 验的是
    /// 端口收连接但不回包（超时），是另一类故障。这条用例指向一个**没人监听**的端口，
    /// 走的是 `TcpByteStream.ConnectAsync` 里 `SocketException` → `DriverException.Connection`
    /// 的真实分支。
    ///
    /// 「可重试」这一点必须钉住：连接被拒与地址错误在上层看起来都是「这一个点读不到」，
    /// 但前者下一秒可能就好了，后者再试一万次也一样。混成永久错误会让设备在从站重启后
    /// 一直停在熔断状态，等运维去手工点一下。
    /// </summary>
    private static Task ConnectionRefusedIsACommError(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 先占一个端口再放掉：拿到一个几乎肯定没人监听的端口号，
            // 比硬编码 1 号端口更可靠（某些环境里低端口会被守护进程占着）。
            int port;
            var probe = new TcpListener(IPAddress.Loopback, 0);
            probe.Start();
            port = ((IPEndPoint)probe.LocalEndpoint).Port;
            probe.Stop();

            var (channel, device) = Setup(port);
            await using var conn = Open(channel, device);

            var clock = Stopwatch.StartNew();

            // 探活是唯一会把异常抛出来的入口，先用它钉住错误分类。
            try
            {
                await conn.ProbeAsync(t.Ct);
                t.Fail("probing a closed port must not succeed");
            }
            catch (DriverException ex)
            {
                t.Equal(ErrorKind.Connection, ex.Kind, "a refused connection is a connection error");
                t.Ok(ex.Temporary, "a refused connection is temporary: the peer may come back");
                t.Contains(ex.Message, $"127.0.0.1:{port}", "the message names the endpoint that failed");
            }

            t.Ok(clock.Elapsed < TimeSpan.FromSeconds(5),
                $"refusal is reported immediately, not after the connect timeout (took {clock.ElapsedMilliseconds} ms)");

            // 读路径不抛：每个点位各自得到一条带原因的 comm_error 样本，其余窗口照常返回。
            var samples = await conn.ReadAsync(ReadPlanner.Plan(new[] { U16("p", 0) }), t.Ct);

            t.Equal(1, samples.Count, "the unreachable point still yields a sample");
            t.Equal(QualityType.Exception, samples[0].Quality, "a refused connection fails the whole batch");
            t.Ok(samples[0].Value is null, "no value is invented for an unreachable device");
            t.Contains(samples[0].Error ?? string.Empty, "connect",
                "the reason says the connect attempt failed");
        });
    }

    private static Task ProbeTimesOut(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 只 accept、不回包：探活必须在超时内失败，并且标记为「可重试」。
            var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();

            var accept = Task.Run(async () =>
            {
                try
                {
                    var client = await listener.AcceptTcpClientAsync();
                    await Task.Delay(TimeSpan.FromSeconds(10));
                    client.Dispose();
                }
                catch
                {
                    // 测试结束时会打断。
                }
            });

            try
            {
                var (channel, device) = Setup(((IPEndPoint)listener.LocalEndpoint).Port);
                await using var conn = Open(channel, device);

                var clock = Stopwatch.StartNew();
                try
                {
                    await conn.ProbeAsync(t.Ct);
                    t.Fail("probing a silent slave must not succeed");
                }
                catch (DriverException ex)
                {
                    t.Equal(ErrorKind.Connection, ex.Kind,
                        "the adapter reports a failed probe as a connection error");
                    t.Ok(ex.Temporary, "timeouts are temporary: the caller may retry");
                    t.Contains(ex.Message, "timed out", "the underlying timeout reason is preserved");
                }

                clock.Stop();
                t.Ok(clock.Elapsed < TimeSpan.FromSeconds(5),
                    $"probe returns near the configured timeout (took {clock.ElapsedMilliseconds} ms)");
            }
            finally
            {
                listener.Stop();
                await Task.WhenAny(accept, Task.Delay(100));
            }
        });
    }

    private static Task EmptyBatchIsANoOp(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            await using var conn = Open(channel, device);

            // T5：空批量既不能抛异常，也不能发一个功能码为 0 的帧出去。
            var samples = await conn.ReadAsync(Array.Empty<ReadSpan>(), t.Ct);
            t.Equal(0, samples.Count, "reading nothing yields nothing");

            var writes = await conn.WriteAsync(Array.Empty<WriteCommand>(), t.Ct);
            t.Equal(0, writes.Count, "writing nothing yields nothing");
        });
    }

    private static Task FragmentedResponseIsReassembled(TestContext t)
    {
        return RunAsync(async () =>
        {
            // T12：响应分片到达。真实网络本来就会这样交付，但很少在测试里发生，
            // 于是「读满一个整包」这条路径常年没人验证。
            var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();

            var server = Task.Run(async () =>
            {
                try
                {
                    using var client = await listener.AcceptTcpClientAsync();
                    await using var stream = client.GetStream();

                    var mbap = new byte[7];
                    await stream.ReadExactlyAsync(mbap);

                    var length = BinaryPrimitives.ReadUInt16BigEndian(mbap.AsSpan(4, 2));
                    var pdu = new byte[length - 1];
                    await stream.ReadExactlyAsync(pdu);

                    // 读 100..101 两个保持寄存器的响应：值为 10 / 11。
                    var response = Convert.FromHexString("000100000007010304000A000B");

                    // 事务号必须回显，否则驱动会把它当成迟到的旧响应丢弃。
                    mbap.AsSpan(0, 2).CopyTo(response);

                    var cuts = new[] { 0, 3, 9, response.Length };
                    for (var i = 0; i < cuts.Length - 1; i++)
                    {
                        await stream.WriteAsync(response.AsMemory(cuts[i], cuts[i + 1] - cuts[i]));
                        await stream.FlushAsync();
                        await Task.Delay(15);
                    }
                }
                catch
                {
                    // 测试结束时会打断。
                }
            });

            try
            {
                var (channel, device) = Setup(((IPEndPoint)listener.LocalEndpoint).Port);
                await using var conn = Open(channel, device);

                var points = new[] { U16("p1", 100), U16("p2", 101) };
                var samples = await conn.ReadAsync(ReadPlanner.Plan(points), t.Ct);

                t.Equal(2, samples.Count, "both points are decoded from the fragmented response");
                t.Equal(QualityType.Normal, samples[0].Quality, "quality is good despite the split");
                t.Equal(10d, samples[0].Value!.AsNumber(), "p1");
                t.Equal(11d, samples[1].Value!.AsNumber(), "p2");
            }
            finally
            {
                listener.Stop();
                await Task.WhenAny(server, Task.Delay(100));
            }
        });
    }

    /// <summary>
    /// TCP 事务号校验：响应的事务号与请求不一致，必须报协议错，而不是把「链路上别人的
    /// 响应」或「上一次超时的迟到响应」当成这次读的结果。`protocol-status.md` 明确承诺
    /// 这条（「事务号不匹配直接丢弃」），但此前只有分片用例路过——它主动回显事务号，
    /// 从没让事务号不匹配过。
    ///
    /// 用一个「值完全合法、只有事务号不对」的响应来证明：只看值不看事务号的实现会
    /// 把它当成 10/11 读成功，而真实现必须拒绝。这就是不校验事务号在线上最危险的后果
    /// ——一次超时后的迟到响应被下一次读吞掉，值看起来「对」，其实张冠李戴。
    /// </summary>
    private static Task WrongTransactionIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();

            var server = Task.Run(async () =>
            {
                try
                {
                    using var client = await listener.AcceptTcpClientAsync();
                    await using var stream = client.GetStream();

                    var mbap = new byte[7];
                    await stream.ReadExactlyAsync(mbap);
                    var length = BinaryPrimitives.ReadUInt16BigEndian(mbap.AsSpan(4, 2));
                    var pdu = new byte[length - 1];
                    await stream.ReadExactlyAsync(pdu);

                    var requestTx = BinaryPrimitives.ReadUInt16BigEndian(mbap);

                    // 探活读的是保持寄存器 0、数量 1；这条响应（FC03、字节数 2、
                    // 一个寄存器值 10）对那次请求本可以完美解码成 Good。只把事务号换成
                    // 「不是这次请求」的号——于是不校验事务号的实现会把它当成 10 读成功，
                    // 而真实现必须拒绝。这就是不校验事务号在线上最危险的后果：一次超时后的
                    // 迟到响应被下一次读吞掉，值看起来「对」，其实张冠李戴。
                    var response = Convert.FromHexString("000100000005000302000A");
                    BinaryPrimitives.WriteUInt16BigEndian(response, (ushort)(requestTx + 1));

                    await stream.WriteAsync(response);
                    await stream.FlushAsync();
                    await Task.Delay(100);
                }
                catch
                {
                    // 测试结束时会打断。
                }
            });

            try
            {
                var (channel, device) = Setup(((IPEndPoint)listener.LocalEndpoint).Port);
                await using var conn = Open(channel, device);

                try
                {
                    await conn.ProbeAsync(t.Ct);
                    t.Fail("a response with the wrong transaction id must not be accepted");
                }
                catch (DriverException ex)
                {
                    t.Equal(ErrorKind.Connection, ex.Kind,
                        "the adapter reports a failed probe as a connection error");
                    t.Contains(ex.Message, "transaction mismatch",
                        "the reason names the transaction check");
                }
            }
            finally
            {
                listener.Stop();
                await Task.WhenAny(server, Task.Delay(100));
            }
        });
    }

    private static PointRef FileU16(string id, int fileId, int recordId, int registers = 1) =>
        new(id, Address.File(fileId, recordId), DataType.UInt16, ByteOrder.ABCD,
            Length: registers, Count: registers > 1 ? registers : 0);

    /// <summary>
    /// FC20/21 走完整主从回环：写进文件记录、当场从从站模型核对、再读回来。
    /// 用内置从站而不是假字节流，才会真的经过 FC21 请求编码、从站记录写入、
    /// FC20 响应解析这条真实路径。
    /// </summary>
    private static Task FileRecordRoundTrip(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedFileRecord(1, 0, 100, 200, 300);

            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            // 一条文件记录 3 个寄存器；点位读前 2 个。
            var point = FileU16("recipe-a", 1, 0, registers: 2);

            await using var conn = Open(channel, device);

            // 先读：从站模型里预置的是 100/200。
            var read = await conn.ReadAsync(ReadPlanner.Plan(new[] { point }), t.Ct);
            t.Equal(1, read.Count, "one sample for a file point");
            t.Equal(QualityType.Normal, read[0].Quality, "file read quality");
            t.Equal(100d, read[0].Value!.NumberAt(0), "first register of the record");
            t.Equal(200d, read[0].Value!.NumberAt(1), "second register of the record");

            // 再写：整条记录前 2 个寄存器改成 7/8。
            var write = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Numbers(DataType.UInt16, new[] { 7d, 8d })),
            }, t.Ct);

            t.Equal(1, write.Count, "one write result");
            t.Ok(write[0].Ok, $"file write is accepted: {write[0].Error}");
            t.Equal(QualityType.Normal, write[0].Quality, "file write quality");
            t.Equal((ushort)7, model.GetFileRecord(1, 0)![0], "the slave record holds the new first register");
            t.Equal((ushort)8, model.GetFileRecord(1, 0)![1], "the slave record holds the new second register");
            t.Equal((ushort)300, model.GetFileRecord(1, 0)![2], "the untouched third register is preserved");

            // 写后回读必须一致。
            var again = await conn.ReadAsync(ReadPlanner.Plan(new[] { point }), t.Ct);
            t.Equal(7d, again[0].Value!.NumberAt(0), "read-back matches what was written");
            t.Equal(8d, again[0].Value!.NumberAt(1), "read-back matches what was written");
        });
    }

    /// <summary>
    /// 文件记录的长度在**首次写入时定型**：之后只能更新已有长度的前一段，超出长度必须
    /// 被从站以异常码 02（非法数据地址）拒绝。
    ///
    /// 为什么这条必须单独钉住：允许「写多长就长多长」的话，同一个文件号/记录号在不同时刻
    /// 会有不同的记录长度，回读时按点位声明的长度取到的就是错位的一段——值看起来是合法数字，
    /// 实际是「上一次写短、这一次写长」造成的静默错位，比直接失败难查得多。§2.2 明写这条
    /// 冻结规则，但既有的 `file_record_read_and_write_round_trip` 只写记录**内部**的前两段
    /// （长度足够），从不越过定型长度，所以「超出 → 02」这半条分支此前零断言：
    /// 把 `TryWriteFileRecord` 里 `values.Length > existing.Length` 那道判断删掉，写入
    /// 会被静默接受、用例照常全绿。四条断言各钉一件事（被拒 / 归 address_error / 长度不变 / 原值未改），
    /// 可分别扰动证明。
    /// </summary>
    private static Task FileRecordWritePastLengthIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            // 记录定型为 2 个寄存器（第一次 SeedFileRecord 即定型）。
            model.SeedFileRecord(1, 0, 100, 200);

            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            // 点位声明 4 个寄存器：比从站记录已有的 2 个还长，越过了定型长度。
            var point = FileU16("overlong", 1, 0, registers: 4);

            await using var conn = Open(channel, device);
            var write = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Numbers(DataType.UInt16, new double[] { 7, 8, 9, 10 })),
            }, t.Ct);

            // 从站回异常码 02 → 驱动折成逐点失败，而不是抛异常（写入不能「部分成功」）。
            t.Ok(!write[0].Ok, $"a write past the record length is not ok: {write[0].Error}");

            // 02 是「非法数据地址」：走写路径的异常码映射，折成 address_error（不参与熔断）。
            t.Equal(QualityType.DataTypeError, write[0].Quality, "writing past the record length is an address error");

            // 关键：被拒绝的写入既不能把记录「撑长」，也不能改掉已有寄存器的值。
            var record = model.GetFileRecord(1, 0)!;
            t.Equal(2, record.Length, "the record length is frozen at its first write");
            t.Equal((ushort)100, record[0], "a rejected over-length write leaves the record untouched");
        });
    }

    /// <summary>
    /// 不存在的文件/记录必须折成 address_error，而不是「读回一串 0」：
    /// 0 是一个合法读数，运维会把「没有这个记录」当成「记录被清零」。
    /// </summary>
    private static Task MissingFileRecordMapsToAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            var point = FileU16("ghost", 9, 9);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(ReadPlanner.Plan(new[] { point }), t.Ct);

            t.Equal(1, samples.Count, "the failing point still yields a sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality, "a missing record maps to address_error");
            t.Ok(samples[0].Value is null, "a bad sample carries no value");
        });
    }

    /// <summary>
    /// 文件寻址没有「记录内偏移」：FC20/21 的引用是「文件号 + 记录号 + 记录长度」。
    /// 配了非 0 的 offset 却静默忽略，读到的是「从记录头开始的一段」——值像对的、位置全错。
    /// </summary>
    private static Task FileOffsetIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            model.SeedFileRecord(1, 0, 11, 22, 33);

            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            var point = new PointRef("shifted", Address.File(1, 0, offset: 1),
                DataType.UInt16, ByteOrder.ABCD, 1);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(ReadPlanner.Plan(new[] { point }), t.Ct);

            t.Equal(1, samples.Count, "the rejected point still yields a sample");
            t.Ok(samples[0].Value is null, "no value is produced for a rejected offset");
            t.Equal(QualityType.DataTypeError, samples[0].Quality, "a non-zero file offset is an address error");
            t.Contains(samples[0].Error ?? string.Empty, "record-internal offset",
                "the reason explains that file addressing has no offset");
        });
    }

    /// <summary>
    /// BCD 走完整读写回环：从站里存的是 <b>十进制位</b> 的十六进制编码（0x1234 表示十进制 1234），
    /// 驱动必须按 BCD 解释。这一条同时验证「点位声明的 Bcd16/Bcd32 直达驱动、没有被归一成 UInt16」——
    /// 一旦被归一，1234 会被读成 0x1234=4660、写也会被写成二进制 5678，断言立刻 FAIL。
    /// </summary>
    private static Task BcdRoundTrip(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            // BCD 的存储是「十进制位的十六进制」：1234 → 0x1234；12345678 → 0x1234/0x5678。
            model.SeedHolding(0, 0x1234);
            model.SeedHolding(10, 0x1234, 0x5678);

            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            var bcd16 = new PointRef("bcd16", Address.Register("holding", 0, 1), DataType.Bcd16, ByteOrder.ABCD, 1);
            var bcd32 = new PointRef("bcd32", Address.Register("holding", 10, 2), DataType.Bcd32, ByteOrder.ABCD, 2);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(ReadPlanner.Plan(new[] { bcd16, bcd32 }), t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, "bcd16 quality");
            t.Equal(1234d, samples[0].Value!.AsNumber(), "bcd16 is decoded as BCD 1234, not binary 0x1234");
            t.Equal(12345678d, samples[1].Value!.AsNumber(), "bcd32 is decoded as BCD 12345678");

            // 写方向同样按 BCD：5678 → 0x5678，而不是二进制 5678（0x162E）。
            var write = await conn.WriteAsync(new[]
            {
                new WriteCommand(bcd16, DataValue.Number(DataType.Bcd16, 5678)),
            }, t.Ct);

            t.Equal(1, write.Count, "one write result");
            t.Ok(write[0].Ok, $"BCD write is accepted: {write[0].Error}");
            t.Equal((ushort)0x5678, model.Holding[0], "the BCD write stored decimal digits 5678, not binary");
        });
    }

    /// <summary>
    /// 字节序必须来自点位声明（这里是 CDAB），而不是驱动里写死一个。
    ///
    /// 用「从站里存 0x0000/0x3F80、CDAB 解释成 1.0」钉住：若解码忽略了点位字节序（退化成 ABCD），
    /// 同样的两个寄存器会被当成 0x00003F80（一个约 2.2e-41 的 float），断言 FAIL。
    /// 写回同一帧也核对了寄存器顺序，确保编码方向同样吃 CDAB。
    /// </summary>
    private static Task ByteOrderCdabRoundTrip(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new ModbusSlaveModel();
            await using var server = await StartSlaveAsync(t, model);
            var (channel, device) = Setup(server.Port);

            var point = new PointRef("f32", Address.Register("holding", 0, 2), DataType.Float32, ByteOrder.CDAB, 2);

            await using var conn = Open(channel, device);

            // 写 1.0（big-endian 0x3F800000）：CDAB 下线上寄存器应是 0x0000、0x3F80。
            var write = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Number(DataType.Float32, 1.0)),
            }, t.Ct);

            t.Equal(1, write.Count, "one write result");
            t.Ok(write[0].Ok, $"write is accepted: {write[0].Error}");
            t.Equal((ushort)0x0000, model.Holding[0], "CDAB writes the low word first");
            t.Equal((ushort)0x3F80, model.Holding[1], "CDAB writes the high word second");

            // 回读同样按 CDAB 解释，必须得到 1.0。
            var samples = await conn.ReadAsync(ReadPlanner.Plan(new[] { point }), t.Ct);
            t.Equal(1, samples.Count, "one sample");
            t.Equal(QualityType.Normal, samples[0].Quality, "read quality");
            t.Close(1.0, samples[0].Value!.AsNumber(), 1e-9, "the declared CDAB byte order is applied");
        });
    }

    private static Task RunAsync(Func<Task> body) => body();

}
