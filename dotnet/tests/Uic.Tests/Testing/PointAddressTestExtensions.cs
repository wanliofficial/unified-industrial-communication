using Uic.Domain;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// 测试辅助：把点位的 <c>addressName</c> 文本解析回驱动层结构化地址，
/// 便于断言 area/offset/bit 等协议字段——这些字段已不再直接挂在配置模型上。
/// </summary>
internal static class PointAddressTestExtensions
{
    public static PointAddress Addr(this Point point) => AddressText.Parse(point.AddressName);
}
