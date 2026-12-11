using Uic.Codec.Fins;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// FINS 地址文本（<c>area:offset[.bit]</c>）到 W342 内存区代码的映射。
///
/// 这张表是「同一段文本在 FINS 线上变成哪个字节」的唯一出口：字访问与位访问
/// 用不同 code（CIO 字 0xB0 / 位 0x30），EM bank 又把 bank 号编进 code。
/// 只测 CIO/DM 两个示例值会漏掉「表里抄错一行」的坏法，所以逐区钉完整表，
/// 并把未知区、越界 bank、越界位号的拒绝点也固定下来。
/// </summary>
internal static class FinsAddressTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("fins/address_resolves_word_bit_and_em_bank", ResolvesWordBitAndEmBank));
        tests.Add(new TestCase("fins/area_codes_match_w342", AreaCodesMatchW342));
        tests.Add(new TestCase("fins/address_rejects_unknown_area_and_range", RejectsUnknownAreaAndRange));
    }

    private static Task ResolvesWordBitAndEmBank(TestContext t)
    {
        var cioWord = FinsAddress.From(AddressText.Parse("CIO:100"));
        t.Equal("CIO", cioWord.AreaName, "canonical area name");
        t.Equal((byte)0xB0, cioWord.AreaCode, "CIO word code");
        t.Equal(100, cioWord.WordAddress, "CIO word address");
        t.Equal(0, cioWord.BitAddress, "word mode has no bit address");
        t.Ok(!cioWord.IsBit, "no bit suffix means word mode");

        var cioBit = FinsAddress.From(AddressText.Parse("CIO:100.3"));
        t.Equal((byte)0x30, cioBit.AreaCode, "CIO bit code");
        t.Equal(100, cioBit.WordAddress, "bit access keeps the containing word");
        t.Equal(3, cioBit.BitAddress, "bit suffix");
        t.Ok(cioBit.IsBit, "bit suffix selects bit mode");

        var wrBit = FinsAddress.From(AddressText.Parse("WR:10.15"));
        t.Equal((byte)0x31, wrBit.AreaCode, "WR bit code");
        t.Equal(10, wrBit.WordAddress, "WR word");
        t.Equal(15, wrBit.BitAddress, "WR bit 15 is the last bit in a word");

        var emBit = FinsAddress.From(AddressText.Parse("EM7:100.3"));
        t.Equal((byte)0x27, emBit.AreaCode, "EM bank 7 bit code");
        t.Equal(100, emBit.WordAddress, "EM bank 7 word");
        t.Equal(3, emBit.BitAddress, "EM bank 7 bit");

        var emWord = FinsAddress.From(AddressText.Parse("EM12:65535"));
        t.Equal((byte)0xAC, emWord.AreaCode, "EM bank 12 word code");
        t.Equal(65535, emWord.WordAddress, "last 16-bit word address is accepted");
        t.Ok(!emWord.IsBit, "EM word mode");

        return Task.CompletedTask;
    }

    private static Task AreaCodesMatchW342(TestContext t)
    {
        var expected = new (string Area, byte Word, byte Bit)[]
        {
            ("CIO", 0xB0, 0x30),
            ("WR", 0xB1, 0x31),
            ("HR", 0xB2, 0x32),
            ("AR", 0xB3, 0x33),
            ("DM", 0x82, 0x02),
            ("EM0", 0xA0, 0x20),
            ("EM12", 0xAC, 0x2C),
        };

        foreach (var (area, word, bit) in expected)
        {
            var wordAddress = FinsAddress.From(AddressText.Parse($"{area}:0"));
            t.Equal(word, wordAddress.AreaCode, $"{area} word code");

            var bitAddress = FinsAddress.From(AddressText.Parse($"{area}:0.0"));
            t.Equal(bit, bitAddress.AreaCode, $"{area} bit code");
        }

        return Task.CompletedTask;
    }

    private static Task RejectsUnknownAreaAndRange(TestContext t)
    {
        // 常见别名 D100、D:100 不在本版支持范围内：拒绝并点名地址语法，
        // 而不是悄悄把它当 DM —— 那会把「配错区」伪装成「读到 0」。
        foreach (var text in new[] { "D:100", "XYZ:1", "EM13:0", "EM:0", "EM-1:0" })
        {
            var ex = t.Throws<DriverException>(
                () => FinsAddress.From(AddressText.Parse(text)), $"{text} must be rejected");
            t.Equal(ErrorKind.Address, ex.Kind, $"{text}: classified as an address error");
            t.Contains(ex.Message, "fins", $"{text}: names the protocol");
        }

        // AddressText 只保证非负；FINS 自己的 16 位上限与位号范围要在这里挡住。
        var tooLarge = t.Throws<DriverException>(
            () => FinsAddress.From(PointAddress.Register("DM", 65536)), "address above 0xFFFF");
        t.Equal(ErrorKind.Address, tooLarge.Kind, "oversized address is an address error");

        var negative = t.Throws<DriverException>(
            () => FinsAddress.From(PointAddress.Register("DM", -1)), "negative address");
        t.Equal(ErrorKind.Address, negative.Kind, "negative address is an address error");

        var badBit = t.Throws<DriverException>(
            () => FinsAddress.From(PointAddress.Register("DM", 0, bit: 16)), "bit above 15");
        t.Equal(ErrorKind.Address, badBit.Kind, "oversized bit is an address error");

        var symbol = t.Throws<DriverException>(
            () => FinsAddress.From(PointAddress.Symbol("Demo.Temp")), "non-register address");
        t.Equal(ErrorKind.Address, symbol.Kind, "symbol address is rejected for FINS");

        return Task.CompletedTask;
    }
}
