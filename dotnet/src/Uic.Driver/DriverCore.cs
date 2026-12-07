using Uic.Domain;

namespace Uic.Driver;

/// <summary>
/// 一次批量读覆盖的点位集合。批量规划器的输出单位。
///
/// 过渡期类型：1a/1b 的驱动与适配器都还按「点位窗口」组织请求。1c 收口到
/// <c>Point.AddressName</c> 后，窗口合并逻辑移入驱动内部，这个类型随
/// <see cref="Uic.Engine.ReadPlanner"/> 一起退役。
/// </summary>
public sealed record ReadSpan(string Id, IReadOnlyList<PointRef> Points)
{
    public IEnumerable<string> PointIds => Points.Select(p => p.Id);
}

/// <summary>
/// 驱动读写所需的点位视图。
///
/// 过渡期类型：Snet 的 <c>AddressDetails</c> 只有地址名/类型/元素数，表达不了
/// area/offset/bit/fileId 与 <see cref="ByteOrder"/>；1b 期间这些协议私有信息随
/// <c>AddressExtendParam</c> 一起传给驱动。1c 把结构化地址收口到不透明的
/// <c>AddressName</c> 后，这个类型退役。
/// </summary>
public sealed record PointRef(
    string Id,
    Address Address,
    DataType DataType,
    ByteOrder ByteOrder,
    int Length,
    int Count = 0)
{
    public static PointRef Of(Device device, Point point) => new(
        point.Id,
        point.Address,
        point.DataType,
        point.ByteOrder ?? device.ByteOrder,
        point.Length > 0 ? Math.Max(1, (point.Length + 1) / 2) : point.RegisterCount(),
        point.Count);

    public int ByteLength => Length * 2;

    /// <summary>元素个数：0 或 1 表示标量。</summary>
    public int Elements => Count > 1 ? Count : 1;

    public bool IsArray => Count > 1;
}

/// <summary>
/// 驱动层写入命令。与 API 层的写入请求分开，避免协议细节泄漏到接口层。
/// <see cref="Value"/> 永远是**寄存器原始值**：scale/offset 的反算在调度器里完成，
/// 驱动不该知道点位表里的工程量口径。
/// </summary>
public sealed record WriteCommand(PointRef Point, DataValue Value, bool Confirm = false);

/// <summary>原始采样：驱动只负责「值 + 质量 + 设备时标」，缩放与死区在上层。</summary>
public sealed record RawSample(
    string PointId,
    DataValue? Value,
    QualityType Quality,
    DateTimeOffset? DeviceTime,
    string? Error = null);

/// <summary>一条活的订阅。</summary>
public interface ISubscription : IAsyncDisposable
{
    /// <summary>订阅建立时实际协商出的发布周期。诊断用。</summary>
    TimeSpan PublishingInterval { get; }
}

/// <summary>错误分类。驱动内部据此决定「能否在同一轮里继续」并落到 <see cref="Quality"/>。</summary>
public enum ErrorKind
{
    Timeout,
    Connection,
    Protocol,
    Address,
    Permission,
    Unsupported,
    Canceled,
    Internal,
}

public sealed class DriverException : Exception
{
    public ErrorKind Kind { get; }
    public bool Temporary { get; }
    public string Protocol { get; }
    public string Op { get; }

    public DriverException(
        ErrorKind kind,
        string protocol,
        string op,
        string message,
        bool temporary = false,
        Exception? inner = null)
        : base($"{protocol}/{op} {kind}: {message}", inner)
    {
        Kind = kind;
        Protocol = protocol;
        Op = op;
        Temporary = temporary;
    }

    public static DriverException Timeout(string protocol, string op, string message, Exception? inner = null)
        => new(ErrorKind.Timeout, protocol, op, message, temporary: true, inner);

    public static DriverException Connection(string protocol, string op, string message, Exception? inner = null)
        => new(ErrorKind.Connection, protocol, op, message, temporary: true, inner);

    public static DriverException ProtocolError(string protocol, string op, string message, Exception? inner = null)
        => new(ErrorKind.Protocol, protocol, op, message, temporary: false, inner);

    public static DriverException Address(string protocol, string op, string message)
        => new(ErrorKind.Address, protocol, op, message, temporary: false);

    public static DriverException Unsupported(string protocol, string op, string message)
        => new(ErrorKind.Unsupported, protocol, op, message, temporary: false);

    public static DriverException Permission(string protocol, string op, string message)
        => new(ErrorKind.Permission, protocol, op, message, temporary: false);
}

/// <summary>错误 → 质量码的统一映射。所有驱动共用一个实现，避免各自造词。</summary>
public static class QualityMap
{
    public static QualityType From(ErrorKind kind) => kind switch
    {
        ErrorKind.Timeout => QualityType.Exception,
        ErrorKind.Connection => QualityType.Exception,
        ErrorKind.Address => QualityType.DataTypeError,
        ErrorKind.Unsupported or ErrorKind.Permission => QualityType.Exception,
        ErrorKind.Canceled => QualityType.Exception,
        _ => QualityType.Exception,
    };
}