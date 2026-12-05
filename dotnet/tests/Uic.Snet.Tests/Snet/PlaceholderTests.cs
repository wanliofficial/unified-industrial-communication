using Uic.Tests;

namespace Snet;

/// <summary>
/// 骨架阶段的占位用例。
///
/// 存在的唯一目的：让 Uic.Snet.Tests 在还没有任何真实用例时也能跑通一次
/// 构建 → 运行 → 断言 的闭环，后续任务替换成真正的测试即可。
/// </summary>
internal static class PlaceholderTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("snet/placeholder", t =>
        {
            t.Equal(1, 1, "placeholder smoke");
            return Task.CompletedTask;
        }));
    }
}