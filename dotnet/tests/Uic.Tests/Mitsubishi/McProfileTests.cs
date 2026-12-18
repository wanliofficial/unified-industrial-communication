using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// MC 3E 的「厂商表」：三菱 / 基恩士 / 松下。
///
/// 三家的帧、命令、端码完全一致，只有软元件名与位号口径不同。这一组用例钉住
/// 三张表本身与协议名解析——表里多一项或少一项，现场表现是「名字写错了却读到
/// 别的区」，比端码错误更难查，所以逐项断言代码而不是只测一两个代表。
/// </summary>
internal static class McProfileTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mc/profile_resolves_registered_protocols", ResolvesRegisteredProtocols));
        tests.Add(new TestCase("mc/keyence_device_table", KeyenceDeviceTable));
        tests.Add(new TestCase("mc/panasonic_device_table", PanasonicDeviceTable));
        tests.Add(new TestCase("mc/panasonic_word_bit_maps_to_absolute", PanasonicWordBit));
        tests.Add(new TestCase("mc/panasonic_bit_request_frame", PanasonicBitRequestFrame));
        tests.Add(new TestCase("mc/keyence_frames_are_identical_to_mitsubishi", FramesAreIdentical));
    }

    private static Task ResolvesRegisteredProtocols(TestContext t)
    {
        var expected = new (string Protocol, string Profile, McEncoding Encoding, McFrameKind Frame)[]
        {
            ("mitsubishi-mc-3e", "mitsubishi", McEncoding.Binary, McFrameKind.Qna3E),
            ("mitsubishi-mc-3e-ascii", "mitsubishi", McEncoding.Ascii, McFrameKind.Qna3E),
            ("keyence-mc-3e", "keyence", McEncoding.Binary, McFrameKind.Qna3E),
            ("keyence-mc-3e-ascii", "keyence", McEncoding.Ascii, McFrameKind.Qna3E),
            ("panasonic-mc-3e", "panasonic", McEncoding.Binary, McFrameKind.Qna3E),
            // 1E 的编码也是二进制：只按「表 + 编码」反查会撞成 mitsubishi-mc-3e。
            ("mitsubishi-a1e", "mitsubishi-1e", McEncoding.Binary, McFrameKind.A1E),
            ("mitsubishi-a1e-ascii", "mitsubishi-1e", McEncoding.Ascii, McFrameKind.A1E),
            // 1C 的编码也是二进制，且它的软元件码是 ASCII：帧代际是唯一能区分它的维度。
            ("mitsubishi-1c", "mitsubishi", McEncoding.Binary, McFrameKind.Mc1C),
            // 4E 的编码也是二进制、表与 3E 同源：帧代际是唯一能区分它的维度。
            ("mitsubishi-mc-4e", "mitsubishi", McEncoding.Binary, McFrameKind.R4E),
        };

        foreach (var (protocol, profile, encoding, frame) in expected)
        {
            var dialect = McProtocols.Resolve(protocol);
            t.Equal(profile, dialect.Profile.Name, $"{protocol}: vendor table");
            t.Equal(encoding, dialect.Encoding, $"{protocol}: encoding");
            t.Equal(frame, dialect.Frame, $"{protocol}: frame generation");
            t.Equal(protocol, dialect.Protocol, $"{protocol}: name round-trips");
            t.Equal(protocol, McProtocols.ToProtocol(dialect), $"{protocol}: dialect maps back");
        }

        // 二元组重载只认 3E：1E 的编码同为二进制，它不能把 1E 表认成 3E 协议名。
        foreach (var (protocol, profile, encoding, frame) in expected)
        {
            if (frame != McFrameKind.Qna3E) continue;
            t.Equal(protocol, McProtocols.ToProtocol(McProtocols.Resolve(protocol).Profile, encoding),
                $"{protocol}: profile+encoding maps back");
        }

        t.Throws<DriverException>(
            () => McProtocols.ToProtocol(Mc1eProfiles.Melsec, McEncoding.Binary),
            "the 1E table is not reachable through the two-argument overload");

        // 空协议名是「驱动单测直接构造通道」的常态：按三菱二进制，不猜厂商。
        var fallback = McProtocols.Resolve(null);
        t.Equal("mitsubishi", fallback.Profile.Name, "an absent protocol falls back to Melsec");
        t.Equal(McEncoding.Binary, fallback.Encoding, "an absent protocol falls back to binary");

        // 装配错工厂（别的协议）必须当场拒绝，并列出合法 id。
        var ex = t.Throws<DriverException>(() => McProtocols.Resolve("modbus-tcp"),
            "an unrelated protocol is rejected");
        t.Equal(ErrorKind.Unsupported, ex.Kind, "a protocol mismatch is a configuration error");
        t.Contains(ex.Message, "keyence-mc-3e", "the message lists the legal ids");
        t.Contains(ex.Message, "panasonic-mc-3e", "the message lists the legal ids");

        // 松下没有 ASCII 形态：组合不成立时要拒绝，而不是发到线上等端码。
        t.Throws<DriverException>(
            () => McProtocols.ToProtocol(McProfiles.Panasonic, McEncoding.Ascii),
            "Panasonic has no ASCII dialect");

        t.Equal(10, McProtocols.Names.Count, "ten MC protocol ids are registered");
        t.Ok(McProtocols.Names.Contains("keyence-mc-3e-ascii"), "the ASCII Keyence id is listed");
        t.Ok(McProtocols.Names.Contains("mitsubishi-a1e"), "the A-compatible 1E binary id is listed");
        t.Ok(McProtocols.Names.Contains("mitsubishi-a1e-ascii"), "the A-compatible 1E ASCII id is listed");
        t.Ok(McProtocols.Names.Contains("mitsubishi-1c"), "the computer link 1C id is listed");
        t.Ok(McProtocols.Names.Contains("inovance-computer-link"), "the Inovance computer link id is listed");
        t.Ok(McProtocols.Names.Contains("mitsubishi-mc-4e"), "the iQ-R 4E id is listed");

        return Task.CompletedTask;
    }

    private static Task KeyenceDeviceTable(TestContext t)
    {
        var table = new (string Name, byte Code, bool Bit)[]
        {
            ("D", 0xA8, false), ("SD", 0xA9, false), ("R", 0xAF, false),
            ("TN", 0xC2, false), ("CN", 0xC5, false), ("ZR", 0xB0, false), ("W", 0xB4, false),
            ("X", 0x9C, true), ("Y", 0x9D, true), ("B", 0xA0, true),
            ("M", 0x90, true), ("L", 0x92, true), ("SM", 0x91, true),
            ("TS", 0xC1, true), ("TC", 0xC0, true), ("CS", 0xC4, true), ("CC", 0xC3, true),
        };

        foreach (var (name, code, bit) in table)
        {
            t.Ok(McProfiles.Keyence.TryResolve(name, out var device), $"{name} resolves");
            t.Equal(code, device.Code, $"{name} code");
            t.Equal(bit, device.IsBit, $"{name} bit/word kind");
        }

        // KV 手册的「设备区域」没有这些区：拒绝比「发上去等 C05C」更早、更可读。
        foreach (var name in new[] { "Z", "F", "V", "S", "SB", "DX", "DY", "EM", "FM", "DM" })
            t.Ok(!McProfiles.Keyence.TryResolve(name, out _), $"{name} is not in the Keyence table");

        t.Equal("D", McProfiles.Keyence.ProbeDevice.Name, "Keyence probes D");

        return Task.CompletedTask;
    }

    private static Task PanasonicDeviceTable(TestContext t)
    {
        var table = new (string Name, byte Code, bool Bit)[]
        {
            ("DT", 0xA8, false), ("LD", 0xB4, false), ("TN", 0xC2, false),
            ("CN", 0xC5, false), ("SD", 0xA9, false),
            ("X", 0x9C, true), ("Y", 0x9D, true), ("L", 0x92, true),
            ("R", 0x90, true), ("TS", 0xC1, true), ("CS", 0xC4, true), ("SM", 0x91, true),
        };

        foreach (var (name, code, bit) in table)
        {
            t.Ok(McProfiles.Panasonic.TryResolve(name, out var device), $"{name} resolves");
            t.Equal(code, device.Code, $"{name} code");
            t.Equal(bit, device.IsBit, $"{name} bit/word kind");
        }

        // R 在松下是内部继电器（0x90），不是三菱的文件寄存器（0xAF）；这是最容易抄错的一行。
        t.Ok(McProfiles.Panasonic.TryResolve("R", out var r), "R resolves");
        t.Equal((byte)0x90, r.Code, "Panasonic R is the internal relay");
        t.Equal(McBitAddressing.WordBit, McProfiles.Panasonic.BitAddressing, "Panasonic bits are word.bit");

        // 三菱的 D/M 不是松下的名字：跨厂商抄点表必须当场失败。
        foreach (var name in new[] { "D", "M", "W", "ZR" })
            t.Ok(!McProfiles.Panasonic.TryResolve(name, out _), $"{name} is not a Panasonic device");

        t.Equal("DT", McProfiles.Panasonic.ProbeDevice.Name, "Panasonic probes DT");

        return Task.CompletedTask;
    }

    private static Task PanasonicWordBit(TestContext t)
    {
        // R10.A → 10*16+10 = 170；字号在左、位号在右。
        t.Equal(170, McProfiles.Panasonic.BitIndex(10, 10), "R10.A is absolute bit 170");
        t.Equal(0, McProfiles.Panasonic.BitIndex(0, 0), "X0.0 is bit 0");
        t.Equal(15, McProfiles.Panasonic.BitIndex(0, 15), "R0.15 is bit 15");
        t.Equal(16, McProfiles.Panasonic.BitIndex(1, 0), "R1.0 is bit 16");

        // 三菱/基恩士的口径是绝对位：位号就是线上起点，不做乘法。
        t.Equal(10, McProfiles.Melsec.BitIndex(10, -1), "M10 stays absolute");
        t.Equal(3583, McProfiles.Keyence.BitIndex(3583, -1), "Keyence bits stay absolute");

        t.Throws<DriverException>(() => McProfiles.Panasonic.BitIndex(10, 16),
            "a bit above 0xF is rejected");
        t.Throws<DriverException>(() => McProfiles.Panasonic.BitIndex(10, -1),
            "a bit region without a .bit suffix is rejected");
        t.Throws<DriverException>(() => McProfiles.Panasonic.BitIndex(0x100000, 0),
            "a word number whose absolute bit exceeds the 3-byte field is rejected");

        return Task.CompletedTask;
    }

    private static Task PanasonicBitRequestFrame(TestContext t)
    {
        t.Ok(McProfiles.Panasonic.TryResolve("R", out var r), "R resolves");

        // R:10.13 → 绝对位 173 = 0xAD；码 0x90；点数 1；位子命令 0x0001。
        var binary = McBinaryCodec.Instance.BuildRead(
            McStation.Default, r, McProfiles.Panasonic.BitIndex(10, 13), 1, bits: true);
        t.Equal("500000FFFF03000C00100001040100AD0000900100", Convert.ToHexString(binary),
            "the Panasonic relay reads the absolute bit, not the word number");

        // ASCII 对照：同一地址、同一码，只有表示不同。
        var ascii = McAsciiCodec.Instance.BuildRead(
            McStation.Default, r, McProfiles.Panasonic.BitIndex(10, 13), 1, bits: true);
        t.Equal("500000FF03FF0000180010040100010000AD900001",
            System.Text.Encoding.ASCII.GetString(ascii), "ASCII uses the same absolute bit");

        return Task.CompletedTask;
    }

    private static Task FramesAreIdentical(TestContext t)
    {
        // 基恩士与三菱的 D 是同一个代码：同一个地址、同一编码，帧必须逐字节相同。
        // 这钉住「帧层同源」——厂商差异只在表里，没有第二份组帧实现。
        t.Ok(McProfiles.Melsec.TryResolve("D", out var melsec), "Melsec D");
        t.Ok(McProfiles.Keyence.TryResolve("D", out var keyence), "Keyence D");

        var melsecFrame = McBinaryCodec.Instance.BuildRead(McStation.Default, melsec, 100, 2, bits: false);
        var keyenceFrame = McBinaryCodec.Instance.BuildRead(McStation.Default, keyence, 100, 2, bits: false);
        t.Equal(Convert.ToHexString(melsecFrame), Convert.ToHexString(keyenceFrame),
            "Keyence and Mitsubishi batch reads are byte-identical");

        var melsecAscii = McAsciiCodec.Instance.BuildRead(McStation.Default, melsec, 100, 2, bits: false);
        var keyenceAscii = McAsciiCodec.Instance.BuildRead(McStation.Default, keyence, 100, 2, bits: false);
        t.Equal(System.Text.Encoding.ASCII.GetString(melsecAscii),
            System.Text.Encoding.ASCII.GetString(keyenceAscii),
            "Keyence and Mitsubishi ASCII reads are identical");

        return Task.CompletedTask;
    }
}
