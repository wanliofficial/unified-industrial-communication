using Snet.Model.@interface;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.EipCip;

/// <summary>
/// 欧姆龙 CIP（NJ/NX）协议工厂。与 <see cref="EipCipFactory"/> 共用 <see cref="EipCipDaq"/>，
/// 只在构造 <see cref="EipCipBasics"/> 时传入 <c>omron-cip</c> 协议名：单例键随之分家
/// （欧姆龙与 Rockwell 设备不共用会话），并启用欧姆龙画像（字节上限 1000/1444、UDT 拒绝、
/// <c>dialect</c> 缺省为 <c>omron</c>）。帧层与 Rockwell 完全一致——这正是「同帧换标签模式」
/// 的 A 档缺口该有的成本。
/// </summary>
public sealed class OmronCipFactory : IDaqFactory
{
    public string Protocol => OmronCipConstants.ProtocolName;

    public IDaq Create(Device device, Channel channel)
        => EipCipDaq.InstanceAsync(EipCipBasics.From(device, channel, OmronCipConstants.ProtocolName))
            .GetAwaiter().GetResult();
}
