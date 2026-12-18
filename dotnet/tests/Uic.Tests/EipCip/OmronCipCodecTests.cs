using Uic.Codec.EipCip;

namespace Uic.Tests;

/// <summary>
/// 欧姆龙 CIP 黄金帧：证明欧姆龙标签与 <c>ethernet-ip-cip</c> 走**同一套帧**
/// （<c>0x91</c> 数据段 + ReadTag/WriteTag 头），区别只在地址解析层与驱动的字节上限。
///
/// 这是「同帧换标签模式」的验收：若日后有人给欧姆龙另起一套编组，这里会以字节级差异暴露。
/// </summary>
internal static class OmronCipCodecTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("omron/read_tag_golden_gvl", ReadTagGoldenGvl));
        tests.Add(new TestCase("omron/read_tag_golden_global", ReadTagGoldenGlobal));
        tests.Add(new TestCase("omron/write_tag_golden", WriteTagGolden));
        tests.Add(new TestCase("omron/frames_match_ethernet_ip_cip", FramesMatchEthernetCip));
    }

    private static Task ReadTagGoldenGvl(TestContext t)
    {
        // GVL.Velocity：两段 0x91 数据段。
        //   "GVL"       → 91 03 47 56 4C 00（奇数长补 0）
        //   "Velocity"  → 91 08 56 65 6C 6F 63 69 74 79（偶数长不补）
        // 路径 16 字节 = 8 字；ReadTag 头 4C + pathSize + path + elements(2B)。
        var target = Omron("GVL.Velocity");
        var cip = CipMessage.BuildReadTag(target, elements: 1);

        byte[] expected =
        {
            0x4C, 0x08,
            0x91, 0x03, 0x47, 0x56, 0x4C, 0x00,
            0x91, 0x08, 0x56, 0x65, 0x6C, 0x6F, 0x63, 0x69, 0x74, 0x79,
            0x01, 0x00,
        };

        t.Equal(Hex(expected), Hex(cip), "GLV.Velocity ReadTag is byte-identical to the symbolic dialect");

        return Task.CompletedTask;
    }

    private static Task ReadTagGoldenGlobal(TestContext t)
    {
        // 无前缀全局变量：单段 "Speed" → 91 05 53 70 65 65 64 00（5 字符补 0）。
        var target = Omron("Speed");
        var cip = CipMessage.BuildReadTag(target, elements: 3);

        byte[] expected =
        {
            0x4C, 0x04,
            0x91, 0x05, 0x53, 0x70, 0x65, 0x65, 0x64, 0x00,
            0x03, 0x00,
        };

        t.Equal(Hex(expected), Hex(cip), "a bare global variable reads as one symbol segment with the element count");

        return Task.CompletedTask;
    }

    private static Task WriteTagGolden(TestContext t)
    {
        // WriteTag：头 + 类型码(DINT=0xC4) + 元素数 + 值。与符号方言同形。
        var target = Omron("GVL.Velocity");
        var values = new byte[]
        {
            0x0A, 0x00, 0x00, 0x00, // 10
            0x0B, 0x00, 0x00, 0x00, // 11
        };
        var cip = CipMessage.BuildWriteTag(target, DataType.Int, values, elements: 2);

        byte[] expected =
        {
            0x4D, 0x08,
            0x91, 0x03, 0x47, 0x56, 0x4C, 0x00,
            0x91, 0x08, 0x56, 0x65, 0x6C, 0x6F, 0x63, 0x69, 0x74, 0x79,
            0xC4, 0x00, // DINT
            0x02, 0x00, // elements = 2
            0x0A, 0x00, 0x00, 0x00,
            0x0B, 0x00, 0x00, 0x00,
        };

        t.Equal(Hex(expected), Hex(cip), "WriteTag carries type/elements/values exactly like ethernet-ip-cip");

        return Task.CompletedTask;
    }

    private static Task FramesMatchEthernetCip(TestContext t)
    {
        // 同一形态的标签，omron 与 symbolic 两个解析器产出的目标与帧必须逐字节相同。
        foreach (var address in new[] { "Velocity", "GVL.Velocity", "Motor1.Status.Speed", "Arr[4]" })
        {
            var omron = Omron(address);
            var symbolic = Symbolic(address);

            t.Equal(Hex(CipMessage.BuildReadTag(symbolic, omron.Elements)),
                Hex(CipMessage.BuildReadTag(omron, omron.Elements)),
                $"'{address}' ReadTag is identical across dialects");
            t.Equal(symbolic.TagPath, omron.TagPath, $"'{address}' tag path matches");
            t.Equal(symbolic.Elements, omron.Elements, $"'{address}' element count matches");
        }

        return Task.CompletedTask;
    }

    private static EipTarget Omron(string address)
        => EipAddress.TryParse("omron", address, out var target, out var error)
            ? target
            : throw new InvalidOperationException($"{address}: {error}");

    private static EipTarget Symbolic(string address)
        => EipAddress.TryParse("symbolic", address, out var target, out var error)
            ? target
            : throw new InvalidOperationException($"{address}: {error}");

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
