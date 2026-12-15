using System.Net;
using System.Net.Sockets;
using Uic.Codec.S7;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.S7;
using Uic.Sim.S7;

namespace Uic.Tests;

/// <summary>
/// Fetch/Write 主站 ↔ 内置从站回环，外加从站处理器的纯函数验收。
///
/// 用真 TCP 而不是假字节流：这样「16 字节头 + 从已发请求推导的数据段长度」这条
/// 分帧规则走真实路径。它最容易在这里坏——应答头里没有数据长度字段，读多读少
/// 都不会报错，只会让下一帧错位（现象是「读几个点之后全乱」）。
/// </summary>
internal static class FetchWriteLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        // 从站处理器（纯函数，不碰套接字）
        tests.Add(new TestCase("fetchwrite/slave_fetch_returns_data", SlaveFetchReturnsData));
        tests.Add(new TestCase("fetchwrite/slave_write_stores_data", SlaveWriteStoresData));
        tests.Add(new TestCase("fetchwrite/slave_missing_db_returns_error_2", SlaveMissingDbReturnsError2));
        tests.Add(new TestCase("fetchwrite/slave_out_of_range_returns_error_3", SlaveOutOfRangeReturnsError3));
        tests.Add(new TestCase("fetchwrite/slave_invalid_org_returns_error_6", SlaveInvalidOrgReturnsError6));
        tests.Add(new TestCase("fetchwrite/slave_m_write_out_of_range_drops_connection", SlaveMWriteOutOfRangeDrops));

        // 主站 ↔ 从站回环
        tests.Add(new TestCase("fetchwrite/probe_establishes_session", ProbeEstablishesSession));
        tests.Add(new TestCase("fetchwrite/read_db_bytes", ReadDbBytes));
        tests.Add(new TestCase("fetchwrite/read_mixed_areas", ReadMixedAreas));
        tests.Add(new TestCase("fetchwrite/read_bit_address", ReadBitAddress));
        tests.Add(new TestCase("fetchwrite/db_bool_read_odd_byte", DbBoolReadOddByte));
        tests.Add(new TestCase("fetchwrite/m_bool_at_area_end_reads_one_byte", MBoolAtAreaEndReadsOneByte));
        tests.Add(new TestCase("fetchwrite/write_then_read_back", WriteThenReadBack));
        tests.Add(new TestCase("fetchwrite/write_bit_toggles_only_that_bit", WriteBitTogglesOnlyThatBit));
        tests.Add(new TestCase("fetchwrite/read_beyond_block_is_address_error", ReadBeyondBlockIsAddressError));
        tests.Add(new TestCase("fetchwrite/db_odd_offset_is_address_error", DbOddOffsetIsAddressError));
        tests.Add(new TestCase("fetchwrite/db_odd_length_is_address_error", DbOddLengthIsAddressError));
        tests.Add(new TestCase("fetchwrite/tc_area_is_rejected", TcAreaIsRejected));
        tests.Add(new TestCase("fetchwrite/write_boundary_closes_connection", WriteBoundaryClosesConnection));
        tests.Add(new TestCase("fetchwrite/reconnect_after_peer_closes", ReconnectAfterPeerCloses));
        tests.Add(new TestCase("fetchwrite/silent_plc_times_out", SilentPlcTimesOut));
        tests.Add(new TestCase("fetchwrite/basics_maps_channel", BasicsMapsChannel));

        // 窗口合并（一帧一个地址，合并是唯一的效率杠杆）
        tests.Add(new TestCase("fetchwrite/consecutive_points_share_one_frame", ConsecutivePointsShareOneFrame));
        tests.Add(new TestCase("fetchwrite/non_consecutive_points_use_separate_frames", NonConsecutivePointsUseSeparateFrames));
        tests.Add(new TestCase("fetchwrite/db_merge_keeps_even_length", DbMergeKeepsEvenLength));
        tests.Add(new TestCase("fetchwrite/bool_points_do_not_join_windows", BoolPointsDoNotJoinWindows));
        tests.Add(new TestCase("fetchwrite/merge_respects_max_data_bytes", MergeRespectsMaxDataBytes));
    }

    // ── 从站处理器 ──────────────────────────────────────────────────────

    private static Task SlaveFetchReturnsData(TestContext t)
    {
        var model = new FetchWriteSlaveModel();
        model.SeedDataBlock(1, 0, 0xDE, 0xAD, 0xBE, 0xEF);

        // FETCH DB1，DW 0，2 字 = 4 字节。
        var request = Convert.FromHexString("5335100103050308010100000002FF02");
        var response = FetchWriteSlaveHandler.Handle(model, request);

        t.Ok(response is not null, "a FETCH inside the block is answered");
        t.Equal("5335100103060F0300FF070000000000DEADBEEF", Hex(response!),
            "the response header is 16 bytes and the data starts at offset 16");

        return Task.CompletedTask;
    }

    private static Task SlaveWriteStoresData(TestContext t)
    {
        var model = new FetchWriteSlaveModel();
        model.DataBlock(2);

        // WRITE DB2，DW 100（字节 200），1 字，数据 AB CD。
        var request = Convert.FromHexString("5335100103030308010200640001FF02ABCD");
        var response = FetchWriteSlaveHandler.Handle(model, request);

        t.Equal("5335100103040F0300FF070000000000", Hex(response!),
            "a write ack is a bare 16-byte header");
        t.Equal(0xAB, model.DataBlock(2)[200], "DB2.DBB200");
        t.Equal(0xCD, model.DataBlock(2)[201], "DB2.DBB201");

        return Task.CompletedTask;
    }

    private static Task SlaveMissingDbReturnsError2(TestContext t)
    {
        var model = new FetchWriteSlaveModel(); // DB1 未装载

        var request = Convert.FromHexString("5335100103050308010100000002FF02");
        var response = FetchWriteSlaveHandler.Handle(model, request);

        t.Equal((byte)2, response![8], "a DB that is not loaded answers error 2");
        t.Equal(16, response.Length, "an error response carries no data");

        return Task.CompletedTask;
    }

    private static Task SlaveOutOfRangeReturnsError3(TestContext t)
    {
        var model = new FetchWriteSlaveModel();
        model.DataBlock(1, 16);

        // DB1，DW 100 = 字节 200，超出 16 字节的块。
        var request = Convert.FromHexString("5335100103050308010100640001FF02");
        var response = FetchWriteSlaveHandler.Handle(model, request);

        t.Equal((byte)3, response![8], "a read beyond the block answers error 3");

        return Task.CompletedTask;
    }

    private static Task SlaveInvalidOrgReturnsError6(TestContext t)
    {
        var model = new FetchWriteSlaveModel();

        // ORG 0x06（T/C 的候选编码）——官方 16 字节头文档没有定义它。
        var request = Convert.FromHexString("5335100103050308060000000001FF02");
        var response = FetchWriteSlaveHandler.Handle(model, request);

        t.Equal((byte)6, response![8], "an unknown ORG ID answers error 6");

        return Task.CompletedTask;
    }

    private static Task SlaveMWriteOutOfRangeDrops(TestContext t)
    {
        var model = new FetchWriteSlaveModel();

        // WRITE M:8191，2 字节 → 越过 8192 字节的区边界。
        // 官方明示例外：M/I/Q 的 WRITE 越界时 PLC 不回错误码，直接断链。
        var request = Convert.FromHexString("533510010303030802001FFF0002FF020000");
        var response = FetchWriteSlaveHandler.Handle(model, request);

        t.Ok(response is null, "an out-of-range M write drops the connection instead of answering");

        return Task.CompletedTask;
    }

    // ── 回环 ────────────────────────────────────────────────────────────

    private static (Channel Channel, Device Device) Setup(int port) => (
        new Channel
        {
            Id = "fw-ch",
            Protocol = "siemens-fetch-write",
            Transport = "tcp",
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(900),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = "plc-1",
            ChannelId = "fw-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(600),
            Labels = new Dictionary<string, string>(StringComparer.Ordinal),
            Points = new List<Point>(),
        });

    private static DaqSession Open(Channel channel, Device device)
        // 走真实的 FetchWriteFactory → FetchWriteDaq（单例池）→ DaqSession：
        // 与调度器的路径一致，避免「测试绿、生产走的是另一条缝」。
        => new(new FetchWriteFactory().Create(device, channel), channel.Protocol);

    private static async Task<FetchWriteTcpSlaveServer> StartSlaveAsync(FetchWriteSlaveModel model)
    {
        var server = new FetchWriteTcpSlaveServer(IPAddress.Loopback, 0, model);
        server.Start();
        await Task.Yield();
        return server;
    }

    private static PointRef U16(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef I32(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.Int32, DataFormat.ABCD, 2);

    private static PointRef Bit(string id, string area, int offset, int bit) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset, bit)), DataType.Bool, DataFormat.ABCD, 1);

    private static Task ProbeEstablishesSession(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            await using var conn = Open(channel, device);
            await conn.ProbeAsync(t.Ct);

            // 没有握手，但探活要读一个字节（M:0）确认读路径通。
            t.Ok(model.RequestCount >= 1, $"the probe talked Fetch/Write (requests: {model.RequestCount})");
        });
    }

    private static Task ReadDbBytes(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            model.SeedDataBlock(1, 0, 0x12, 0x34);
            model.SeedDataBlock(1, 4, 0xFF, 0xFE);
            model.SeedDataBlock(1, 8, 0xFF, 0xFF, 0xFF, 0xFF);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { U16("a", "db1", 0), U16("b", "db1", 4), I32("c", "db1", 8) };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(points.Length, samples.Count, "one sample per point");
            t.Equal(4660d, byId["a"].Value!.AsNumber(), "DB1.DBW0 = 0x1234");
            t.Equal(65534d, byId["b"].Value!.AsNumber(), "DB1.DBW4 = 0xFFFE is unsigned");
            t.Equal(-1d, byId["c"].Value!.AsNumber(), "DB1.DBD8 is a signed 32-bit");
            t.Equal(QualityType.Normal, byId["a"].Quality, "quality");
        });
    }

    private static Task ReadMixedAreas(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            model.Inputs[2] = 0x00;
            model.Inputs[3] = 0x2A;
            model.Outputs[0] = 0x01;
            model.Outputs[1] = 0x02;
            model.Flags[6] = 0x00;
            model.Flags[7] = 0x63;
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { U16("i", "i", 2), U16("q", "q", 0), U16("m", "m", 6) };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(42d, byId["i"].Value!.AsNumber(), "I:2 = 0x002A");
            t.Equal(258d, byId["q"].Value!.AsNumber(), "Q:0 = 0x0102");
            t.Equal(99d, byId["m"].Value!.AsNumber(), "M:6 = 0x0063");
        });
    }

    private static Task ReadBitAddress(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            model.SeedFlagBit(5, 2, true);
            model.SeedFlagBit(5, 3, false);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { Bit("on", "m", 5, 2), Bit("off", "m", 5, 3) };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(true, byId["on"].Value!.Bool, "M:5.2");
            t.Equal(false, byId["off"].Value!.Bool, "M:5.3");
        });
    }

    private static Task DbBoolReadOddByte(TestContext t)
    {
        return RunAsync(async () =>
        {
            // DB 的位读的是**所在字**（2 字节），目标字节是 offset % 2。
            // 字节 3 是奇数：DW = 1，字覆盖字节 2..3，目标字节是字内的高字节（index 1）。
            var model = new FetchWriteSlaveModel();
            model.SeedDataBlock(1, 2, 0x00, 0b0000_0100);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { Bit("b2", "db1", 3, 2), Bit("b0", "db1", 3, 0) };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(true, byId["b2"].Value!.Bool, "DB1:3.2 reads bit 2 of byte 3");
            t.Equal(false, byId["b0"].Value!.Bool, "DB1:3.0 is clear");
        });
    }

    private static Task MBoolAtAreaEndReadsOneByte(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 位读只取**所在字节**（M/I/Q）或所在字（DB），不是 PointRef.ByteLength
            // 给出的 2 字节。这一条把「特判」钉在区边界上：M 区 8192 字节，
            // 最后一个字节 8191 起读 1 字节合法，读 2 字节就越界（PLC 回错误码 3）。
            // 若照 ByteLength 读 2 字节，这个点会静默变成坏值。
            var model = new FetchWriteSlaveModel();
            model.SeedFlagBit(8191, 3, true);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { Bit("end", "m", 8191, 3) };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality,
                $"the last byte of M is readable ({samples[0].Error})");
            t.Equal(true, samples[0].Value!.Bool, "M:8191.3");
        });
    }

    private static Task WriteThenReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            model.DataBlock(3);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = I32("setpoint", "db3", 10);

            await using var conn = Open(channel, device);

            var writes = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Number(DataType.Int32, 1234)),
            }, t.Ct);

            t.Equal(1, writes.Count, "one result");
            t.Ok(writes[0].Ok, $"write accepted ({writes[0].Error})");
            t.Equal(QualityType.Normal, writes[0].Quality, "write quality");

            // 从站内存里必须真的改了：这是「驱动写对了」而不是「驱动以为写对了」。
            var block = model.DataBlock(3);
            t.Equal(0x00, block[10], "DB3.DBB10");
            t.Equal(0x00, block[11], "DB3.DBB11");
            t.Equal(0x04, block[12], "DB3.DBB12");
            t.Equal(0xD2, block[13], "DB3.DBB13 = 1234");

            var samples = await conn.ReadAsync(new[] { point }, t.Ct);
            t.Equal(1234d, samples[0].Value!.AsNumber(), "read back");
        });
    }

    private static Task WriteBitTogglesOnlyThatBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            model.Flags[5] = 0b1111_1111;
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = Bit("flag", "m", 5, 2);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Boolean(false)),
            }, t.Ct);

            t.Ok(writes[0].Ok, $"bit write accepted ({writes[0].Error})");

            // 读-改-写：只有目标位变了，同字节其它位必须原样。
            t.Equal(0b1111_1011, model.Flags[5], "only bit 2 was cleared");
        });
    }

    private static Task ReadBeyondBlockIsAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            model.DataBlock(1, 16);
            model.SeedDataBlock(1, 0, 0x00, 0x07);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[]
            {
                U16("ok", "db1", 0),
                U16("far", "db1", 200), // 超出 16 字节的块
            };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(7d, byId["ok"].Value!.AsNumber(), "the in-range point still reads");
            t.Ok(byId["far"].Value is null, "the out-of-range point has no value");
            t.Ok(byId["far"].Quality != QualityType.Normal, "the out-of-range point is not good");
            t.Contains(byId["far"].Error ?? "", "too small", "the error names the PLC's reason");
        });
    }

    private static Task DbOddOffsetIsAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            model.DataBlock(1);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            // DB 按字寻址：非 bool 点位的字节偏移必须是偶数。
            var points = new[] { U16("odd", "db1", 3) };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Ok(samples[0].Value is null, "an odd DB byte offset has no value");
            t.Equal(QualityType.DataTypeError, samples[0].Quality, "it is an address error, not a device error");
            t.Contains(samples[0].Error ?? "", "must be even", "the error explains the word addressing");
        });
    }

    private static Task DbOddLengthIsAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            model.DataBlock(1);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);

            // 长度 0 的 PointRef → ByteLength 0 → 驱动按 1 字节请求（奇数）。
            // DB 的长度字段是**字**，奇数字节没法表达；不能静默补成 2 字节
            // （接收侧会按「字段 × 2」多拿一个字节）。
            var points = new[]
            {
                new PointRef("odd-length", "db1:0", DataType.Byte, DataFormat.ABCD, 0),
            };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Ok(samples[0].Value is null, "an odd DB length has no value");
            t.Equal(QualityType.DataTypeError, samples[0].Quality, "it is an address error");
            t.Contains(samples[0].Error ?? "", "must be even", "the error explains the word-addressed length");
        });
    }

    private static Task TcAreaIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[]
            {
                new PointRef("timer", "T:0", DataType.UInt16, DataFormat.ABCD, 1),
                new PointRef("counter", "C:0", DataType.UInt16, DataFormat.ABCD, 1),
            };

            await using var conn = Open(channel, device);

            // 探活自己会发一帧（读 M:0）。先把计数清零，后面断言的才是
            // 「地址错有没有把帧发出去」，而不是被探活帧污染。
            await conn.ProbeAsync(t.Ct);
            model.RequestCount = 0;

            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(2, samples.Count, "both points are reported");
            foreach (var sample in samples)
            {
                t.Ok(sample.Value is null, $"{sample.PointId} has no value");
                t.Equal(QualityType.DataTypeError, sample.Quality, $"{sample.PointId} is an address error");
                t.Contains(sample.Error ?? "", "not defined", $"{sample.PointId} explains the missing ORG ID");
            }

            // 地址错必须在组帧前挡住：一帧都不该发出去。
            t.Equal(0, model.RequestCount, "no frame was sent for a rejected area");
        });
    }

    private static Task WriteBoundaryClosesConnection(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            // M 区 8192 字节：8191 起写 2 字节就越界了。
            var point = U16("far", "m", 8191);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Number(DataType.UInt16, 1)),
            }, t.Ct);

            t.Ok(!writes[0].Ok, "the write fails");
            t.Contains(writes[0].Error ?? "", "drop the TCP connection",
                "the error explains the official exception instead of a bare 'connection closed'");
        });
    }

    private static Task ReconnectAfterPeerCloses(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new FetchWriteSlaveModel();
            model.SeedFlagBit(0, 0, true);
            var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { Bit("bit", "m", 0, 0) };

            await using var conn = Open(channel, device);
            var first = await conn.ReadAsync(points, t.Ct);
            t.Equal(true, first[0].Value!.Bool, "first read");

            // 对端把连接拆掉：下一次读必须自动重建会话，而不是一直报「连接已关闭」。
            await server.DisposeAsync();
            await using var server2 = await StartSlaveAsync(model);

            var (channel2, device2) = Setup(server2.Port);
            await using var conn2 = Open(channel2, device2);
            var second = await conn2.ReadAsync(points, t.Ct);
            t.Equal(true, second[0].Value!.Bool, "read after reconnect");
        });
    }

    private static Task SilentPlcTimesOut(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 一个只 accept、从不回包的监听：模拟「CP 没启用 Fetch/Write」的典型现象。
            var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();
            var port = ((IPEndPoint)listener.LocalEndpoint).Port;

            var accepted = new List<TcpClient>();
            var accept = Task.Run(async () =>
            {
                try
                {
                    while (true) accepted.Add(await listener.AcceptTcpClientAsync(t.Ct));
                }
                catch { /* 关闭期异常忽略 */ }
            });

            try
            {
                var (channel, device) = Setup(port);
                await using var conn = Open(channel, device);

                var ex = await t.ThrowsAsync<DriverException>(
                    () => conn.ProbeAsync(t.Ct), "a silent PLC must time out");
                t.Ok(ex.Kind is ErrorKind.Timeout or ErrorKind.Connection,
                    $"the failure is a link error, got {ex.Kind}");
            }
            finally
            {
                listener.Stop();
                foreach (var client in accepted) client.Dispose();
                try { await accept; } catch { /* 同上 */ }
            }
        });
    }

    private static Task BasicsMapsChannel(TestContext t)
    {
        var (channel, device) = Setup(1502);
        var basics = FetchWriteBasics.From(device, channel);

        t.Equal("plc-1", basics.DeviceId, "the device id is part of the singleton key");
        t.Equal("127.0.0.1", basics.Host, "host");
        t.Equal(1502, basics.Port, "port");
        t.Equal("siemens-fetch-write", FetchWriteBasics.Protocol, "protocol id");

        var back = basics.ToChannel();
        t.Equal("tcp", back.Transport, "Fetch/Write is plain TCP");
        t.Equal(1502, back.Port, "the channel keeps the port");

        // 默认端口是 102（协议本身不约束端口，但这是现场默认值）。
        var defaults = FetchWriteBasics.From(device, new Channel { Id = "c", Protocol = "siemens-fetch-write" });
        t.Equal(102, defaults.Port, "the default port is 102");

        // 越界端口必须挡在连接之前：端口 70000 拿去连，现象是「连不上」而不是「配置错」。
        var bad = t.Throws<DriverException>(
            () => FetchWriteBasics.From(device,
                new Channel { Id = "c", Protocol = "siemens-fetch-write", Port = 70000 }),
            "port 70000 is rejected");
        t.Contains(bad.Message, "1..65535", "the message names the legal range");

        return Task.CompletedTask;
    }

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);

    /// <summary>
    /// 探活自己会发一帧（读 M:0）。先探活再清零，后面断言「这一轮发了几帧」才不被污染。
    /// </summary>
    private static async Task ProbeAndResetAsync(
        DaqSession conn, FetchWriteSlaveModel model, CancellationToken ct)
    {
        await conn.ProbeAsync(ct);
        model.RequestCount = 0;
    }

    private static Task ConsecutivePointsShareOneFrame(TestContext t)
    {
        return RunAsync(async () =>
        {
            // M:0 / M:2 / M:4 三个 UInt16，地址连续，覆盖 0..6 共 6 字节。
            // 一帧就够——Fetch/Write 没有多子项能力，合并是唯一的效率杠杆。
            var model = new FetchWriteSlaveModel();
            model.Flags[1] = 0x01;
            model.Flags[3] = 0x02;
            model.Flags[5] = 0x03;
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { U16("a", "m", 0), U16("b", "m", 2), U16("c", "m", 4) };

            await using var conn = Open(channel, device);
            await ProbeAndResetAsync(conn, model, t.Ct);

            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(1d, byId["a"].Value!.AsNumber(), "M:0");
            t.Equal(2d, byId["b"].Value!.AsNumber(), "M:2");
            t.Equal(3d, byId["c"].Value!.AsNumber(), "M:4");

            t.Equal(1, model.RequestCount, "three contiguous points share one FETCH");
            t.Equal(6, model.LastLengthField, "M is a byte area, so the length field is the byte count");
        });
    }

    private static Task NonConsecutivePointsUseSeparateFrames(TestContext t)
    {
        return RunAsync(async () =>
        {
            // M:0 与 M:10 之间隔着 8 个字节：合起来会把中间那段也读回来，
            // 而且一帧的错误码会从「这个点越界」放大成「整段越界」。
            var model = new FetchWriteSlaveModel();
            model.Flags[1] = 0x11;
            model.Flags[11] = 0x22;
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { U16("a", "m", 0), U16("b", "m", 10) };

            await using var conn = Open(channel, device);
            await ProbeAndResetAsync(conn, model, t.Ct);

            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(0x11, byId["a"].Value!.AsNumber(), "M:0");
            t.Equal(0x22, byId["b"].Value!.AsNumber(), "M:10");
            t.Equal(2, model.RequestCount, "a gap forces a second frame");
        });
    }

    private static Task DbMergeKeepsEvenLength(TestContext t)
    {
        return RunAsync(async () =>
        {
            // DB 的三个 UInt16 连续 0..6：6 字节 = 3 字。长度字段必须是 **3**（字），
            // 不是 6（字节）——写错倍率会让对端只读半个字，值就错位了。
            var model = new FetchWriteSlaveModel();
            model.DataBlock(1);
            model.SeedDataBlock(1, 0, 0x00, 0x0A, 0x00, 0x14, 0x00, 0x1E);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { U16("a", "db1", 0), U16("b", "db1", 2), U16("c", "db1", 4) };

            await using var conn = Open(channel, device);
            await ProbeAndResetAsync(conn, model, t.Ct);

            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(10d, byId["a"].Value!.AsNumber(), "DB1.DBW0");
            t.Equal(20d, byId["b"].Value!.AsNumber(), "DB1.DBW2");
            t.Equal(30d, byId["c"].Value!.AsNumber(), "DB1.DBW4");

            t.Equal(1, model.RequestCount, "contiguous DB points share one FETCH");
            t.Equal(3, model.LastLengthField, "DB is a word area, so 6 bytes is 3 words");
        });
    }

    private static Task BoolPointsDoNotJoinWindows(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 一个字节型点在 M:0（覆盖 0..2），一个位点在 M:2.0（只需字节 2）。
            // 地址上是连续的，但位点**不参与合并**：它只读所在字节，
            // 并进 3 字节的窗口只会多读，且位点常常跳着配，合并收益低、放大风险高。
            var model = new FetchWriteSlaveModel();
            model.Flags[1] = 0x2A;
            model.SeedFlagBit(2, 0, true);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { U16("word", "m", 0), Bit("bit", "m", 2, 0) };

            await using var conn = Open(channel, device);
            await ProbeAndResetAsync(conn, model, t.Ct);

            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(42d, byId["word"].Value!.AsNumber(), "M:0 = 0x002A");
            t.Equal(true, byId["bit"].Value!.Bool, "M:2.0");
            t.Equal(2, model.RequestCount, "a bit point never joins a window, even when the addresses touch");
        });
    }

    private static Task MergeRespectsMaxDataBytes(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 五段 2048 字节，前四段恰好凑满 8192（协议层硬上限），第五段必须另起一帧。
            // 不切的话会组出一个 10240 字节的请求，超出 MaxDataBytes。
            var model = new FetchWriteSlaveModel();
            model.DataBlock(1, 16384);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[]
            {
                Wide("a", "db1:0"),
                Wide("b", "db1:2048"),
                Wide("c", "db1:4096"),
                Wide("d", "db1:6144"),
                Wide("e", "db1:8192"),
            };

            await using var conn = Open(channel, device);
            await ProbeAndResetAsync(conn, model, t.Ct);

            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(points.Length, samples.Count, "one sample per point");
            t.Ok(samples.All(s => s.Quality == QualityType.Normal),
                "every window reads clean: " + string.Join("; ", samples.Select(s => s.Error)));
            t.Equal(2, model.RequestCount, "the fifth span exceeds 8192 bytes and starts a new frame");
        });
    }

    /// <summary>一个覆盖 2048 字节的 UInt16 点位（长度按寄存器算，故 Length = 1024）。</summary>
    private static PointRef Wide(string id, string address) =>
        new(id, address, DataType.UInt16, DataFormat.ABCD, 1024);

    private static Task RunAsync(Func<Task> body) => body();
}
