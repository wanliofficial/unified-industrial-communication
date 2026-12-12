using System.Buffers.Binary;
using Uic.Codec.Ads;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Ads;
using Uic.Transport;

namespace Uic.Tests;

/// <summary>
/// ADS 驱动的请求/响应编排：用可编排的假字节流（不动真套接字）钉住
/// 「取句柄 → 读/写」「InvokeId 错配丢弃」「ReadState 探活」这些纯逻辑。
/// 真 TCP 回环在 AdsLoopbackTests。
/// </summary>
internal static class AdsDriverTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("ads/factory_is_registered_in_host", FactoryIsRegisteredInHost));
        tests.Add(new TestCase("ads/driver_reads_symbol_with_fake_stream", ReadsSymbolWithFakeStream));
        tests.Add(new TestCase("ads/driver_writes_symbol_with_fake_stream", WritesSymbolWithFakeStream));
        tests.Add(new TestCase("ads/driver_readwrite_command_with_fake_stream", ReadWriteCommandWithFakeStream));
        tests.Add(new TestCase("ads/driver_ignores_wrong_invoke_id", IgnoresWrongInvokeId));
        tests.Add(new TestCase("ads/driver_rebuilds_handle_on_711", RebuildsHandleOn711));
        tests.Add(new TestCase("ads/driver_probe_read_state", ProbeReadState));
    }

    private static Task FactoryIsRegisteredInHost(TestContext t)
    {
        // 走真实 Program.CreateDaqs()：只在测试里 new AdsFactory，生产 registry 漏注册
        // 会让「测试全绿、启动后找不到协议」变成一条永远查不出的沟。
        var daqs = Uic.Host.Program.CreateDaqs();
        t.Ok(daqs.TryGet("ads", out var factory), "the host registers the ads protocol");
        t.Equal("ads", factory.Protocol, "factory protocol name");
        return Task.CompletedTask;
    }

    private static Task ReadsSymbolWithFakeStream(TestContext t)
    {
        var (daq, fake) = NewDriver();
        fake.Enqueue((GetHandleResponse(0x1000), null));       // GET_SYMHANDLE_BYNAME
        fake.Enqueue((ReadResponse(Le32(42)), null));           // READ by handle
        fake.Enqueue((ReadResponse(Le32(43)), null));           // READ by handle again

        var first = daq.ReadSymbolAsync(TempPoint(), t.Ct).GetAwaiter().GetResult();
        var second = daq.ReadSymbolAsync(TempPoint(), t.Ct).GetAwaiter().GetResult();

        t.Equal(42d, first.AsNumber(), "read MAIN.Temp");
        t.Equal(43d, second.AsNumber(), "second read reuses the handle");
        // 两次读只应有一个 GET_SYMHANDLE：句柄按符号名缓存。
        t.Equal(3, fake.RequestCount, "one symhandle + two reads (handle cached)");
        return Task.CompletedTask;
    }

    private static Task WritesSymbolWithFakeStream(TestContext t)
    {
        var (daq, fake) = NewDriver();
        fake.Enqueue((GetHandleResponse(0x1000), null));
        fake.Enqueue((WriteResponse(), null));

        daq.WriteSymbolAsync(TempPoint(), DataValue.Number(DataType.Int, 7), t.Ct)
            .GetAwaiter().GetResult();

        t.Equal(2, fake.RequestCount, "one symhandle + one write request");
        var write = fake.Requests[1];
        t.Equal(AdsConstants.CmdWrite, write.CommandId, "write uses CmdWrite");
        // 写体：IndexGroup 0xF005 小端 + 句柄 0x1000 小端 + Length=4 + data 07 00 00 00
        t.Equal((byte)0x05, write.Body[0], "grp b0");
        t.Equal((byte)0xF0, write.Body[1], "grp b1");
        t.Equal((byte)0x10, write.Body[5], "handle b1");
        t.Equal((byte)0x04, write.Body[8], "length 4");
        t.Equal((byte)0x07, write.Body[12], "data b0");
        t.Equal((byte)0x00, write.Body[13], "data b1 little-endian");
        return Task.CompletedTask;
    }

    private static Task ReadWriteCommandWithFakeStream(TestContext t)
    {
        var (daq, fake) = NewDriver();
        fake.Enqueue((GetHandleResponse(0x1000), null));
        fake.Enqueue((ReadWriteResponse(Le32(5)), null));

        var value = daq.ReadWriteSymbolAsync(TempPoint(), Le32(1), readLength: 4, t.Ct)
            .GetAwaiter().GetResult();

        t.Equal(5d, value.AsNumber(), "readwrite reads back status 5");
        t.Equal(AdsConstants.CmdReadWrite, fake.Requests[1].CommandId, "uses CmdReadWrite");
        return Task.CompletedTask;
    }

    private static Task IgnoresWrongInvokeId(TestContext t)
    {
        var (daq, fake) = NewDriver();
        fake.Enqueue((GetHandleResponse(0x1000), null));
        // 同一个请求的两条响应：第一条 InvokeId 被改成 999（模拟迟到/串包），第二条才是本次的。
        fake.Enqueue((ReadResponse(Le32(7)), 999u), (ReadResponse(Le32(8)), null));

        var value = daq.ReadSymbolAsync(TempPoint(), t.Ct).GetAwaiter().GetResult();

        t.Equal(8d, value.AsNumber(), "the mismatched-invoke response is discarded");
        return Task.CompletedTask;
    }

    private static Task RebuildsHandleOn711(TestContext t)
    {
        var (daq, fake) = NewDriver();
        fake.Enqueue((GetHandleResponse(0x1000), null));              // 1: 旧句柄
        fake.Enqueue((ReadResponse(Array.Empty<byte>(), 0x711), null)); // 2: 读命中 0x711
        fake.Enqueue((WriteResponse(), null));                        // 3: 释放旧句柄
        fake.Enqueue((GetHandleResponse(0x2000), null));              // 4: 重取新句柄
        fake.Enqueue((ReadResponse(Le32(99)), null));                 // 5: 重读

        var value = daq.ReadSymbolAsync(TempPoint(), t.Ct).GetAwaiter().GetResult();

        t.Equal(99d, value.AsNumber(), "the retried read returns the fresh value");
        t.Equal(5, fake.RequestCount, "read 0x711 → release → re-handle → re-read");
        t.Equal(AdsConstants.CmdWrite, fake.Requests[2].CommandId, "the stale handle is released via Write");
        t.Equal(AdsConstants.CmdReadWrite, fake.Requests[3].CommandId, "the handle is re-acquired via ReadWrite");
        return Task.CompletedTask;
    }

    private static Task ProbeReadState(TestContext t)
    {
        var (daq, fake) = NewDriver();
        fake.Enqueue((ReadStateResponse(adsState: 5, deviceState: 2), null));

        var status = daq.GetStatusAsync(t.Ct).GetAwaiter().GetResult();

        t.Ok(status.Status, "status succeeds on a valid ReadState response");
        t.Equal(AdsConstants.CmdReadState, fake.Requests[0].CommandId, "probe uses CmdReadState");
        return Task.CompletedTask;
    }

    // ── 夹具 ────────────────────────────────────────────────────────────

    private static (AdsDaq, FakeAdsStream) NewDriver()
    {
        var basics = new AdsBasics
        {
            DeviceId = "plc",
            Host = "127.0.0.1",
            TargetNetId = AdsNetId.ToBytes("127.0.0.1.1.1"),
            TargetPort = 851,
            SourceNetId = AdsNetId.ToBytes("127.0.0.1.2.2"),
            SourcePort = 65534,
            Timeout = TimeSpan.FromSeconds(2),
        };
        var daq = new AdsDaq(basics);
        var fake = new FakeAdsStream();
        daq.AttachStream(fake);
        return (daq, fake);
    }

    private static PointRef TempPoint()
        => new("temp", "MAIN.Temp", DataType.Int, DataFormat.DCBA, 2);

    private static byte[] Le32(int v)
    {
        var b = new byte[4];
        BinaryPrimitives.WriteInt32LittleEndian(b, v);
        return b;
    }

    private static byte[] GetHandleResponse(uint handle)
    {
        // ReadWrite 响应：Result(4)=0 + Length(4)=4 + Handle(4)
        var b = new byte[12];
        BinaryPrimitives.WriteUInt32LittleEndian(b.AsSpan(4, 4), 4);
        BinaryPrimitives.WriteUInt32LittleEndian(b.AsSpan(8, 4), handle);
        return b;
    }

    private static byte[] ReadResponse(byte[] data, uint result = 0)
    {
        var b = new byte[8 + data.Length];
        BinaryPrimitives.WriteUInt32LittleEndian(b.AsSpan(0, 4), result);
        BinaryPrimitives.WriteUInt32LittleEndian(b.AsSpan(4, 4), result == 0 ? (uint)data.Length : 0);
        if (result == 0) data.CopyTo(b, 8);
        return b;
    }

    private static byte[] ReadWriteResponse(byte[] data, uint result = 0)
    {
        var b = new byte[8 + data.Length];
        BinaryPrimitives.WriteUInt32LittleEndian(b.AsSpan(0, 4), result);
        BinaryPrimitives.WriteUInt32LittleEndian(b.AsSpan(4, 4), result == 0 ? (uint)data.Length : 0);
        if (result == 0) data.CopyTo(b, 8);
        return b;
    }

    private static byte[] WriteResponse(uint result = 0)
    {
        var b = new byte[4];
        BinaryPrimitives.WriteUInt32LittleEndian(b, result);
        return b;
    }

    private static byte[] ReadStateResponse(ushort adsState, ushort deviceState)
    {
        var b = new byte[8];
        BinaryPrimitives.WriteUInt16LittleEndian(b.AsSpan(4, 2), adsState);
        BinaryPrimitives.WriteUInt16LittleEndian(b.AsSpan(6, 2), deviceState);
        return b;
    }
}

