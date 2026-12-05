using Snet.Model.@event;
using Snet.Model.data;

namespace Snet.Core.management;

/// <summary>事件管理器接口（子项目 0 桩）。真正的事件分发后续子项目实现。</summary>
public interface IEventManager
{
    Task RaiseDataAsync(EventDataResult result);
    Task RaiseInfoAsync(EventInfoResult result);
    Task RaiseLanguageAsync(EventLanguageResult result);
}

/// <summary>
/// 事件管理器骨架：默认不向任何订阅者分发（空实现即成功）。
/// 真正的事件总线在子项目 1 接线 DeviceActor 时落地。
/// </summary>
public sealed class EventManager : IEventManager
{
    public static EventManager Instance { get; } = new();

    public Task RaiseDataAsync(EventDataResult result) => Task.CompletedTask;

    public Task RaiseInfoAsync(EventInfoResult result) => Task.CompletedTask;

    public Task RaiseLanguageAsync(EventLanguageResult result) => Task.CompletedTask;
}

/// <summary>语言管理器接口（子项目 0 桩）。</summary>
public interface ILanguageManager
{
    Snet.Model.@enum.LanguageType GetLanguage();
    bool SetLanguage(Snet.Model.@enum.LanguageType language);
}

/// <summary>语言管理器骨架：内存记忆当前语言。</summary>
public sealed class LanguageManager : ILanguageManager
{
    public static LanguageManager Instance { get; } = new();

    private Snet.Model.@enum.LanguageType _language = Snet.Model.@enum.LanguageType.zh;

    public Snet.Model.@enum.LanguageType GetLanguage() => _language;

    public bool SetLanguage(Snet.Model.@enum.LanguageType language)
    {
        _language = language;
        return true;
    }
}