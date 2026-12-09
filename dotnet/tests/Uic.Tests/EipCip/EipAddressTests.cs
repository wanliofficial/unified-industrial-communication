using Uic.Codec.EipCip;

namespace Uic.Tests;

/// <summary>
/// EtherNet/IP CIP 地址方言解析验收：两方言各自把 <c>addressName</c> 解析成同一个
/// <see cref="EipTarget"/>，并钉住方言识别（设备标签优先、形态猜测兜底）与拒绝路径。
///
/// 这是纯字符串逻辑，不涉及字节编组，因此正确可由用例直接钉死；字节编组在后续
/// 任务用黄金帧验收。
/// </summary>
internal static class EipAddressTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("eip/address_symbolic_parses", SymbolicParses));
        tests.Add(new TestCase("eip/address_file_parses", FileParses));
        tests.Add(new TestCase("eip/address_detect_dialect", DetectDialect));
        tests.Add(new TestCase("eip/address_rejects_garbage", RejectsGarbage));
    }

    private static Task SymbolicParses(TestContext t)
    {
        // 简单标签
        AssertParse(t, null, "Speed", EipDialect.Symbolic, "Speed", 1);
        // 结构成员：点号分隔
        AssertParse(t, null, "Motor1.Run", EipDialect.Symbolic, "Motor1.Run", 1);
        // 数组下标
        AssertParse(t, null, "Speed[3]", EipDialect.Symbolic, "Speed", 3);

        return Task.CompletedTask;
    }

    private static Task FileParses(TestContext t)
    {
        AssertParse(t, null, "N7:0", EipDialect.File, "N7:0", 1);
        AssertParse(t, null, "F8:1", EipDialect.File, "F8:1", 1);
        // 段成员（定时器 ACC）
        AssertParse(t, null, "T4:2.ACC", EipDialect.File, "T4:2.ACC", 1);
        // 文件数组：无冒号，自动形态会判给符号方言，故需显式 dialect=file
        AssertParse(t, "file", "N7[3]", EipDialect.File, "N7", 3);

        return Task.CompletedTask;
    }

    private static Task DetectDialect(TestContext t)
    {
        // 设备标签显式指定方言时，覆盖形态猜测：
        // 形态上「含冒号」本会判为 file，但显式 symbolic 要按 symbolic 解析。
        var ok = EipAddress.TryParse("symbolic", "Speed", out var target, out var error);
        t.Ok(ok, $"label forces symbolic: {error}");
        t.Equal(EipKind.Tag, target.Kind, "kind");
        t.Equal("Speed", target.TagPath, "label forces symbolic even without a colon");

        // 显式 file，且含冒号
        ok = EipAddress.TryParse("file", "N7:0", out target, out error);
        t.Ok(ok, $"label forces file: {error}");
        t.Equal("N7:0", target.TagPath, "file tag path");

        // auto（缺省）：形态猜测——含冒号判 file，否则 symbolic
        ok = EipAddress.TryParse(null, "Motor1.Run", out target, out error);
        t.Ok(ok, $"auto symbolic: {error}");
        t.Equal(EipDialect.Symbolic, target.Dialect, "dot form auto-detects as symbolic");

        ok = EipAddress.TryParse("auto", "N7:0", out target, out error);
        t.Ok(ok, $"auto file: {error}");
        t.Equal(EipDialect.File, target.Dialect, "colon form auto-detects as file");

        return Task.CompletedTask;
    }

    private static Task RejectsGarbage(TestContext t)
    {
        // 空
        AssertReject(t, null, "", "empty");
        AssertReject(t, null, "   ", "blank");

        // 符号标签：连续点号 / 尾点号 / 数字开头 / 非法字符
        AssertReject(t, null, "Motor1..Run", "double dot");
        AssertReject(t, null, "Motor1.", "trailing dot");
        AssertReject(t, null, "1Motor", "digit-leading segment");
        AssertReject(t, null, "Mo tor", "space in tag");

        // 符号标签：数组下标非法
        AssertReject(t, null, "Speed[0]", "zero array index");
        AssertReject(t, null, "Speed[3", "unclosed array index");
        AssertReject(t, null, "Speed[x]", "non-numeric array index");

        // 文件地址：缺冒号元素 / 空元素 / 空文件号 / 非数字文件号 / 负元素
        // （含冒号的才自动判给文件方言；纯数字文件号 N70 无冒号时会落到符号方言，视为合法标签。）
        AssertReject(t, null, "N7:", "empty element");
        AssertReject(t, null, "N:0", "empty file number");
        AssertReject(t, null, "N7x:0", "non-digit file number");
        AssertReject(t, null, "N7:-1", "negative element");

        return Task.CompletedTask;
    }

    private static void AssertParse(
        TestContext t, string? label, string address, EipDialect dialect, string tagPath, int elements)
    {
        var ok = EipAddress.TryParse(label, address, out var target, out var error);
        t.Ok(ok, $"'{address}' should parse ({error})");
        t.Equal(dialect, target.Dialect, $"'{address}' dialect");
        t.Equal(EipKind.Tag, target.Kind, $"'{address}' kind");
        t.Equal(tagPath, target.TagPath, $"'{address}' tag path");
        t.Equal(elements, target.Elements, $"'{address}' element count");
    }

    private static void AssertReject(TestContext t, string? label, string address, string what)
    {
        var ok = EipAddress.TryParse(label, address, out _, out var error);
        t.Ok(!ok, $"'{address}' ({what}) must be rejected");
        t.Ok(!string.IsNullOrEmpty(error), $"'{address}' ({what}) rejection carries a message");
    }
}
