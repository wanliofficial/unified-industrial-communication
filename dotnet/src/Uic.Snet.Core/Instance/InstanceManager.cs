using System.Collections.Concurrent;
using Snet.Model.@interface;

namespace Snet.Core.instance;

/// <summary>
/// 全局实例登记表（子项目 0 桩）：按 Id 取回 <see cref="IInstance"/>。
///
/// 为什么要有这一层而不是直接拿单例池：上层（WebApi/配置热更新）需要按「用户给的名字」
/// 找人，而 CoreUnify 的池是按配置对象为键的；这里补一层字符串 Id 映射。
/// </summary>
public static class InstanceManager
{
    private static readonly ConcurrentDictionary<string, IInstance> _map = new(StringComparer.Ordinal);

    public static bool Register(string id, IInstance instance)
        => !string.IsNullOrEmpty(id) && instance is not null && _map.TryAdd(id, instance);

    public static IInstance? Get(string id)
        => !string.IsNullOrEmpty(id) && _map.TryGetValue(id, out var v) ? v : null;

    public static bool Remove(string id) => _map.TryRemove(id, out _);

    public static IReadOnlyCollection<string> Ids => (IReadOnlyCollection<string>)_map.Keys;
}

/// <summary>
/// 实例窗口（子项目 0 桩）：一个独立的 Id→IInstance 命名字典，
/// 适合「一个业务模块只看见自己那批实例」的隔离场景。
/// </summary>
public sealed class InstanceWindow
{
    private readonly ConcurrentDictionary<string, IInstance> _map = new(StringComparer.Ordinal);

    public bool Register(string id, IInstance instance)
        => !string.IsNullOrEmpty(id) && instance is not null && _map.TryAdd(id, instance);

    public IInstance? Get(string id)
        => !string.IsNullOrEmpty(id) && _map.TryGetValue(id, out var v) ? v : null;

    public bool Remove(string id) => _map.TryRemove(id, out _);

    public IInstance? this[string id]
    {
        get => Get(id);
    }
}