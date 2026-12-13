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
/// 厂商与编码各是一维：三菱/基恩士 × 二进制/ASCII，松下只有二进制。每一组合是
/// 一个协议名、一个工厂实例；注册表按协议名分发，具体方言由
/// <see cref="MitsubishiBasics.From"/> 从通道协议名解析——工厂不替通道猜厂商或编码。
/// </summary>
public sealed class MitsubishiFactory : IDaqFactory
{
    private readonly McProfile _profile;
    private readonly McEncoding _encoding;

    public MitsubishiFactory() : this(McProfiles.Melsec, McEncoding.Binary) { }

    public MitsubishiFactory(McEncoding encoding) : this(McProfiles.Melsec, encoding) { }

    public MitsubishiFactory(McProfile profile, McEncoding encoding)
    {
        _profile = profile;
        _encoding = encoding;
    }

    public string Protocol => McProtocols.ToProtocol(_profile, _encoding);

    public IDaq Create(Device device, Channel channel)
        => MitsubishiDaq.InstanceAsync(MitsubishiBasics.From(device, channel)).GetAwaiter().GetResult();
}
