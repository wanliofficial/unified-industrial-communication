using Uic.Domain;

namespace Uic.Tests;

/// <summary>
/// ValueStruct：UDT 成员映射的「只读快照 + 大小写敏感 + 重复名拒绝」三条核心语义。
/// 值模型不含字节序逻辑，故无黄金帧断言，只钉住成员容器行为。
/// </summary>
internal static class ValueStructTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("value_struct/create_roundtrip", CreateRoundtrip));
        tests.Add(new TestCase("value_struct/case_sensitive_and_missing", CaseSensitiveAndMissing));
        tests.Add(new TestCase("value_struct/duplicate_rejected", DuplicateRejected));
        tests.Add(new TestCase("value_struct/copy_is_detached", CopyIsDetached));
    }

    private static Task CreateRoundtrip(TestContext t)
    {
        var a = DataValue.Number(DataType.UInt16, 7);
        var b = DataValue.Boolean(true);
        var vs = ValueStruct.Create(new[]
        {
            new KeyValuePair<string, DataValue>("Speed", a),
            new KeyValuePair<string, DataValue>("Run", b),
        });
        t.Equal(2, vs.Members.Count, "member count preserved");
        t.Equal(a, vs["Speed"], "indexer returns the stored DataValue");
        t.Equal(b, vs["Run"], "second member");
        t.Ok(vs.TryGet("Speed", out var got), "TryGet finds existing member");
        t.Equal(a, got, "TryGet returns the stored value");
        return Task.CompletedTask;
    }

    private static Task CaseSensitiveAndMissing(TestContext t)
    {
        var vs = ValueStruct.Create(new[]
        {
            new KeyValuePair<string, DataValue>("Speed", DataValue.Number(DataType.Float, 1.5)),
        });
        t.Ok(!vs.TryGet("speed", out var missing), "member lookup is case-sensitive");
        t.Ok(missing is null, "missing TryGet leaves out value null");
        var ex = t.Throws<KeyNotFoundException>(() => _ = vs["speed"], "indexer on missing member throws");
        t.Contains(ex.Message, "speed", "exception names the missing member");
        return Task.CompletedTask;
    }

    private static Task DuplicateRejected(TestContext t)
    {
        var ex = t.Throws<ArgumentException>(() => ValueStruct.Create(new[]
        {
            new KeyValuePair<string, DataValue>("X", DataValue.Number(DataType.UInt16, 1)),
            new KeyValuePair<string, DataValue>("X", DataValue.Number(DataType.UInt16, 2)),
        }), "duplicate member name rejected");
        t.Contains(ex.Message, "X", "exception names the duplicate");
        return Task.CompletedTask;
    }

    private static Task CopyIsDetached(TestContext t)
    {
        var source = new List<KeyValuePair<string, DataValue>>
        {
            new("A", DataValue.Number(DataType.UInt16, 1)),
        };
        var vs = ValueStruct.Create(source);
        source.Add(new("B", DataValue.Number(DataType.UInt16, 2)));
        t.Equal(1, vs.Members.Count, "Create snapshots the enumerable");
        return Task.CompletedTask;
    }
}
