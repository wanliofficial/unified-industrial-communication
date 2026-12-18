using Uic.Codec.EipCip;

namespace Uic.Tests;

/// <summary>
/// 欧姆龙 NJ/NX CIP 地址方言验收（<c>dialect=omron</c>）。
///
/// 欧姆龙与 ControlLogix 共用 CIP 符号标签（<c>0x91</c> 数据段），语法几乎一致：单段全局变量、
/// GVL/程序段点号、单维数组、位段。差异只在「多维数组明确拒绝」一处，故正确性可由用例直接钉死。
/// 这里同时验证 <c>dialect=omron</c> 会被派发到 <see cref="OmronCipAddress"/> 而不是符号解析器。
/// </summary>
internal static class OmronCipAddressTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("omron/address_global_variable", GlobalVariable));
        tests.Add(new TestCase("omron/address_gvl_and_program_paths", GvlAndProgramPaths));
        tests.Add(new TestCase("omron/address_array_and_member", ArrayAndMember));
        tests.Add(new TestCase("omron/address_bit_segment", BitSegment));
        tests.Add(new TestCase("omron/address_dialect_dispatch", DialectDispatch));
        tests.Add(new TestCase("omron/address_rejects_multidim_and_garbage", RejectsMultidimAndGarbage));
    }

    private static Task GlobalVariable(TestContext t)
    {
        // 无前缀全局变量：单段标识符。
        AssertParse(t, "Velocity", "Velocity", 1);
        AssertParse(t, "RunCount", "RunCount", 1);
        AssertParse(t, "_Private", "_Private", 1);

        return Task.CompletedTask;
    }

    private static Task GvlAndProgramPaths(TestContext t)
    {
        // GVL 全局变量与 POU 变量：点号分段，段名与整路径原样保留给 CipPath.Symbolic。
        AssertParse(t, "GVL.Velocity", "GVL.Velocity", 1);
        AssertParse(t, "Program.Main.Motor1.Run", "Program.Main.Motor1.Run", 1);

        return Task.CompletedTask;
    }

    private static Task ArrayAndMember(TestContext t)
    {
        // 单维数组：Var[n] 从元素 0 起读 n 个；结构体成员：点号末段为标识符。
        AssertParse(t, "Arr[3]", "Arr", 3);
        AssertParse(t, "GVL.Values[16]", "GVL.Values", 16);
        AssertParse(t, "Motor1.Status.Speed", "Motor1.Status.Speed", 1);

        return Task.CompletedTask;
    }

    private static Task BitSegment(TestContext t)
    {
        // 位段：末段纯数字（Var.0 / Var.7）与 ControlLogix 同形，走 CipPath 的位段编码。
        AssertParse(t, "Flag.0", "Flag.0", 1);
        AssertParse(t, "Motor1.Word.7", "Motor1.Word.7", 1);

        return Task.CompletedTask;
    }

    private static Task DialectDispatch(TestContext t)
    {
        // dialect=omron 必须派发到欧姆龙解析器；同一形态走 symbolic 也一样（帧层零差异的根基）。
        var ok = EipAddress.TryParse("omron", "GVL.Velocity", out var target, out var error);
        t.Ok(ok, $"omron dialect parses a GVL tag ({error})");
        t.Equal(EipDialect.Symbolic, target.Dialect, "omron tags are CIP symbolic dialect");
        t.Equal(EipKind.Tag, target.Kind, "omron tags address a controller tag");

        // 欧姆龙方言也必须能解析位段（末段纯数字），而不是当成非法段。
        ok = EipAddress.TryParse("omron", "Flag.3", out target, out error);
        t.Ok(ok, $"omron dialect parses a bit segment ({error})");
        t.Equal("Flag.3", target.TagPath, "bit segment stays in the tag path");

        return Task.CompletedTask;
    }

    private static Task RejectsMultidimAndGarbage(TestContext t)
    {
        // 多维数组：v1 不支持，必须点名 multi-dimensional 而不是静默按单维解析。
        var ok = EipAddress.TryParse("omron", "Arr[0,1]", out _, out var error);
        t.Ok(!ok, "multi-dimensional array is rejected");
        t.Contains(error, "multi-dimensional", "the error names multi-dimensional arrays");

        // 其余语法错与符号解析器一致。
        AssertReject(t, "", "empty");
        AssertReject(t, "   ", "blank");
        AssertReject(t, "GVL..Velocity", "double dot");
        AssertReject(t, "GVL.", "trailing dot");
        AssertReject(t, "1Variable", "digit-leading segment");
        AssertReject(t, "Arr[0]", "zero array index");
        AssertReject(t, "Arr[5", "unclosed array index");
        AssertReject(t, "Arr[x]", "non-numeric array index");

        return Task.CompletedTask;
    }

    private static void AssertParse(TestContext t, string address, string tagPath, int elements)
    {
        var ok = EipAddress.TryParse("omron", address, out var target, out var error);
        t.Ok(ok, $"'{address}' should parse ({error})");
        t.Equal(EipDialect.Symbolic, target.Dialect, $"'{address}' dialect");
        t.Equal(EipKind.Tag, target.Kind, $"'{address}' kind");
        t.Equal(tagPath, target.TagPath, $"'{address}' tag path");
        t.Equal(elements, target.Elements, $"'{address}' element count");
    }

    private static void AssertReject(TestContext t, string address, string what)
    {
        var ok = EipAddress.TryParse("omron", address, out _, out var error);
        t.Ok(!ok, $"'{address}' ({what}) must be rejected");
        t.Ok(!string.IsNullOrEmpty(error), $"'{address}' ({what}) rejection carries a message");
    }
}
