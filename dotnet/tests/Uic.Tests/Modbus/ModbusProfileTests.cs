using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Modbus;

namespace Uic.Tests;

/// <summary>
/// Modbus 厂商地址映射：表 + 文法 + 拒绝。
///
/// 这些用例只测纯函数（不碰网络）：换算表错一位，回环测试也会绿——
/// 因为从站只是按物理偏移存值，主站换算错了两边正好一起错。所以表本身必须有独立断言。
/// </summary>
internal static class ModbusProfileTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("modbus-profile/profile_names", ProfileNames));
        tests.Add(new TestCase("modbus-profile/delta_dvp_table", DeltaDvpTable));
        tests.Add(new TestCase("modbus-profile/delta_dvp_word_bit", DeltaDvpWordBit));
        tests.Add(new TestCase("modbus-profile/delta_as300_table", DeltaAs300Table));
        tests.Add(new TestCase("modbus-profile/delta_as300_word_bit_requires_type", DeltaAs300WordBitRequiresType));
        tests.Add(new TestCase("modbus-profile/xinje_xc_table", XinjeXcTable));
        tests.Add(new TestCase("modbus-profile/xinje_xd_table", XinjeXdTable));
        tests.Add(new TestCase("modbus-profile/xinje_xd_rejects", XinjeXdRejects));
        tests.Add(new TestCase("modbus-profile/inovance_h3u_table", InovanceH3uTable));
        tests.Add(new TestCase("modbus-profile/inovance_h5u_table", InovanceH5uTable));
        tests.Add(new TestCase("modbus-profile/inovance_am_table", InovanceAmTable));
        tests.Add(new TestCase("modbus-profile/inovance_am_rejects", InovanceAmRejects));
        tests.Add(new TestCase("modbus-profile/megmeet_table", MegmeetTable));
        tests.Add(new TestCase("modbus-profile/megmeet_rejects", MegmeetRejects));
        tests.Add(new TestCase("modbus-profile/octal_and_unknown_area", OctalAndUnknownArea));
        tests.Add(new TestCase("modbus-profile/device_label_selects_profile", DeviceLabelSelectsProfile));
        tests.Add(new TestCase("modbus-profile/unknown_profile_fails_fast", UnknownProfileFailsFast));
    }

    private static Task ProfileNames(TestContext t)
    {
        t.Equal(8, ModbusProfiles.Names.Count, "eight vendor profiles are published");
        t.Equal(ModbusProfile.None, ModbusProfiles.Parse(null), "no label means no mapping");
        t.Equal(ModbusProfile.None, ModbusProfiles.Parse("  "), "blank label means no mapping");
        t.Equal(ModbusProfile.DeltaDvp, ModbusProfiles.Parse("Delta-DVP"), "labels are case-insensitive");
        t.Equal(ModbusProfile.XinjeXd, ModbusProfiles.Parse("xinje-xd"), "xinje-xd resolves");

        foreach (var expected in new[]
                 {
                     ModbusProfile.DeltaDvp, ModbusProfile.DeltaAs300,
                     ModbusProfile.XinjeXc, ModbusProfile.XinjeXd,
                     ModbusProfile.InovanceH3u, ModbusProfile.InovanceH5u, ModbusProfile.InovanceAm,
                     ModbusProfile.MegmeetMc,
                 })
        {
            var table = ModbusProfiles.Of(expected);
            t.Ok(ModbusProfiles.Names.Contains(table.Name), $"table name '{table.Name}' is public");
        }

        var ex = t.Throws<DriverException>(() => ModbusProfiles.Parse("delta"), "unknown label fails");
        t.Equal(ErrorKind.Unsupported, ex.Kind, "unknown label is unsupported");
        t.Contains(ex.Message, "delta-dvp", "the message lists a valid value");
        t.Contains(ex.Message, "megmeet-mc", "the message lists every valid value");

        return Task.CompletedTask;
    }

    private static Task DeltaDvpTable(TestContext t)
    {
        const string p = "delta-dvp";

        Check(t, p, "D100", DataType.UInt16, "holding", 4196);
        Check(t, p, "D4095", DataType.UInt16, "holding", 8191);
        Check(t, p, "D4096", DataType.UInt16, "holding", 36864);
        Check(t, p, "M0", DataType.Bool, "coil", 2048);
        Check(t, p, "M1535", DataType.Bool, "coil", 3583);
        Check(t, p, "M1536", DataType.Bool, "coil", 45056);
        Check(t, p, "S0", DataType.Bool, "coil", 0);
        Check(t, p, "X10", DataType.Bool, "discrete", 1032);
        Check(t, p, "Y10", DataType.Bool, "coil", 1288);
        Check(t, p, "T0", DataType.Bool, "coil", 1536);
        Check(t, p, "T0", DataType.Int16, "holding", 1536);
        Check(t, p, "C0", DataType.Int16, "holding", 3584);
        Check(t, p, "C511", DataType.Bool, "coil", 4095);

        Reject(t, p, "M5632", DataType.Bool, "outside M");
        Reject(t, p, "D8192", DataType.UInt16, "outside D");

        return Task.CompletedTask;
    }

    private static Task DeltaDvpWordBit(TestContext t)
    {
        var address = Check(t, "delta-dvp", "D100.3", DataType.Bool, "holding", 4196);
        t.Equal(3, address.Bit, "D100.3 keeps the bit number");

        Reject(t, "delta-dvp", "D100.3", DataType.Int16, "requires DataType.Bool");
        Reject(t, "delta-dvp", "D100.16", DataType.Bool, "bit 16 is outside 0..15");
        Reject(t, "delta-dvp", "M10.3", DataType.Bool, "M is a bit area");

        return Task.CompletedTask;
    }

    private static Task DeltaAs300Table(TestContext t)
    {
        const string p = "delta-as300";

        Check(t, p, "D100", DataType.Int16, "holding", 100);
        Check(t, p, "M0", DataType.Bool, "coil", 0);
        Check(t, p, "SM0", DataType.Bool, "coil", 16384);
        Check(t, p, "S0", DataType.Bool, "coil", 20480);
        Check(t, p, "X1", DataType.UInt16, "input", 32769);
        Check(t, p, "X1.3", DataType.Bool, "discrete", 24595);
        Check(t, p, "Y1.3", DataType.Bool, "coil", 40979);
        Check(t, p, "Y1", DataType.UInt16, "holding", 40961);
        Check(t, p, "SR0", DataType.Int16, "holding", 49152);
        Check(t, p, "T0", DataType.Int16, "holding", 57344);
        Check(t, p, "C0", DataType.Bool, "coil", 61440);
        Check(t, p, "HC0", DataType.Int32, "holding", 64512);
        Check(t, p, "E0", DataType.Int16, "holding", 65024);

        return Task.CompletedTask;
    }

    private static Task DeltaAs300WordBitRequiresType(TestContext t)
    {
        Reject(t, "delta-as300", "X1", DataType.Bool, "needs a bit number");
        Reject(t, "delta-as300", "X1.3", DataType.Int16, "requires DataType.Bool");
        Reject(t, "delta-as300", "SR0.1", DataType.Bool, "no bit access");

        return Task.CompletedTask;
    }

    private static Task XinjeXcTable(TestContext t)
    {
        const string p = "xinje-xc";

        Check(t, p, "D100", DataType.Int16, "holding", 100);
        Check(t, p, "D7999", DataType.Int16, "holding", 7999);
        Check(t, p, "D8000", DataType.Int16, "holding", 16384);
        Check(t, p, "M8000", DataType.Bool, "coil", 24576);
        Check(t, p, "D100.0", DataType.Bool, "holding", 100);
        Check(t, p, "X10", DataType.Bool, "discrete", 16392);
        Check(t, p, "Y10", DataType.Bool, "coil", 18440);
        Check(t, p, "S0", DataType.Bool, "coil", 20480);
        Check(t, p, "T0", DataType.Int16, "holding", 25600);
        Check(t, p, "T0", DataType.Bool, "coil", 25600);
        Check(t, p, "C0", DataType.Int16, "holding", 27648);

        return Task.CompletedTask;
    }

    private static Task XinjeXdTable(TestContext t)
    {
        const string p = "xinje-xd";

        Check(t, p, "D0", DataType.Int16, "holding", 0);
        Check(t, p, "D100.7", DataType.Bool, "holding", 100);
        Check(t, p, "M0", DataType.Bool, "coil", 0);
        Check(t, p, "X10", DataType.Bool, "discrete", 20488);
        Check(t, p, "Y10", DataType.Bool, "coil", 24584);
        Check(t, p, "S0", DataType.Bool, "coil", 28672);
        Check(t, p, "SM0", DataType.Bool, "coil", 36864);
        Check(t, p, "T0", DataType.Bool, "coil", 40960);
        Check(t, p, "C0", DataType.Bool, "coil", 45056);

        return Task.CompletedTask;
    }

    private static Task XinjeXdRejects(TestContext t)
    {
        Reject(t, "xinje-xd", "D20480", DataType.Int16, "outside D");
        Reject(t, "xinje-xd", "T0", DataType.Int16, "bit area");
        Reject(t, "xinje-xd", "TD0", DataType.Int16, "unknown device");
        Reject(t, "xinje-xd", "CD0", DataType.Int16, "unknown device");

        return Task.CompletedTask;
    }

    private static Task InovanceH3uTable(TestContext t)
    {
        const string p = "inovance-h3u";

        Check(t, p, "D100", DataType.Int16, "holding", 100);
        Check(t, p, "R100", DataType.Int16, "holding", 12388);
        Check(t, p, "M100", DataType.Bool, "coil", 100);
        Check(t, p, "SM0", DataType.Bool, "coil", 9216);
        Check(t, p, "S0", DataType.Bool, "coil", 57344);
        Check(t, p, "X10", DataType.Bool, "coil", 63496);
        Check(t, p, "Y10", DataType.Bool, "coil", 64520);
        Check(t, p, "TB0", DataType.Bool, "coil", 61440);
        Check(t, p, "TW0", DataType.Int16, "holding", 61440);
        Check(t, p, "CB0", DataType.Bool, "coil", 62464);
        Check(t, p, "CW0", DataType.Int16, "holding", 62464);

        return Task.CompletedTask;
    }

    private static Task InovanceH5uTable(TestContext t)
    {
        const string p = "inovance-h5u";

        Check(t, p, "D0", DataType.Int16, "holding", 0);
        Check(t, p, "R0", DataType.Int16, "holding", 12288);
        Check(t, p, "B0", DataType.Bool, "coil", 12288);
        Check(t, p, "S0", DataType.Bool, "coil", 57344);
        Check(t, p, "X10", DataType.Bool, "coil", 63496);

        Reject(t, p, "M0", DataType.Bool, "unknown device");

        return Task.CompletedTask;
    }

    private static Task InovanceAmTable(TestContext t)
    {
        const string p = "inovance-am";

        Check(t, p, "QX0.3", DataType.Bool, "coil", 3);
        Check(t, p, "IX0.3", DataType.Bool, "discrete", 3);
        Check(t, p, "MW100", DataType.UInt16, "holding", 100);
        Check(t, p, "MD100", DataType.Int32, "holding", 200);
        Check(t, p, "MB100", DataType.Byte, "holding", 50);

        var mx = Check(t, p, "MX101.3", DataType.Bool, "holding", 50);
        t.Equal(11, mx.Bit, "MX101.3 is bit 11 of register 50");

        return Task.CompletedTask;
    }

    private static Task InovanceAmRejects(TestContext t)
    {
        Reject(t, "inovance-am", "MB101", DataType.Byte, "even byte");
        Reject(t, "inovance-am", "QX0.8", DataType.Bool, "bit 8 is outside 0..7");
        Reject(t, "inovance-am", "SM0", DataType.Bool, "unknown device");
        Reject(t, "inovance-am", "SDL0", DataType.Int16, "unknown device");
        Reject(t, "inovance-am", "QX0", DataType.Bool, "needs a bit number");

        return Task.CompletedTask;
    }

    private static Task MegmeetTable(TestContext t)
    {
        const string p = "megmeet-mc";

        Check(t, p, "D0", DataType.Int16, "holding", 0);
        Check(t, p, "D12999", DataType.Int16, "holding", 12999);
        Check(t, p, "D0.3", DataType.Bool, "holding", 0);
        Check(t, p, "R0", DataType.Int16, "holding", 13000);
        Check(t, p, "R4095", DataType.Int16, "holding", 17095);
        Check(t, p, "M0", DataType.Bool, "coil", 2000);
        Check(t, p, "M2047", DataType.Bool, "coil", 4047);

        return Task.CompletedTask;
    }

    private static Task MegmeetRejects(TestContext t)
    {
        const string p = "megmeet-mc";

        Reject(t, p, "M2048", DataType.Bool, "outside M");
        Reject(t, p, "X10", DataType.Bool, "unknown device");
        Reject(t, p, "Y10", DataType.Bool, "unknown device");
        Reject(t, p, "SM0", DataType.Bool, "unknown device");
        Reject(t, p, "S0", DataType.Bool, "unknown device");
        Reject(t, p, "T0", DataType.Bool, "unknown device");
        Reject(t, p, "C0", DataType.Bool, "unknown device");

        return Task.CompletedTask;
    }

    private static Task OctalAndUnknownArea(TestContext t)
    {
        Reject(t, "delta-dvp", "X8", DataType.Bool, "octal");
        Reject(t, "delta-dvp", "Y9", DataType.Bool, "octal");

        // M010 是十进制 10，不是八进制；M 区没有前导零规则。
        Check(t, "delta-dvp", "M010", DataType.Bool, "coil", 2058);

        var ok = ModbusAddress.TryResolve(
            ModbusProfile.DeltaDvp, "Z0", DataType.Int16, out _, out var error);
        t.Ok(!ok, "unknown area is rejected");
        t.Contains(error!, "delta-dvp", "the rejection names the profile");
        t.Contains(error!, "supported:", "the rejection lists the supported areas");

        return Task.CompletedTask;
    }

    private static Task DeviceLabelSelectsProfile(TestContext t)
    {
        var (channel, device) = Setup("delta-dvp");
        t.Equal(ModbusProfile.DeltaDvp, ModbusBasics.From(device, channel, ModbusLink.Tcp).Profile,
            "the device label selects the profile");

        var (channel2, device2) = Setup(null);
        t.Equal(ModbusProfile.None, ModbusBasics.From(device2, channel2, ModbusLink.Tcp).Profile,
            "no label keeps the standard syntax");

        var (channel3, device3) = Setup("  ");
        t.Equal(ModbusProfile.None, ModbusBasics.From(device3, channel3, ModbusLink.Tcp).Profile,
            "a blank label keeps the standard syntax");

        // profile 参与单例键：同一设备 id、不同 profile 不能复用同一个 DAQ。
        var (channel4, _) = Setup(null);
        var as300 = new Device { Id = device.Id, ChannelId = channel4.Id };
        as300.Labels["profile"] = "delta-as300";

        var dvpDaq = ModbusDaq.InstanceAsync(ModbusBasics.From(device, channel, ModbusLink.Tcp))
            .GetAwaiter().GetResult();
        var as300Daq = ModbusDaq.InstanceAsync(ModbusBasics.From(as300, channel4, ModbusLink.Tcp))
            .GetAwaiter().GetResult();
        t.Ok(!ReferenceEquals(dvpDaq, as300Daq), "different profiles are different singleton keys");

        return Task.CompletedTask;
    }

    private static Task UnknownProfileFailsFast(TestContext t)
    {
        var (channel, device) = Setup("delta");

        var ex = t.Throws<DriverException>(
            () => ModbusBasics.From(device, channel, ModbusLink.Tcp), "a typo cannot be ignored");
        t.Equal(ErrorKind.Unsupported, ex.Kind, "a typo is an unsupported configuration");
        t.Contains(ex.Message, "delta-dvp", "the message lists a valid value");
        t.Contains(ex.Message, "megmeet-mc", "the message lists every valid value");

        return Task.CompletedTask;
    }

    private static (Channel Channel, Device Device) Setup(string? profile)
    {
        var labels = new Dictionary<string, string>(StringComparer.Ordinal);
        if (profile is not null) labels["profile"] = profile;

        return (
            new Channel
            {
                Id = "ch-profile",
                Protocol = "modbus-tcp",
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = 502,
            },
            new Device
            {
                Id = "dev-profile",
                ChannelId = "ch-profile",
                Labels = labels,
            });
    }

    private static PointAddress Check(
        TestContext t, string profile, string address, DataType type, string area, int offset)
    {
        var kind = ModbusProfiles.Parse(profile);
        var ok = ModbusAddress.TryResolve(kind, address, type, out var resolved, out var error);
        t.Ok(ok, $"{profile}:{address} resolves ({error})");

        t.Equal(area, resolved!.Area, $"{profile}:{address} area");
        t.Equal(offset, resolved.Offset, $"{profile}:{address} offset");
        t.Equal(PointAddressKind.Register, resolved.Kind, $"{profile}:{address} kind");

        return resolved;
    }

    private static void Reject(TestContext t, string profile, string address, DataType type, string reason)
    {
        var kind = ModbusProfiles.Parse(profile);
        var ok = ModbusAddress.TryResolve(kind, address, type, out _, out var error);

        t.Ok(!ok, $"{profile}:{address} is rejected");
        t.Ok(error is not null, $"{profile}:{address} rejection carries a message");
        t.Contains(error!, reason, $"{profile}:{address} rejection explains why");
    }
}