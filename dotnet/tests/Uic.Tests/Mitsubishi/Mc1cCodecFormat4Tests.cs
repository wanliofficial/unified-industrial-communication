using System.Text;
using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// 计算机链接 1C 帧**格式 4**（尾部 <c>CR LF</c>）报文级验收。格式 4 = 格式 1 的报文体
/// + 尾部 <c>0DH 0AH</c>（SH-080008-AB §4.2 p.32），报文体/软元件表/编号基数/位字打包/
/// 和校验范围全部不变（§4.3 p.37：<c>CR LF</c> 在和校验之后、不在范围内）。
///
/// 手册附录只有 Format 1/3C、Format 5/4C、3E 的示例帧，**没有格式 4 的现成黄金帧**，
/// 所以这里的每一串 hex 都是「格式 1 黄金帧 + <c>0D0A</c>」按 p.32 模板推导，和校验值
/// 与格式 1 逐字节相同——这正是「<c>CR LF</c> 不计入和校验」的证据。
///
/// 最容易写错的三处：
/// <list type="bullet">
/// <item>三种回包各 <c>+2</c>：<c>ACK</c> 5→7、<c>NAK</c> 7→9、<c>STX</c> 按点数 <c>+2</c>；</item>
/// <item>和校验范围**不含** <c>CR LF</c>，值必须与格式 1 相同；</item>
/// <item>尾部缺失或错位必须报协议错，而不是把 <c>CR LF</c> 当成数据/和校验的一部分。</item>
/// </list>
/// </summary>
internal static class Mc1cCodecFormat4Tests
{
    private static readonly Mc1cCodec Codec = Mc1cCodec.For(Mc1cFormat.Format4);

    // 黄金帧 = 格式 1 黄金帧 + 0D0A（和校验值不变）。
    private const string ReadD100x3 = "0530304646575230443031303030333244" + "0D0A";
    private const string ReadM100x12 = "05303046464252304D3031303030433331" + "0D0A";
    private const string WriteD100x2 = "05303046465757304430313030303231323334414243443035" + "0D0A";
    private const string WriteM50x12 = "05303046464257304D3030353030433031313130313030303030313746" + "0D0A";
    private const string ReadTN10x2 = "0530304646575230544E30313030323541" + "0D0A";

    private const string ReadD100x3Response = "0230304646313233343536373839414243033932" + "0D0A";
    private const string ReadM100x12Response = "0230304646313031303130313031303130033335" + "0D0A";
    private const string AckResponse = "0630304646" + "0D0A";
    private const string NakResponse = "15303046463032" + "0D0A";

    public static void Register(List<TestCase> tests)
    {
        // 黄金帧：格式 1 报文体 + CR LF。
        tests.Add(new TestCase("1c-f4/golden_read_words_d100_x3", GoldenReadWords));
        tests.Add(new TestCase("1c-f4/golden_read_bits_m100_x12", GoldenReadBits));
        tests.Add(new TestCase("1c-f4/golden_write_words_d100_x2", GoldenWriteWords));
        tests.Add(new TestCase("1c-f4/golden_write_bits_m50_x12", GoldenWriteBits));
        tests.Add(new TestCase("1c-f4/golden_read_timer_tn10_x2", GoldenReadTimer));

        // 回包三型各 +2。
        tests.Add(new TestCase("1c-f4/read_words_response_decodes", ReadWordsResponse));
        tests.Add(new TestCase("1c-f4/ack_length_is_7", AckLength));
        tests.Add(new TestCase("1c-f4/nak_length_is_9", NakLength));
        tests.Add(new TestCase("1c-f4/stx_length_plus_two", StxLength));

        // 边界：尾部缺失/错位、和校验不含 CR LF。
        tests.Add(new TestCase("1c-f4/missing_cr_lf_is_protocol_error", MissingCrLf));
        tests.Add(new TestCase("1c-f4/wrong_trailer_is_protocol_error", WrongTrailer));
        tests.Add(new TestCase("1c-f4/sum_check_excludes_cr_lf", SumExcludesCrLf));

        // 配置：默认格式 1、3E 上拒收、两种格式进单例键。
        tests.Add(new TestCase("1c-f4/default_format_is_one", DefaultFormatIsOne));
        tests.Add(new TestCase("1c-f4/frame_format_four_in_3e_rejected", FrameFormatIn3eRejected));
        tests.Add(new TestCase("1c-f4/two_formats_distinct_sessions", TwoFormatsDistinctSessions));
    }

    // ── 黄金帧 ──────────────────────────────────────────────────────────

    private static Task GoldenReadWords(TestContext t)
    {
        var frame = Codec.BuildRead(Station(), McDevice("D"), 100, 3, bits: false);

        t.Equal(ReadD100x3, Hex(frame),
            "WR D100, 3 words: the format 1 frame plus CR LF, the sum 2D is unchanged");
        return Task.CompletedTask;
    }