/// <summary>
/// 可编排的 AMS/TCP 假字节流：收到一条请求就按脚本回一组响应帧，响应头回显请求的
/// CommandId 与 InvokeId（或按脚本覆盖 InvokeId），用于钉住驱动的配对与解码。
/// </summary>
internal sealed class FakeAdsStream : IByteStream
{
    private readonly Queue<(byte[] AdsData, uint? InvokeOverride)[]> _script = new();
    private readonly List<byte> _incoming = new();

    public int RequestCount { get; private set; }

    public List<(ushort CommandId, uint InvokeId, byte[] Body)> Requests { get; } = new();

    public bool IsOpen => true;

    public string Remote => "fake:ads";

    public void Enqueue(params (byte[] AdsData, uint? InvokeOverride)[] frames)
        => _script.Enqueue(frames);

    public Task WriteAsync(ReadOnlyMemory<byte> data, CancellationToken ct)
    {
        RequestCount++;
        var packet = data.ToArray();
        // 前 6 字节是 AMS/TCP 头，后续是 32 字节 AMS 头 + ADS 数据。
        var ams = packet.AsSpan(AdsConstants.AmsTcpHeaderLength).ToArray();
        var request = AdsAmsHeader.Parse(ams);
        var body = ams.AsSpan(AdsConstants.AmsHeaderLength).ToArray();
        Requests.Add((request.CommandId, request.InvokeId, body));

        if (_script.Count == 0) return Task.CompletedTask;

        foreach (var (adsData, invokeOverride) in _script.Dequeue())
        {
            var invoke = invokeOverride ?? request.InvokeId;
            var response = BuildAmsResponse(request.CommandId, invoke, adsData);
            _incoming.AddRange(WrapAmsTcp(response));
        }

        return Task.CompletedTask;
    }

