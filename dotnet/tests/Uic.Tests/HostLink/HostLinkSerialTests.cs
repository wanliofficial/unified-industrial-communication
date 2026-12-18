using System.Text;
using Uic.Codec.HostLink;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.HostLink;
using Uic.Sim.HostLink;

namespace Uic.Tests;

/// <summary>
/// Host Link 主站 ↔ 伪终端另一端的从站，跑在真实 tty 层上。
///
/// 与回环套接字的差别全在 `SerialByteStream`：termios 的 7 位数据位 + 偶校验、
/// 读超时、半双工串帧。这些缺陷只长在真实 tty 那层，用内存流伪造出来的「通过」
/// 掩盖不了「ASCII 帧在 7 位链路上被截尾」之类的问题。
/// </summary>
internal static class HostLinkSerialTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("hostlink/pty_fa_reads_words", PtyFaReadsWords));
        tests.Add(new TestCase("hostlink/pty_cmode_reads_words", PtyCModeReadsWords));
    }

    private static Task PtyFaReadsWords(TestContext t) => RunAsync(async () =>
    {
        using var pty = PtyPair.Open();
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.Seed("DM", 100, 0x1234);
        model.Seed("DM", 101, 0x5678);
        using var slave = StartSlave(pty, model);

        var (channel, device) = Setup(pty, mode: "fins");
        await using var session = Open(channel, device);

        var points = new[] { Word("a", "DM", 100), Word("b", "DM", 101) };
        var samples = await session.ReadAsync(points, t.Ct);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(4660d, byId["a"].Value!.AsNumber(), "DM:100 over FA on a real pty");
        t.Equal(22136d, byId["b"].Value!.AsNumber(), "DM:101 over FA on a real pty");
        foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality: {s.Error}");
        t.Equal(1, model.RequestCount, "adjacent words share one FA frame");
    });

    private static Task PtyCModeReadsWords(TestContext t) => RunAsync(async () =>
    {
        using var pty = PtyPair.Open();
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.Seed("CIO", 0, 0x0BAD);
        using var slave = StartSlave(pty, model);

        var (channel, device) = Setup(pty, mode: "cmode");
        await using var session = Open(channel, device);

        var samples = await session.ReadAsync(new[] { Word("cio0", "CIO", 0) }, t.Ct);
        t.Equal(QualityType.Normal, samples[0].Quality, $"C-mode quality ({samples[0].Error})");
        t.Equal(2989d, samples[0].Value!.AsNumber(), "CIO:0 over RR on a real pty");
    });

    private static (Channel Channel, Device Device) Setup(PtyPair pty, string mode) => (
        new Channel
        {
            Id = "hl-serial",
            Protocol = HostLinkConstants.ProtocolName,
            Transport = "serial",
            Serial = new SerialOptions
            {
                Port = pty.SlavePath,
                Baud = 9600,
                DataBits = 7,
                Parity = "even",
                StopBits = "one",
                ReadTimeoutMs = 300,
            },
            Timeout = TimeSpan.FromMilliseconds(800),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = "hl-serial-device",
            ChannelId = "hl-serial",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(700),
            Labels = new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["unit"] = "0",
                ["mode"] = mode,
            },
            Points = new List<Point>(),
        });

    private static DaqSession Open(Channel channel, Device device)
        => new(new HostLinkFactory().Create(device, channel), channel.Protocol);

    private static PointRef Word(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.UInt16, DataFormat.ABCD, 1);

    private static HostLinkSerialSlave StartSlave(PtyPair pty, HostLinkSlaveModel model)
    {
        var slave = new HostLinkSerialSlave(pty, model);
        slave.Start();
        return slave;
    }

    private static Task RunAsync(Func<Task> body) => body();
}

/// <summary>伪终端另一端的 Host Link 从站：读到 CR 为止，回一行以 CR 结尾的 ASCII。</summary>
internal sealed class HostLinkSerialSlave : IDisposable
{
    private static readonly TimeSpan FrameWait = TimeSpan.FromMilliseconds(500);

    private readonly PtyPair _pty;
    private readonly HostLinkSlaveModel _model;
    private readonly CancellationTokenSource _cts = new();
    private readonly Thread _worker;
    private readonly StringBuilder _line = new(64);
    private int _disposed;

    public HostLinkSerialSlave(PtyPair pty, HostLinkSlaveModel model)
    {
        _pty = pty;
        _model = model;
        _worker = new Thread(Run) { IsBackground = true, Name = "pty-hostlink-slave" };
    }

    public string? Fault { get; private set; }

    public void Start() => _worker.Start();

    private void Run()
    {
        try
        {
            var one = new byte[1];
            while (!_cts.IsCancellationRequested)
            {
                if (_pty.Read(one, FrameWait) <= 0) continue;

                if (one[0] == (byte)'\r')
                {
                    var request = _line.ToString();
                    _line.Clear();

                    var response = HostLinkSlaveHandler.Handle(_model, request);
                    if (response is not null)
                        _pty.Write(Encoding.ASCII.GetBytes(response));
                    continue;
                }

                _line.Append((char)one[0]);
                if (_line.Length > 1024) _line.Clear();
            }
        }
        catch (Exception ex)
        {
            Fault = ex.ToString();
        }
    }

    public void Dispose()
    {
        if (Interlocked.Exchange(ref _disposed, 1) != 0) return;
        _cts.Cancel();
        _worker.Join(TimeSpan.FromSeconds(2));
        _cts.Dispose();
    }
}