    private static Task GoldenReadBits(TestContext t)
    {
        var frame = Codec.BuildRead(Station(), McDevice("M"), 100, 12, bits: true);

        t.Equal(ReadM100x12, Hex(frame),
            "BR M100, 12 points: the format 1 frame plus CR LF, the sum 31 is unchanged");
        return Task.CompletedTask;
    }

    private static Task GoldenWriteWords(TestContext t)
    {
        var data = Convert.FromHexString("3412CDAB");
        var frame = Codec.BuildWrite(Station(), McDevice("D"), 100, 2, bits: false, data);

        t.Equal(WriteD100x2, Hex(frame),
            "WW D100, 2 words (1234 ABCD): the format 1 frame plus CR LF");
        return Task.CompletedTask;
    }

    private static Task GoldenWriteBits(TestContext t)
    {
        var data = Convert.FromHexString("011101000001");
        var frame = Codec.BuildWrite(Station(), McDevice("M"), 50, 12, bits: true, data);

        t.Equal(WriteM50x12, Hex(frame),
            "BW M50, 12 points: the format 1 frame plus CR LF");
        return Task.CompletedTask;
    }

    private static Task GoldenReadTimer(TestContext t)
    {
        var frame = Codec.BuildRead(Station(), McDevice("TN"), 10, 2, bits: false);

        t.Equal(ReadTN10x2, Hex(frame),
            "WR TN10, 2 words: the three-digit device number is unchanged, plus CR LF");
        return Task.CompletedTask;
    }

    // ── 回包三型 ────────────────────────────────────────────────────────

    private static Task ReadWordsResponse(TestContext t)
    {
        var data = Codec.ParseRead(Convert.FromHexString(ReadD100x3Response), 3, bits: false);

        t.Equal("34127856BC9A", Hex(data),
            "the CR LF trailer is stripped before the data area is decoded");
        return Task.CompletedTask;
    }

    private static Task AckLength(TestContext t)
    {
        var frame = Convert.FromHexString(AckResponse);
        t.Equal(7, frame.Length, "a format 4 ACK is 7 bytes: control + route + CR LF");

        var result = Codec.ParseWrite(frame);
        t.Ok(result.Ok, "ACK means the write completed");

        t.Equal(6, Codec.ResponseBodyLength(new[] { Mc1cConstants.Ack }, expectedDataBytes: 0),
            "the ACK body is the 4-character route plus the 2-byte CR LF trailer");
        return Task.CompletedTask;
    }

    private static Task NakLength(TestContext t)
    {
        var frame = Convert.FromHexString(NakResponse);
        t.Equal(9, frame.Length, "a format 4 NAK is 9 bytes: control + route + error code + CR LF");

        var ex = t.Throws<DriverException>(() => Codec.ParseWrite(frame), "NAK is a failure");
        t.Equal(ErrorKind.Protocol, ex.Kind, "an abnormal completion is a protocol error");
        t.Contains(ex.Message, "'02'", "the error code is read from before the CR LF trailer");

        t.Equal(8, Codec.ResponseBodyLength(new[] { Mc1cConstants.Nak }, expectedDataBytes: 0),
            "the NAK body is the route plus a 2-character error code plus the CR LF trailer");
        return Task.CompletedTask;
    }

    private static Task StxLength(TestContext t)
    {
        // 站号 2 + PC 2 + 数据 12 + ETX 1 + 和校验 2 + CR LF 2 = 21（格式 1 是 19）。
        t.Equal(21, Codec.ResponseBodyLength(new[] { Mc1cConstants.Stx }, expectedDataBytes: 12),
            "a format 4 data response adds the CR LF trailer on top of the format 1 length");

        var data = Codec.ParseRead(Convert.FromHexString(ReadM100x12Response), 12, bits: true);
        t.Equal("101010101010", Hex(data), "twelve ASCII digits decode with the trailer stripped");
        return Task.CompletedTask;
    }

    // ── 边界 ────────────────────────────────────────────────────────────

    private static Task MissingCrLf(TestContext t)
    {
        // 去掉尾部 CR LF：长度仍够（≥ stxMinimum），但尾部不是 CR LF，必须拒绝。
        var truncated = Convert.FromHexString(ReadD100x3Response[..^4]);
        var ex = t.Throws<DriverException>(() => Codec.ParseRead(truncated, 3, bits: false),
            "a format 4 response without CR LF is not a valid frame");
        t.Equal(ErrorKind.Protocol, ex.Kind, "a missing trailer is a protocol error");
        t.Contains(ex.Message, "CR LF", "the message names the missing trailer");
        return Task.CompletedTask;
    }

    private static Task WrongTrailer(TestContext t)
    {
        // 把 CR LF 换成 00 00：长度对、和校验对，只有尾部错位——必须拒绝。
        var wrong = Convert.FromHexString(ReadD100x3Response[..^4] + "0000");
        var ex = t.Throws<DriverException>(() => Codec.ParseRead(wrong, 3, bits: false),
            "a format 4 response must end with CR LF, not arbitrary bytes");
        t.Contains(ex.Message, "CR LF", "the message names the expected trailer");
        return Task.CompletedTask;
    }