    public Task ReadExactlyAsync(Memory<byte> buffer, CancellationToken ct)
    {
        if (_incoming.Count < buffer.Length)
            throw new InvalidOperationException(
                $"FakeAdsStream has {_incoming.Count} bytes but {buffer.Length} were requested");
        for (var i = 0; i < buffer.Length; i++) buffer.Span[i] = _incoming[i];
        _incoming.RemoveRange(0, buffer.Length);
        return Task.CompletedTask;
    }

    public Task<int> ReadAsync(Memory<byte> buffer, CancellationToken ct)
    {
        var n = Math.Min(buffer.Length, _incoming.Count);
        for (var i = 0; i < n; i++) buffer.Span[i] = _incoming[i];
        _incoming.RemoveRange(0, n);
        return Task.FromResult(n);
    }

    public void DiscardInBuffer() => _incoming.Clear();

    public ValueTask DisposeAsync() => ValueTask.CompletedTask;

    private static byte[] BuildAmsResponse(ushort commandId, uint invokeId, byte[] adsData)
    {
        var frame = new byte[AdsConstants.AmsHeaderLength + adsData.Length];
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(16, 2), commandId);
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(18, 2), AdsConstants.StateFlagsResponse);
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(20, 4), (uint)adsData.Length);
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(24, 4), 0);
        BinaryPrimitives.WriteUInt32LittleEndian(frame.AsSpan(28, 4), invokeId);
        adsData.CopyTo(frame, AdsConstants.AmsHeaderLength);
        return frame;
    }

    private static byte[] WrapAmsTcp(byte[] ams)
    {
        var tcp = new byte[AdsConstants.AmsTcpHeaderLength + ams.Length];
        BinaryPrimitives.WriteUInt32LittleEndian(tcp.AsSpan(2, 4), (uint)ams.Length);
        ams.CopyTo(tcp, AdsConstants.AmsTcpHeaderLength);
        return tcp;
    }
}