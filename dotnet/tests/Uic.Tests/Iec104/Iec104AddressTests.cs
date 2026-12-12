using Uic.Codec.Iec104;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// IEC 104 的 <c>ca:ioa</c> 地址：CA=公共地址（1..65534），IOA=信息对象地址（0..0xFFFFFF）。
///
/// 复用 <see cref="AddressText.Parse"/> 的 <c>area:offset</c> 语法，但 area 必须是十进制 CA；
/// 拒绝非数字 area、越界 CA/IOA、符号/对象/文件地址，以及 IEC 104 没有的位寻址
/// （103 的一个 IOA 就是一个点，没有 word.bit）。错误统一归 <see cref="ErrorKind.Address"/>。
/// </summary>
internal static class Iec104AddressTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("iec104/address_parses_ca_ioa", ParsesCaIoa));
        tests.Add(new TestCase("iec104/address_rejects_out_of_range", RejectsOutOfRange));
    }

    private static Task ParsesCaIoa(TestContext t)
    {
        var address = Iec104Address.From(AddressText.Parse("1:2001"));
        t.Equal((ushort)1, address.CommonAddress, "CA from the area token");
        t.Equal(2001, address.InformationObjectAddress, "IOA from the offset");

        var max = Iec104Address.From(PointAddress.Register("65534", 0xFFFFFF));
        t.Equal((ushort)65534, max.CommonAddress, "CA upper bound is 65534");
        t.Equal(0xFFFFFF, max.InformationObjectAddress, "IOA upper bound is 0xFFFFFF");

        var zero = Iec104Address.From(PointAddress.Register("1", 0));
        t.Equal(0, zero.InformationObjectAddress, "IOA 0 is allowed");

        t.Equal("1:2001", Iec104Address.ToAddressName(1, 2001), "address name round-trips");
        t.Equal("1:2001", address.ToString(), "ToString mirrors the address name");
        return Task.CompletedTask;
    }

    private static Task RejectsOutOfRange(TestContext t)
    {
        foreach (var (label, address) in new (string, PointAddress)[]
                 {
                     ("CA 0", PointAddress.Register("0", 1)),
                     ("CA 65535", PointAddress.Register("65535", 1)),
                     ("CA non-numeric", PointAddress.Register("abc", 1)),
                     ("IOA above 0xFFFFFF", PointAddress.Register("1", 0x1000000)),
                     ("negative IOA", PointAddress.Register("1", -1)),
                 })
        {
            var ex = t.Throws<DriverException>(() => Iec104Address.From(address), $"{label} must be rejected");
            t.Equal(ErrorKind.Address, ex.Kind, $"{label}: classified as an address error");
        }

        // 位寻址在 IEC 104 不存在：一个 IOA 就是一个点。
        var bit = t.Throws<DriverException>(
            () => Iec104Address.From(PointAddress.Register("1", 10, bit: 0)), "bit addressing is rejected");
        t.Equal(ErrorKind.Address, bit.Kind, "bit addressing is an address error");

        // 符号地址不适配 IEC 104 的数值 CA/IOA。
        var symbol = t.Throws<DriverException>(
            () => Iec104Address.From(PointAddress.Symbol("Demo.Temp")), "symbol address is rejected");
        t.Equal(ErrorKind.Address, symbol.Kind, "symbol address is an address error");
        return Task.CompletedTask;
    }
}
