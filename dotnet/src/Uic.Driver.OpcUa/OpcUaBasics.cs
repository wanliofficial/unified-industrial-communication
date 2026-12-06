using Opc.Ua;
using Uic.Domain;

namespace Uic.Driver.OpcUa;

/// <summary>
/// OPC UA 运行时配置：从 <see cref="Device"/>/<see cref="Channel"/> 解析出来，交给
/// <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 为什么把 <see cref="OpcUaClientOptions"/> 摊平到这一层：单例池按「配置值相等」复用实例，
/// 只有真正影响「怎么连、等多久」的字段才该参与比较。嵌套一个 options 记录也能比较，
/// 但摊平后「改哪个字段会换掉一条连接」在类型上一眼可见，也避免以后给 options
/// 加纯展示字段时意外拆掉连接。
///
/// <see cref="DeviceId"/> 必须参与比较：否则两台只要端点与策略相同的设备会被判等、
/// 复用同一个 <c>IDaq</c>，把「每设备一条会话、串行采集」的模型破坏掉。
///
/// PkiDir 也在这里：证书目录决定客户端身份，同一端点用两份证书去连会建出两条会话，
/// 它本来就是连接身份的一部分，不是环境细节。
/// </summary>
public sealed class OpcUaBasics
{
    public string DeviceId { get; init; } = "";

    public string EndpointUrl { get; init; } = "opc.tcp://localhost:4840";

    public string PkiDir { get; init; } = "";

    public string SecurityPolicy { get; init; } = "None";

    public MessageSecurityMode SecurityMode { get; init; } = MessageSecurityMode.None;

    public bool AcceptUntrustedCertificates { get; init; } = true;

    public TimeSpan SessionTimeout { get; init; } = TimeSpan.FromSeconds(60);

    public TimeSpan OperationTimeout { get; init; } = TimeSpan.FromSeconds(5);

    /// <summary>订阅的发布周期。轮询周期由调度器决定，这里只管推送。</summary>
    public TimeSpan PublishingInterval { get; init; } = TimeSpan.FromSeconds(1);

    /// <summary>把设备/通道/数据目录解析成运行时配置。校验与默认值全部在 options 里。</summary>
    public static OpcUaBasics From(Device device, Channel channel, string? dataDir)
    {
        var options = OpcUaClientOptions.From(device, channel, dataDir);

        return new OpcUaBasics
        {
            DeviceId = device.Id,
            EndpointUrl = options.EndpointUrl,
            PkiDir = options.PkiDir,
            SecurityPolicy = options.SecurityPolicy,
            SecurityMode = options.SecurityMode,
            AcceptUntrustedCertificates = options.AcceptUntrustedCertificates,
            SessionTimeout = options.SessionTimeout,
            OperationTimeout = options.OperationTimeout,
            PublishingInterval = options.PublishingInterval,
        };
    }

    /// <summary>还原协议栈需要的连接参数。除连接身份外不含任何调度器字段。</summary>
    public OpcUaClientOptions ToOptions() => new()
    {
        EndpointUrl = EndpointUrl,
        PkiDir = PkiDir,
        SecurityPolicy = SecurityPolicy,
        SecurityMode = SecurityMode,
        AcceptUntrustedCertificates = AcceptUntrustedCertificates,
        SessionTimeout = SessionTimeout,
        OperationTimeout = OperationTimeout,
        PublishingInterval = PublishingInterval,
    };
}