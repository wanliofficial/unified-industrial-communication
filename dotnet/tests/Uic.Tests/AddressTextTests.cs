using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// <see cref="AddressText"/> 的偏移取值形态。
///
/// 十六进制是为了三菱等「设备号按十六进制书写」的协议：X/Y/B 的现场写法是 X1F，
/// 但同一个字符串在通用寄存器模型里到底是十进制还是十六进制，靠字符猜会把
/// 「换个协议就换个数值」变成静默行为。所以只认显式标记（0x 前缀 / h 后缀），
/// 裸写必须被拒并点名该怎么写。这里把三种形态与四条拒绝路径逐条钉住。
/// </summary>
internal static class AddressTextTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("address/hex_offset_variants", HexOffsetVariants));
        tests.Add(new TestCase("address/hex_offset_rejects_bad", HexOffsetRejectsBad));
        tests.Add(new TestCase("address/decimal_is_unchanged", DecimalIsUnchanged));
        tests.Add(new TestCase("address/hex_bit_variants", HexBitVariants));
        tests.Add(new TestCase("address/hex_bit_rejects_bad", HexBitRejectsBad));
    }

    private static Task HexOffsetVariants(TestContext t)
    {
        foreach (var text in new[] { "D:100", "D:0x64", "D:64h", "D:64H", "D:0X64" })
        {
            var address = AddressText.Parse(text);
            t.Equal("D", address.Area, $"{text}: area");
            t.Equal(100, address.Offset, $"{text}: offset");
            t.Equal(-1, address.Bit, $"{text}: no bit");
            t.Equal("D:100", AddressText.Format(address), $"{text}: formats back to decimal");
        }

        // bit 后缀与十六进制偏移并存：先按 '.' 拆位号，再解析偏移。
        var withBit = AddressText.Parse("D:0x64.3");
        t.Equal(100, withBit.Offset, "hex offset with a bit suffix");
        t.Equal(3, withBit.Bit, "bit suffix survives");

        t.Equal(31, AddressText.Parse("M:1Fh").Offset, "1Fh is hex 31");
        t.Equal(31, AddressText.Parse("X:0x1F").Offset, "0x1F is hex 31");
        t.Equal(255, AddressText.Parse("B:0xFF").Offset, "0xFF is 255");

        return Task.CompletedTask;
    }

    private static Task HexOffsetRejectsBad(TestContext t)
    {
        // 裸写十六进制：X1F 在 GX 里是 31，但这里会当成无效十进制 —— 拒绝并提示 0x/h。
        var bare = t.Throws<DriverException>(() => AddressText.Parse("X:1F"), "bare hex is ambiguous");
        t.Equal(ErrorKind.Address, bare.Kind, "bare hex is an address error");
        t.Contains(bare.Message, "0x", "the message shows the explicit forms");

        foreach (var text in new[] { "D:0xZZ", "D:0x", "D:-1", "D:0xFFFFFFFF", "D:100.16" })
        {
            var ex = t.Throws<DriverException>(() => AddressText.Parse(text),
                $"{text} must be rejected");
            t.Equal(ErrorKind.Address, ex.Kind, $"{text}: classified as address");
        }

        return Task.CompletedTask;
    }

    private static Task HexBitVariants(TestContext t)
    {
        // 松下的位区现场写法是 R10.A（字号.十六进制位号）。文本里没有「按设备猜进制」
        // 的余地，所以和偏移一样要求显式标记；这一组钉住三种写法落到同一个位号。
        foreach (var text in new[] { "R:10.0xA", "R:10.Ah", "R:10.AH", "R:10.10" })
        {
            var address = AddressText.Parse(text);
            t.Equal("R", address.Area, $"{text}: area");
            t.Equal(10, address.Offset, $"{text}: offset");
            t.Equal(10, address.Bit, $"{text}: bit");
            t.Equal("R:10.10", AddressText.Format(address), $"{text}: formats back to decimal");
        }

        t.Equal(15, AddressText.Parse("R:0.0xF").Bit, "0xF is the highest bit");
        t.Equal(3, AddressText.Parse("D:100.3h").Bit, "h-suffix bit");

        return Task.CompletedTask;
    }

    private static Task HexBitRejectsBad(TestContext t)
    {
        // 裸写 A：在 A-F 也是合法位号的语言里成立，但这里会与十进制 10 混淆。
        var bare = t.Throws<DriverException>(() => AddressText.Parse("R:10.A"), "bare hex bit is ambiguous");
        t.Equal(ErrorKind.Address, bare.Kind, "bare hex bit is an address error");
        t.Contains(bare.Message, "0x", "the message shows the explicit forms");

        foreach (var text in new[] { "R:10.16", "R:10.0x10", "R:10.0xZZ", "R:10.0x" })
        {
            var ex = t.Throws<DriverException>(() => AddressText.Parse(text), $"{text} must be rejected");
            t.Equal(ErrorKind.Address, ex.Kind, $"{text}: classified as address");
        }

        return Task.CompletedTask;
    }

    private static Task DecimalIsUnchanged(TestContext t)
    {
        var holding = AddressText.Parse("holding:10");
        t.Equal(10, holding.Offset, "Modbus decimal offset");
        t.Equal(-1, holding.Bit, "no bit");

        var db = AddressText.Parse("db1:0.3");
        t.Equal(0, db.Offset, "S7 byte offset");
        t.Equal(3, db.Bit, "S7 bit");

        // 前导零仍是十进制，不能因为「看起来像十六进制」被改写。
        t.Equal(10, AddressText.Parse("holding:0010").Offset, "leading zeros stay decimal");

        return Task.CompletedTask;
    }
}