using Snet.Model.@interface;
using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Mitsubishi;

/// <summary>
/// 三菱 MC 3E 协议工厂：把「设备 + 通道」翻成 <see cref="MitsubishiBasics"/>，再经
/// <c>MitsubishiDaq.InstanceAsync</c> 的单例池取实例。
///
/// 走单例池而不是每次 <c>new</c>：TCP 会话必须跨轮采集存活，断线重连由实例内的
/// <c>EnsureSession</c> 负责；每次采集都新建等于每轮重连一次。
///
/// 方言是三维的：厂商表 × 线上编码 × 帧代际。三菱/基恩士 × 二进制/ASCII 是 3E 的
/// 四种组合，松下只有二进制 3E，`mitsubishi-a1e` 与 `mitsubishi-a1e-ascii` 是 A 兼容 1E
/// （二进制 + ASCII），`mitsubishi-1c` 与 `inovance-computer-link` 是计算机链接 1C
/// （串行、同一套帧体、两张软元件表）——共九个协议名、九个工厂实例。
/// 注册表按协议名分发，具体方言由 <see cref="MitsubishiBasics.From"/> 从通道协议名
/// 解析——工厂不替通道猜厂商或编码。
///
/// 帧代际必须进工厂而不是靠编码推断：1E 与 1C 的编码也都是二进制，只按「厂商 + 编码」
/// 反查会把它们错认成 `mitsubishi-mc-3e`，注册表里几个协议名就会指向同一个工厂。
/// </summary>
public sealed class MitsubishiFactory : IDaqFactory
{
    private readonly McProfile _profile;
    private readonly McEncoding _encoding;
    private readonly McFrameKind _frame;

    public MitsubishiFactory() : this(McProfiles.Melsec, McEncoding.Binary) { }

    public MitsubishiFactory(McEncoding encoding) : this(McProfiles.Melsec, encoding) { }

    public MitsubishiFactory(McProfile profile, McEncoding encoding)
        : this(profile, encoding, McFrameKind.Qna3E) { }

    public MitsubishiFactory(McProfile profile, McEncoding encoding, McFrameKind frame)
    {
        _profile = profile;
        _encoding = encoding;
        _frame = frame;
    }

    public string Protocol => McProtocols.ToProtocol(new McDialect(_profile, _encoding, _frame));

    public IDaq Create(Device device, Channel channel)
        => MitsubishiDaq.InstanceAsync(MitsubishiBasics.From(device, channel)).GetAwaiter().GetResult();
}
