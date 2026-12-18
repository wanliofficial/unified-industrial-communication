using System.Text;
using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// 汇川 Computer Link（H1U/H2U/H3U 计算机链接）报文级验收。帧体与三菱 1C 格式 1/4 同构，
/// 依据《H1U/H2U-XP 系列 可编程逻辑控制器 指令及编程手册》资料编码 19010209 C08：
/// 数据序列与命令表 §5.6（p.223–224）、逐条报文示例 p.224–228、软元件规格 §3.10（p.35）。
///
/// 与三菱 1C 的差异只有四处，用例逐条钉住：
/// <list type="bullet">
/// <item><c>X/Y</c> 是**八进制**（三菱是十六进制）：<c>X10</c> 是 8，<c>X8/X9</c> 不存在；</item>
/// <item>位区 <c>T/C</c> 用**裸字母 + 4 位编号**，字区用 <c>TN/CN + 3 位编号</c>（三菱位区是
/// <c>TS/TC</c>）——手册 WT 例子里的 <c>CN100</c> 直接钉住后半条；</item>
/// <item>站号只有 <c>00–0F</c>（D8121），PC 号固定 <c>FF</c>；</item>
/// <item>缺省消息封装是格式 4（尾部 <c>CR LF</c>），而三菱缺省格式 1。</item>
/// </list>
/// 手册给的五个示例帧里有三条（<c>WR0X004002</c>、<c>WW0M064002</c>、<c>WT…</c>）用的是
/// 「位区按 16 点为单元读/写」的第二形态，本实现不做，因此那些帧只用来核对和校验口径，
/// 不进组帧断言。
/// </summary>
internal static class InovanceComputerLinkTests
{
    private static readonly Mc1cDeviceTable Table = Mc1cProfiles.Inovance;
    private static readonly Mc1cCodec Codec = Mc1cCodec.For(Mc1cFormat.Format4, Table);

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("inovance-cl/protocol_dialect", ProtocolDialect));
        tests.Add(new TestCase("inovance-cl/device_table", DeviceTable));
        tests.Add(new TestCase("inovance-cl/table_must_cover_both_sides", TableCoversBothSides));
        tests.Add(new TestCase("inovance-cl/octal_addressing", OctalAddressing));
        tests.Add(new TestCase("inovance-cl/device_ranges", DeviceRanges));
        tests.Add(new TestCase("inovance-cl/golden_read_bits_from_manual", GoldenReadBits));
        tests.Add(new TestCase("inovance-cl/golden_write_bits_from_manual", GoldenWriteBits));
        tests.Add(new TestCase("inovance-cl/golden_read_response_from_manual", GoldenReadResponse));
        tests.Add(new TestCase("inovance-cl/golden_word_and_octal_frames", GoldenOwnFrames));
        tests.Add(new TestCase("inovance-cl/station_ceiling", StationCeiling));
        tests.Add(new TestCase("inovance-cl/basics_defaults_to_format_4", BasicsDefaults));
        tests.Add(new TestCase("inovance-cl/basics_label_guards", BasicsLabelGuards));
        tests.Add(new TestCase("inovance-cl/mitsubishi_devices_are_not_inovance", MitsubishiOnlyDevices));
    }

    // ── 协议名与表 ──────────────────────────────────────────────────────

    private static Task ProtocolDialect(TestContext t)
    {
        var dialect = McProtocols.Resolve("inovance-computer-link");
        t.Equal("inovance", dialect.Profile.Name, "the Inovance table is selected by name");
        t.Equal(McEncoding.Binary, dialect.Encoding, "1C has a single encoding");
        t.Equal(McFrameKind.Mc1C, dialect.Frame, "the Inovance dialect is the computer link frame");
        t.Equal("inovance-computer-link", dialect.Protocol, "the protocol name round-trips");
        t.Equal("inovance-computer-link", McProtocols.ToProtocol(dialect), "dialect maps back");

        // 三菱 1C 与汇川是两条协议名、两张表：反查不能把它们混成一个。
        var melsec = McProtocols.Resolve("mitsubishi-1c");
        t.Ok(!ReferenceEquals(melsec.Profile, dialect.Profile), "the two 1C tables are distinct");
        t.Equal("mitsubishi-1c", McProtocols.ToProtocol(melsec), "Mitsubishi keeps its own name");

        var codec = (Mc1cCodec)MitsubishiBasics.From(DeviceWith(new()), SerialChannel("inovance-computer-link")).Codec();
        t.Equal("inovance-computer-link", codec.Protocol, "the codec reports the Inovance protocol");
        t.Equal("inovance", codec.Table.Profile.Name, "the codec carries the Inovance table");

        // 3E 的表不是 1C 表：拿它来解 1C 编号要当场拒绝，而不是退回三菱口径。
        var ex = t.Throws<DriverException>(() => Mc1cProfiles.For(McProfiles.Keyence),
            "a 3E profile has no computer link table");
        t.Equal(ErrorKind.Unsupported, ex.Kind, "a missing 1C table is a configuration error");

        return Task.CompletedTask;
    }

    private static Task DeviceTable(TestContext t)
    {
        // 软元件码是 ASCII 字符值：单位件 1 字符，定时器/计数器 2 字符（§5.6 d）。
        var table = new (string Name, ushort Code, bool Bit)[]
        {
            ("D", 0x44, false), ("TN", 0x544E, false), ("CN", 0x434E, false),
            ("X", 0x58, true), ("Y", 0x59, true), ("M", 0x4D, true),
            ("S", 0x53, true), ("T", 0x54, true), ("C", 0x43, true),
        };

        foreach (var (name, code, bit) in table)
        {
            t.Ok(Table.TryResolve(name, out var device), $"{name} resolves");
            t.Equal(code, device.Code, $"{name} code");
            t.Equal(bit, device.IsBit, $"{name} bit/word kind");
        }

        t.Equal(9, Table.SupportedDeviceNames.Count, "nine devices are in the Inovance table");
        t.Equal("D", Table.Profile.ProbeDevice.Name, "the probe reads a data register");
        t.Equal(0x0F, Table.MaxStation, "the Inovance station range is 00..0F (D8121)");
        t.Equal(Mc1cFormat.Format4, Table.DefaultFormat, "the Inovance default is format 4");

        // 三菱 ACPU 表的这些区不在 §5.6 的软元件清单里：拒绝比「发上去等 NAK」更可读。
        foreach (var name in new[] { "SM", "SD", "R", "V", "Z", "L", "B", "W", "F", "TS", "TC", "CS", "CC" })
            t.Ok(!Table.TryResolve(name, out _), $"{name} is not in the Inovance table");

        return Task.CompletedTask;
    }

    private static Task TableCoversBothSides(TestContext t)
    {
        // 表少一项 → 组帧时抛 Internal（现场是「某区读不了」）；多一项 → 抄错了码。
        // 两边的键必须在构造期对齐，这条不变量由 ctor 保证。
        var missing = t.Throws<InvalidOperationException>(
            () => new Mc1cDeviceTable(
                new McProfile("broken", McBitAddressing.Absolute, "D", new[]
                {
                    new McDeviceInfo("D", 0x44, false),
                    new McDeviceInfo("M", 0x4D, true),
                }),
                "broken", 0x0F, Mc1cFormat.Format4,
                new[] { new KeyValuePair<string, Mc1cNumber>("D", new(McNumberBase.Decimal, 4, 0, 10)) }),
            "a device without a number format is refused");
        t.Contains(missing.Message, "M", "the message names the device with no number format");

        var extra = t.Throws<InvalidOperationException>(
            () => new Mc1cDeviceTable(
                new McProfile("broken", McBitAddressing.Absolute, "D", new[]
                {
                    new McDeviceInfo("D", 0x44, false),
                }),
                "broken", 0x0F, Mc1cFormat.Format4,
                new[]
                {
                    new KeyValuePair<string, Mc1cNumber>("D", new(McNumberBase.Decimal, 4, 0, 10)),
                    new KeyValuePair<string, Mc1cNumber>("Q", new(McNumberBase.Decimal, 4, 0, 10)),
                }),
            "a number format without a device code is refused");
        t.Contains(extra.Message, "Q", "the message names the orphan number format");

        return Task.CompletedTask;
    }

    // ── 编号基数与区间 ──────────────────────────────────────────────────

    private static Task OctalAddressing(TestContext t)
    {
        // X/Y 是八进制：X10 是第 8 个输入点，不是第 16 个。
        t.Equal(8, Mc1cAddress.Parse("X:10", Table).Offset, "X:10 is octal 10 = 8");
        t.Equal(64, Mc1cAddress.Parse("Y:100", Table).Offset, "Y:100 is octal 100 = 64");
        t.Equal(255, Mc1cAddress.Parse("X:377", Table).Offset, "X:377 is the last input point");
        t.Equal(0, Mc1cAddress.Parse("X:0", Table).Offset, "X0 is the first point");
        t.Equal(63, Mc1cAddress.Parse("X:77", Table).Offset, "X77 is octal 77 = 63");

        // 8/9 不是八进制数字——三菱的十六进制表里却是合法地址，这正是换表要挡住的一类错。
        foreach (var text in new[] { "X:8", "X:9", "X:18", "Y:98" })
        {
            var ex = t.Throws<DriverException>(() => Mc1cAddress.Parse(text, Table), $"{text} is not octal");
            t.Equal(ErrorKind.Address, ex.Kind, $"{text} is a point-table error");
            t.Contains(ex.Message, "octal", "the message names the base");
        }

        // 0x / h 写法在八进制软元件上没有意义：X:0x10 会被读成 X16，而现场想写的是 X10。
        var hex = t.Throws<DriverException>(() => Mc1cAddress.Parse("X:0x10", Table),
            "a hex spelling on an octal device is refused");
        t.Contains(hex.Message, "octal", "the message explains the base");

        // 组帧时编号原样回写：用户填 X:10，线上就是 X0010（不是 X0008）。
        var frame = Encoding.ASCII.GetString(Codec.BuildRead(Station(), Device("X"), 8, 1, bits: true));
        t.Equal("\u000505FFBR0X0010012F\r\n", frame, "the octal digits are what goes on the wire");

        return Task.CompletedTask;
    }

    private static Task DeviceRanges(TestContext t)
    {
        // 区间取 H3U（各档最大）：边界值必须被接受，越一格必须被拒。
        var edges = new (string Address, int Offset)[]
        {
            ("M:0", 0), ("M:7679", 7679), ("M:8000", 8000), ("M:8511", 8511),
            ("S:4095", 4095), ("T:511", 511), ("C:255", 255),
            ("D:8511", 8511), ("TN:511", 511), ("CN:255", 255),
        };

        foreach (var (address, offset) in edges)
            t.Equal(offset, Mc1cAddress.Parse(address, Table).Offset, $"{address} is in range");

        foreach (var address in new[] { "M:7680", "M:8512", "S:4096", "T:512", "C:256", "D:8512", "TN:512", "CN:256", "X:400" })
            t.Throws<DriverException>(() => Mc1cAddress.Parse(address, Table), $"{address} is out of range");

        // 同一个 D 在两家的上限不同：三菱 1023，汇川 8511。换表没生效时这条会先红。
        t.Throws<DriverException>(() => Mc1cAddress.Parse("D:1024", Mc1cProfiles.Melsec), "Mitsubishi D stops at 1023");
        t.Equal(1024, Mc1cAddress.Parse("D:1024", Table).Offset, "Inovance D reaches 8511");

        return Task.CompletedTask;
    }

    // ── 手册黄金帧 ──────────────────────────────────────────────────────

    private static Task GoldenReadBits(TestContext t)
    {
        // §5.6 a：\ENQ05FFBRAX00400547\CR\LF —— 站号 05、PC 号 FF、等待 A（150 ms）、
        // 头元件 X0040（八进制 40 = 32）、5 点、和校验 47。
        var station = new McStation(0, 0xFF, 0, 5, 10);
        var frame = Codec.BuildRead(station, Device("X"), 0x20, 5, bits: true);
        t.Equal("\u000505FFBRAX00400547\r\n", Encoding.ASCII.GetString(frame),
            "the bit batch read frame matches the manual example byte for byte");

        // 和校验必须能独立复算：范围是「站号…最后一个内容字符」，ENQ 不在内。
        t.Equal("47", Mc1cConstants.Sum(Encoding.ASCII.GetBytes("05FFBRAX004005")),
            "the manual checksum is the byte sum of station..last content character");

        return Task.CompletedTask;
    }

    private static Task GoldenWriteBits(TestContext t)
    {
        // §5.6 c：\ENQ05FFBW0M090305011012B\CR\LF —— 等待 0、头元件 M0903、5 点、
        // 数据 01101、和校验 2B。
        var data = Mc1cCodec.TextToData(
            Encoding.ASCII.GetBytes("01101"), 5, bits: true, "inovance-computer-link", "write");
        var frame = Codec.BuildWrite(Station(), Device("M"), 903, 5, bits: true, data);
        t.Equal("\u000505FFBW0M090305011012B\r\n", Encoding.ASCII.GetString(frame),
            "the bit batch write frame matches the manual example byte for byte");

        return Task.CompletedTask;
    }

    private static Task GoldenReadResponse(TestContext t)
    {
        // §5.6 a 的读响应：\STX05FF01101\ETXE7\CR\LF —— 和校验含 ETX、不含 STX。
        var frame = Encoding.ASCII.GetBytes("\u000205FF01101\u0003E7\r\n");
        var bits = Codec.ParseRead(frame, 5, bits: true);

        t.Equal(3, bits.Length, "five bits pack into three canonical bytes");
        t.Equal(false, McWords.UnpackBit(bits[0], 0), "bit 0 is 0");
        t.Equal(true, McWords.UnpackBit(bits[0], 1), "bit 1 is 1");
        t.Equal(true, McWords.UnpackBit(bits[1], 0), "bit 2 is 1");
        t.Equal(false, McWords.UnpackBit(bits[1], 1), "bit 3 is 0");
        t.Equal(true, McWords.UnpackBit(bits[2], 0), "bit 4 is 1");

        // 范围是 STX 之后、「和校验两个字符之前」，且**含 ETX**：05FF01101 + ETX = E7。
        t.Equal("E7", Mc1cConstants.Sum(frame[1..^4]), "the response checksum covers ETX");

        // 站号回显不对时必须拒——1C 没有事务号，串错一次就把别人的数据当自己的。
        t.Throws<DriverException>(
            () => Mc1cCodec.GuardEcho(frame, new McStation(0, 0xFF, 0, 6, 0),
                protocol: "inovance-computer-link"),
            "a response from another station is refused");

        // 丢掉尾部 CR LF 就是格式 1 的帧，按格式 4 解析必须报错而不是把 0D 当数据。
        var wrong = Encoding.ASCII.GetBytes("\u000205FF01101\u0003E7");
        var ex = t.Throws<DriverException>(() => Codec.ParseRead(wrong, 5, bits: true),
            "a format 1 response is refused by the format 4 codec");
        t.Contains(ex.Message, "CR LF", "the message names the missing trailer");

        return Task.CompletedTask;
    }

    private static Task GoldenOwnFrames(TestContext t)
    {
        // 字读：WR 读 D100 两字。手册的 WR 例子用的是「位区按 16 点为单元」的第二形态，
        // 本实现只做字区，所以这一串是按 §5.6 b 的字段顺序推的（和校验已独立复算）。
        t.Equal("\u000505FFWR0D01000231\r\n",
            Encoding.ASCII.GetString(Codec.BuildRead(Station(), Device("D"), 100, 2, bits: false)),
            "word reads address D100 as four decimal digits");

        // 字写：WW 写 D100 两字 2347/AB96（线上高位在前）。
        var words = Mc1cCodec.TextToData(
            Encoding.ASCII.GetBytes("2347AB96"), 2, bits: false, "inovance-computer-link", "write");
        t.Equal("\u000505FFWW0D0100022347AB96F8\r\n",
            Encoding.ASCII.GetString(Codec.BuildWrite(Station(), Device("D"), 100, 2, bits: false, words)),
            "word writes carry four hex characters per word");

        // 定时器/计数器：位 4 位编号、字 3 位编号，同一个字母的两种身份。
        t.Equal("\u000505FFBR0T0100012B\r\n",
            Encoding.ASCII.GetString(Codec.BuildRead(Station(), Device("T"), 100, 1, bits: true)),
            "the timer contact is T0100");
        t.Equal("\u000505FFWR0TN100015E\r\n",
            Encoding.ASCII.GetString(Codec.BuildRead(Station(), Device("TN"), 100, 1, bits: false)),
            "the timer value is TN100 (three digits)");
        t.Equal("\u000505FFBR0C00000119\r\n",
            Encoding.ASCII.GetString(Codec.BuildRead(Station(), Device("C"), 0, 1, bits: true)),
            "the counter contact is C0000");
        t.Equal("\u000505FFWR0CN2550158\r\n",
            Encoding.ASCII.GetString(Codec.BuildRead(Station(), Device("CN"), 255, 1, bits: false)),
            "the counter value is CN255");

        // 八进制边界：X377（=255）写出去仍是 0377。
        t.Equal("\u000505FFBR0X0377013F\r\n",
            Encoding.ASCII.GetString(Codec.BuildRead(Station(), Device("X"), 255, 1, bits: true)),
            "X377 keeps its octal digits on the wire");

        return Task.CompletedTask;
    }

    private static Task StationCeiling(TestContext t)
    {
        // 站号字段是 2 位十六进制，但汇川的上限是 0F（D8121）：10 这个值写得出去，
        // 却是一台不存在的从站——在组帧前拒绝，而不是等超时。
        Codec.BuildRead(new McStation(0, 0xFF, 0, 0x0F, 0), Device("D"), 0, 1, bits: false);

        var ex = t.Throws<DriverException>(
            () => Codec.BuildRead(new McStation(0, 0xFF, 0, 0x10, 0), Device("D"), 0, 1, bits: false),
            "station 16 is outside the Inovance range");
        t.Contains(ex.Message, "15", "the message names the upper bound");

        // 三菱 1C 的上限是 1F：同一条 16 在那边是合法站号。上限必须跟着表走。
        Mc1cCodec.For(Mc1cFormat.Format4).BuildRead(
            new McStation(0, 0xFF, 0, 0x10, 0), Device("D"), 0, 1, bits: false);

        return Task.CompletedTask;
    }

    // ── 驱动侧口径 ──────────────────────────────────────────────────────

    private static Task BasicsDefaults(TestContext t)
    {
        var basics = MitsubishiBasics.From(DeviceWith(new()), SerialChannel("inovance-computer-link"));

        t.Equal("inovance", basics.Profile.Name, "the Inovance table comes from the protocol name");
        t.Equal(McFrameKind.Mc1C, basics.Frame, "the Inovance protocol is the computer link frame");
        t.Equal(Mc1cFormat.Format4, basics.FrameFormat, "the Inovance default format is 4");
        t.Equal((byte)0xFF, basics.Pc, "the PC number defaults to FF");
        t.Equal((byte)0, basics.Station, "the station defaults to 0");

        var codec = (Mc1cCodec)basics.Codec();
        t.Equal("inovance-computer-link", codec.Protocol, "the driver codec names the protocol");
        t.Equal(Mc1cFormat.Format4, codec.Format, "the driver codec speaks format 4");

        // 三菱 1C 的缺省仍是格式 1：默认值不是全局开关，是表属性。
        var melsec = MitsubishiBasics.From(DeviceWith(new()), SerialChannel("mitsubishi-1c"));
        t.Equal(Mc1cFormat.Format1, melsec.FrameFormat, "Mitsubishi still defaults to format 1");

        // 显式 frameFormat: 1 仍然可用（D8120 b15 选的就是这两个）。
        var format1 = MitsubishiBasics.From(
            DeviceWith(new() { ["frameFormat"] = "1" }), SerialChannel("inovance-computer-link"));
        t.Equal(Mc1cFormat.Format1, format1.FrameFormat, "format 1 can be selected explicitly");

        // 地址解析也走表：同一个 X:10 在两家是不同点位。
        t.Equal(8, basics.ParseAddress("X:10").Offset, "Inovance X:10 is octal 8");
        t.Equal(16, melsec.ParseAddress("X:10").Offset, "Mitsubishi X:10 is hex 16");

        return Task.CompletedTask;
    }

    private static Task BasicsLabelGuards(TestContext t)
    {
        // PC 号：汇川/FX 是固定字面量 FF，写别的值是抄错了配置。
        var pc = t.Throws<DriverException>(
            () => MitsubishiBasics.From(
                DeviceWith(new() { ["pcNo"] = "1" }), SerialChannel("inovance-computer-link")),
            "the Inovance PC number is fixed");
        t.Equal(ErrorKind.Unsupported, pc.Kind, "a fixed-field mismatch is a configuration error");
        t.Contains(pc.Message, "pcNo", "the message names the label");

        // 站号上限 15。
        var station = t.Throws<DriverException>(
            () => MitsubishiBasics.From(
                DeviceWith(new() { ["stationNo"] = "16" }), SerialChannel("inovance-computer-link")),
            "station 16 is outside 00..0F");
        t.Contains(station.Message, "stationNo", "the message names the label");

        var ok = MitsubishiBasics.From(
            DeviceWith(new() { ["stationNo"] = "15" }), SerialChannel("inovance-computer-link"));
        t.Equal((byte)15, ok.Station, "station 15 is accepted");

        // 非法格式值不静默退回缺省。
        var format = t.Throws<DriverException>(
            () => MitsubishiBasics.From(
                DeviceWith(new() { ["frameFormat"] = "2" }), SerialChannel("inovance-computer-link")),
            "frameFormat 2 is refused");
        t.Contains(format.Message, "frameFormat", "the message names the label");

        // 1C 没有网络号/I-O 号：从 3E 配置抄过来必须当场拒绝。
        var network = t.Throws<DriverException>(
            () => MitsubishiBasics.From(
                DeviceWith(new() { ["networkNo"] = "1" }), SerialChannel("inovance-computer-link")),
            "networkNo does not exist in a 1C frame");
        t.Contains(network.Message, "networkNo", "the message names the label");

        return Task.CompletedTask;
    }

    private static Task MitsubishiOnlyDevices(TestContext t)
    {
        foreach (var address in new[] { "SM:0", "SD:0", "R:0", "V:0", "TS:0", "W:0" })
        {
            var ex = t.Throws<DriverException>(() => Mc1cAddress.Parse(address, Table),
                $"{address} is not an Inovance device");
            t.Equal(ErrorKind.Address, ex.Kind, $"{address} is a point-table error");
            t.Contains(ex.Message, "TN", "the message lists the Inovance device names");
            t.Ok(!ex.Message.Contains("TS", StringComparison.Ordinal) ||
                 ex.Message.Contains("TN", StringComparison.Ordinal),
                "the device list is the Inovance one");
        }

        // 软元件码要真的按表发出去：CN 是两字符码，不能写成 C。
        t.Ok(Table.TryResolve("CN", out var cn), "CN resolves");
        t.Equal((ushort)0x434E, cn.Code, "CN is a two-character code");

        return Task.CompletedTask;
    }

    // ── 辅助 ────────────────────────────────────────────────────────────

    /// <summary>站号 05、PC 号 FF、消息等待 0——手册示例的固定站参数（BR 例子的等待为 A）。</summary>
    private static McStation Station() => new(0, 0xFF, 0, 5, 0);

    private static McDeviceInfo Device(string name) =>
        Table.TryResolve(name, out var device)
            ? device
            : throw new InvalidOperationException($"no Inovance 1C device {name}");

    private static Device DeviceWith(Dictionary<string, string> labels) => new()
    {
        Id = "plc-inovance",
        ChannelId = "inovance-1",
        Labels = new(labels, StringComparer.Ordinal),
    };

    private static Channel SerialChannel(string protocol) => new()
    {
        Id = "inovance-1",
        Protocol = protocol,
        Transport = "serial",
        MaxConcurrency = 1,
        Serial = new SerialOptions
        {
            Port = "/dev/ttyS0",
            Baud = 9600,
            DataBits = 7,
            Parity = "even",
            StopBits = "two",
            ReadTimeoutMs = 300,
        },
    };
}
