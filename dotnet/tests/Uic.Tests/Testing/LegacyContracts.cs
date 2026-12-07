using Microsoft.Extensions.Logging;
using SnetInterface = Snet.Model.@interface;
using Uic.Domain;

namespace Uic.Driver;

// 仅测试用：生产侧 1c 已删除 IDriver/IConn 旧契约。引擎用例需要注入「假驱动」，
// 这些类型保留在测试程序集里，配合 LegacyDaq 把它们接到 IDaq 上。这样引擎测试的
// 关注点（退避、熔断、分桶、假死）仍然可以用最简单的方式驱动，而不必每个用例都
// 实现完整的 IDaq。

public enum DriverRole
{
    Master,
    Slave,
    Both,
}

public enum CapState
{
    Supported,
    Unsupported,
    RuntimeDependent,
    Experimental,
}

public sealed record Capabilities(
    CapState Read = CapState.Supported,
    CapState Write = CapState.Unsupported,
    CapState Subscribe = CapState.Unsupported,
    CapState Browse = CapState.Unsupported,
    CapState Discovery = CapState.Unsupported,
    CapState MultiRead = CapState.Supported,
    CapState BitAccess = CapState.Unsupported,
    CapState StructTypes = CapState.Unsupported);

public sealed record ConfigField(
    string Name,
    string Label,
    string Type,
    bool Required = false,
    object? Default = null,
    IReadOnlyList<string>? Enum = null,
    string? Placeholder = null,
    string? Help = null,
    string Scope = "device");

public sealed record DriverMeta
{
    public required string Id { get; init; }
    public required string Name { get; init; }
    public string Version { get; init; } = "1.0.0";
    public string SdkVersion { get; init; } = DriverSdk.Version;
    public IReadOnlyList<DriverRole> Roles { get; init; } = new[] { DriverRole.Master };
    public IReadOnlyList<string> Transports { get; init; } = new[] { "tcp" };
    public IReadOnlyList<PointAddressKind> AddressKinds { get; init; } = new[] { PointAddressKind.Register };
    public Capabilities Capabilities { get; init; } = new();
    public IReadOnlyList<ConfigField> ConfigFields { get; init; } = Array.Empty<ConfigField>();
    public IReadOnlyList<ConfigField> PointFields { get; init; } = Array.Empty<ConfigField>();
    public string? Description { get; init; }
}

public static class DriverSdk
{
    public const string Version = "1.0";
}

public sealed record OpenContext(
    Channel Channel,
    Device Device,
    ILogger Log,
    IMetrics Metrics,
    string? DataDir = null,
    TimeProvider? Time = null);

public interface IMetrics
{
    void Counter(string name, double delta, IReadOnlyDictionary<string, string>? labels = null);
    void Observe(string name, double value, IReadOnlyDictionary<string, string>? labels = null);
}

public interface IDriver
{
    DriverMeta Meta { get; }
    IConn Open(OpenContext context);
}

public interface IConn : IAsyncDisposable
{
    Task ProbeAsync(CancellationToken ct);
    Task<IReadOnlyList<RawSample>> ReadAsync(IReadOnlyList<PointRef> points, CancellationToken ct);
    Task<IReadOnlyList<WriteResult>> WriteAsync(IReadOnlyList<WriteCommand> commands, CancellationToken ct);
}

/// <summary>
/// 测试用注册表：把旧式 <see cref="IDriver"/> 包装成 <see cref="IDaqFactory"/> 后
/// 注册进真实的 <see cref="DaqRegistry"/>，这样调度器看到的仍是生产路径。
/// </summary>
public class DriverRegistry : DaqRegistry
{
    public void Register(IDriver driver) => Register(new LegacyDaqFactory(driver));
    public void Register(params IDriver[] drivers)
    {
        foreach (var driver in drivers) Register(driver);
    }
}

/// <summary>测试用 <see cref="IDaqFactory"/>：把一个旧式 <see cref="IDriver"/> 包成 <see cref="IDaq"/>。</summary>
internal sealed class LegacyDaqFactory(IDriver driver) : IDaqFactory
{
    public string Protocol => driver.Meta.Id;

    public SnetInterface.IDaq Create(Device device, Channel channel)
        => new LegacyDaq(driver, channel, device);
}