    private static Task SumExcludesCrLf(TestContext t)
    {
        // 和校验范围到最后一个数据字符（STX 含 ETX），不含 CR LF：值与格式 1 相同。
        t.Equal("92", Mc1cConstants.Sum(Encoding.ASCII.GetBytes("00FF123456789ABC\u0003")),
            "the format 4 sum equals the format 1 sum");
        t.Ok(Mc1cConstants.Sum(Encoding.ASCII.GetBytes("00FF123456789ABC\u0003\r\n")) != "92",
            "counting CR LF would change the sum — which is exactly the bug this pins down");

        // 整帧层面：格式 4 响应的和校验字段仍是 92。
        var frame = Convert.FromHexString(ReadD100x3Response);
        t.Equal("92", Encoding.ASCII.GetString(frame[^4..^2]),
            "the on-wire sum field is unchanged by the CR LF trailer");
        return Task.CompletedTask;
    }

    // ── 配置 ────────────────────────────────────────────────────────────

    private static Task DefaultFormatIsOne(TestContext t)
    {
        var basics = MitsubishiBasics.From(Device("plc"), SerialChannel());

        t.Equal(Mc1cFormat.Format1, basics.FrameFormat, "no frameFormat label means format 1");
        t.Ok(ReferenceEquals(Mc1cCodec.Instance, basics.Codec()),
            "the default 1C codec is the format 1 instance");
        t.Equal(Mc1cFormat.Format1, ((Mc1cCodec)basics.Codec()).Format, "the default codec reports format 1");
        return Task.CompletedTask;
    }

    private static Task FrameFormatIn3eRejected(TestContext t)
    {
        // frameFormat 只对 1C 有意义：3E/1E 只有一种消息封装，出现该标签说明配置抄错了。
        var ex = t.Throws<DriverException>(
            () => MitsubishiBasics.From(Device("plc", new() { ["frameFormat"] = "4" }), TcpChannel()),
            "frameFormat on a 3E device is refused");
        t.Equal(ErrorKind.Unsupported, ex.Kind, "that is a configuration error");
        t.Contains(ex.Message, "frameFormat", "the message names the offending label");

        // 1C 上非法取值同样拒绝，并点名合法集。
        var bad = t.Throws<DriverException>(
            () => MitsubishiBasics.From(Device("plc", new() { ["frameFormat"] = "2" }), SerialChannel()),
            "only formats 1 and 4 exist");
        t.Contains(bad.Message, "1 or 4", "the message names the legal set");
        return Task.CompletedTask;
    }

    private static Task TwoFormatsDistinctSessions(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 格式 1 与格式 4 是同一物理帧的两种封装：只按「厂商 + 编码 + 帧代际」分池会让
            // 两种格式共用一条会话，格式 4 的 CR LF 被格式 1 的收帧当成多余字节。
            var format1 = MitsubishiBasics.From(Device("plc"), SerialChannel());
            var format4 = MitsubishiBasics.From(
                Device("plc", new() { ["frameFormat"] = "4" }), SerialChannel());

            t.Equal(Mc1cFormat.Format1, format1.FrameFormat, "the first channel is format 1");
            t.Equal(Mc1cFormat.Format4, format4.FrameFormat, "the second channel is format 4");
            t.Ok(!ReferenceEquals(format1.Codec(), format4.Codec()),
                "the two formats use different codec instances");

            var one = await MitsubishiDaq.InstanceAsync(format1);
            var four = await MitsubishiDaq.InstanceAsync(format4);
            t.Ok(!ReferenceEquals(one, four), "the frame format is part of the singleton key");

            var again = await MitsubishiDaq.InstanceAsync(MitsubishiBasics.From(Device("plc"), SerialChannel()));
            t.Ok(ReferenceEquals(one, again), "the same format reuses the instance");
        });
    }

    // ── 辅助 ────────────────────────────────────────────────────────────

    private static McStation Station() => new(0, 0xFF, 0, 0x00, 0);

    private static McDeviceInfo McDevice(string name) =>
        Mc1cProfiles.Melsec.TryResolve(name, out var device)
            ? device
            : throw new InvalidOperationException($"no 1C device {name}");

    private static Device Device(string id, Dictionary<string, string>? labels = null) => new()
    {
        Id = id,
        ChannelId = "1c-ch",
        Labels = labels is null ? new(StringComparer.Ordinal) : new(labels, StringComparer.Ordinal),
    };

    private static Channel SerialChannel() => new()
    {
        Id = "1c-ch",
        Protocol = "mitsubishi-1c",
        Transport = "serial",
        Serial = new SerialOptions
        {
            Port = "/dev/null",
            Baud = 9600,
            DataBits = 7,
            Parity = "even",
            StopBits = "one",
        },
    };

    private static Channel TcpChannel() => new()
    {
        Id = "mc-1",
        Protocol = "mitsubishi-mc-3e",
        Transport = "tcp",
        Host = "127.0.0.1",
        Port = 0,
    };

    private static string Hex(byte[] bytes) => Convert.ToHexString(bytes);

    private static Task RunAsync(Func<Task> body) => body();
}
