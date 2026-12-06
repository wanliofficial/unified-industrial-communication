using System.Collections.Concurrent;
using Snet.Model.@interface;
using Uic.Domain;

namespace Uic.Driver;

/// <summary>
/// 协议工厂：把「设备 + 通道」翻译成该协议的配置（basics），再经
/// <c>CoreUnify</c> 单例池拿到一个 <see cref="IDaq"/>。
///
/// 为什么不直接让引擎 <c>new</c> 一个 <see cref="IDaq"/>：每个协议在自己的程序集里、
/// 有自己的 <c>O</c>/<c>D</c> 泛型参数（见 <c>DaqAbstract&lt;O,D&gt;</c>）。引擎不能也不该
/// 认识 <c>ModbusBasics</c> 这类协议私有类型；工厂是「协议私有知识」唯一的落点，
/// 引擎只认返回的 <see cref="IDaq"/>。这样加一个协议只动工厂，引擎一行不改。
///
/// 工厂实现必须把 <c>Device.Id</c> 放进配置：否则两台设备会深比较相等、
/// <c>InstanceAsync</c> 返回同一个实例，把「每设备一条连接、串行采集」的模型破坏掉。
/// </summary>
public interface IDaqFactory
{
    /// <summary>与 <see cref="Channel.Protocol"/> 对齐的协议名（如 "virtual"、"modbus-tcp"）。</summary>
    string Protocol { get; }

    /// <summary>为具体设备/通道取得（或创建并登记）该协议的 <see cref="IDaq"/> 单例。</summary>
    IDaq Create(Device device, Channel channel);
}

/// <summary>
/// 协议工厂注册表：把 <see cref="Channel.Protocol"/> 映射到一个 <see cref="IDaqFactory"/>。
///
/// 这是现 <c>DriverRegistry</c> 的替身——旧的按 <c>Meta.Id</c> 找 <c>IDriver</c>，
/// 新的按通道协议找能造 <c>IDaq</c> 的工厂。第一版仍是编译期静态注册；
/// 进程外插件/热加载留后续子项目，顺序不能反：先证明架构，再谈生态。
///
/// 键大小写不敏感：配置里写 <c>"Modbus-TCP"</c> 与 <c>"modbus-tcp"</c> 是同一协议，
/// 让「改了大小写就找不到驱动」成为不可能。
/// </summary>
public sealed class DaqRegistry
{
    private readonly ConcurrentDictionary<string, IDaqFactory> _factories =
        new(StringComparer.OrdinalIgnoreCase);

    /// <summary>注册一个工厂。协议名重复直接拒绝，不静默覆盖。</summary>
    public void Register(IDaqFactory factory)
    {
        ArgumentNullException.ThrowIfNull(factory);

        var protocol = factory.Protocol;
        if (string.IsNullOrWhiteSpace(protocol))
            throw new ArgumentException("daq factory protocol must not be empty", nameof(factory));

        if (!_factories.TryAdd(protocol, factory))
            throw new InvalidOperationException($"protocol '{protocol}' already has a registered daq factory");
    }

    public void Register(params IDaqFactory[] factories)
    {
        foreach (var f in factories) Register(f);
    }

    /// <summary>按协议名取工厂。未注册抛错，而不是返回 null——调用方漏配协议时应当尽快暴露。</summary>
    public IDaqFactory Get(string protocol) =>
        _factories.TryGetValue(protocol ?? string.Empty, out var f)
            ? f
            : throw new KeyNotFoundException($"no daq factory is registered for protocol '{protocol}'");

    public bool TryGet(string protocol, out IDaqFactory factory) =>
        _factories.TryGetValue(protocol ?? string.Empty, out factory!);

    /// <summary>已注册的协议名，按序排列。诊断与配置预检用。</summary>
    public IReadOnlyList<string> Protocols =>
        _factories.Keys.OrderBy(k => k, StringComparer.Ordinal).ToArray();
}