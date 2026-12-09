using Uic.Domain;

namespace Uic.Driver;

/// <summary>
/// 驱动读写所需的点位视图。
///
/// 结构化地址（area/offset/bit/fileId…）不再进配置模型：配置里只存协议私有的
/// 文本 <see cref="AddressName"/>，这里按需解析成 <see cref="PointAddress"/> 供组帧。
/// 目标框架已知协议时，文本的语义由拥有它的驱动解释。
/// </summary>
public sealed record PointRef(
    string Id,
    string AddressName,
    DataType DataType,
    DataFormat ByteOrder,
    int Length,
    int Count = 0)
{
    /// <summary>
    /// 解析后的结构化地址，按需解析。
    ///
    /// 惰性而非构造时急切解析：<c>addressName</c> 的语法是**协议私有**的，像 EtherNet/IP
    /// 的符号标签 <c>Motor1.Run</c> 或文件地址 <c>N7:0</c> 本就不合 <c>area:offset</c> 形态。
    /// 若在构造点位视图时就急切解析，那些驱动连点位都建不起来——但它们的驱动根本不读本属性。
    /// 结构寻址驱动（Modbus/S7/MC）行为不变：它们一访问仍会解析，非法地址仍在同一处暴露。
    ///
    /// 用无缓存的表达式体属性而非可变缓存字段：<see cref="PointRef"/> 是 record，字段会进
    /// 合成相等性，可变缓存字段会让「同一地址」的点位在缓存填充前后比较出不相等的结果。
    /// 解析开销相对每轮网络 I/O 可忽略（各驱动每轮对每点访问常数次）。
    /// </summary>
    public PointAddress Address => AddressText.Parse(AddressName);

    public static PointRef Of(Device device, Point point) => new(
        point.Id,
        point.AddressName,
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