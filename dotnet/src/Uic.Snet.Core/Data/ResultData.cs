using System.Collections.Concurrent;
using Snet.Model.data;
using Snet.Model.@enum;

namespace Snet.Core.data;

/// <summary>
/// 一次读操作的载荷：按地址名索引的 <see cref="AddressValue"/> 字典。
///
/// 为什么用字典而不是数组：AddressName 是配置侧稳定键，字典让「按名取值」
/// 成为 O(1)，也天然表达「点数不定」。
/// </summary>
public class ResultData : ConcurrentDictionary<string, AddressValue>
{
    /// <summary>所有点的质量都是 Normal 或 None 才算整体成功。</summary>
    public bool IsSuccess
    {
        get
        {
            foreach (var v in Values)
            {
                if (v.Quality is not (QualityType.Normal or QualityType.None)) return false;
            }
            return true;
        }
    }

    /// <summary>单点返回标量值；多点返回 key→值 的字典；空字典返回 null。</summary>
    public object? ResultValue
    {
        get
        {
            if (Count == 0) return null;
            if (Count == 1) return Values.First().ResultValue;
            var map = new Dictionary<string, object?>(Count);
            foreach (var kv in this) map[kv.Key] = kv.Value.ResultValue;
            return map;
        }
    }

    /// <summary>单点时返回该点；多点（或空）返回一个新的空点，避免误取到「任意一个」。</summary>
    public AddressValue ToAddressValue()
    {
        if (Count == 1) return Values.First();
        return new AddressValue();
    }
}

/// <summary>同一批次的点数组变体：保留顺序，适合按序发布/落库。</summary>
public class ResultDataArray : List<AddressValue>
{
    public bool IsSuccess
    {
        get
        {
            foreach (var v in this)
            {
                if (v.Quality is not (QualityType.Normal or QualityType.None)) return false;
            }
            return true;
        }
    }

    public object?[] ResultValue => this.Select(v => v.ResultValue).ToArray();
}

/// <summary>
/// 把读结果转回 <see cref="Address"/> 容器（配置/再发布时用）。
/// AddressValue 继承自 AddressDetails，可直接作为点位收集。
/// </summary>
public static class ModelToAddress
{
    public static Address ToAddress(IEnumerable<AddressValue> values)
    {
        var address = new Address();
        foreach (var v in values) address.AddressArray.Add(v);
        return address;
    }

    public static Address ToAddress(ResultData data) => ToAddress(data.Values);
}