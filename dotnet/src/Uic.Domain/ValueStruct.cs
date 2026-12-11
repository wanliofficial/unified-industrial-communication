using System.Diagnostics.CodeAnalysis;

namespace Uic.Domain;

/// <summary>
/// 结构体（UDT）点位的一次读/写值：只承载「成员名 → <see cref="DataValue"/>」映射。
///
/// 刻意不在这里引入新标量类型，也不写第二份字节序：位宽、字节序、字符串长度这些编码细节
/// 全部归 CIP 编解码层（CipStructCodec）负责，本类型只保存解码后的结果供按成员名取值。
/// 成员名大小写敏感（CIP 的 UDT 成员名即如此），查找统一用 <see cref="StringComparer.Ordinal"/>，
/// 避免不同平台/区域设置下出现「同一个成员有时找得到有时找不到」。
/// </summary>
public sealed record ValueStruct
{
    private static readonly IReadOnlyDictionary<string, DataValue> EmptyMembers =
        new Dictionary<string, DataValue>(StringComparer.Ordinal);

    public IReadOnlyDictionary<string, DataValue> Members { get; init; } = EmptyMembers;

    /// <summary>
    /// 由键值对序列建立结构值。这里做一次防御性拷贝并冻结比较器口径：
    /// 同名成员出现两次说明上游模板解析有 bug，宁可报错也不要静默覆盖丢数据。
    /// </summary>
    public static ValueStruct Create(IEnumerable<KeyValuePair<string, DataValue>> members)
    {
        ArgumentNullException.ThrowIfNull(members);

        var map = new Dictionary<string, DataValue>(StringComparer.Ordinal);
        foreach (var (name, value) in members)
        {
            if (name is null || value is null)
                throw new ArgumentException("UDT member name and value must not be null", nameof(members));
            if (!map.TryAdd(name, value))
                throw new ArgumentException($"duplicate UDT member '{name}'", nameof(members));
        }

        return new ValueStruct { Members = map };
    }

    /// <summary>按成员名取值；找不到返回 false（不抛），由调用方决定是跳过还是报错。</summary>
    public bool TryGet(string name, [MaybeNullWhen(false)] out DataValue value)
        => Members.TryGetValue(name, out value);

    /// <summary>按成员名取值；成员不存在抛 <see cref="KeyNotFoundException"/>，与字典语义一致。</summary>
    public DataValue this[string name] => Members[name];
}
