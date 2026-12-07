using Microsoft.AspNetCore.Builder;
using Microsoft.AspNetCore.Http;
using Uic.Driver;
using Uic.Northbound.Security;

namespace Uic.Northbound;

/// <summary>
/// 已注册的协议。Snet 的 <c>IDaq</c> 抽象没有能力四态、配置字段、SDK 版本这些
/// 扩展元数据——它们属于旧的 <c>IDriver</c> 契约，已在 1c 删除。端点因此退化为
/// 「网关能连哪些协议」，接入方需要的参数口径以协议文档为准，不再由驱动自述。
/// </summary>
public static partial class RestApi
{
    private static void MapDrivers(WebApplication app, NorthboundContext ctx)
    {
        app.MapGet("/api/v1/drivers", () =>
        {
            var items = ctx.Engine.Daqs.Protocols
                .Select(protocol => new DriverDto(protocol, protocol))
                .ToArray();
            return Results.Json(new DriversDto(items), ApiJson.Options);
        }).RequirePermission(Permissions.SystemRead);
    }
}

/// <summary>协议列表。数量很小，不分页。</summary>
public sealed record DriversDto(IReadOnlyList<DriverDto> Items);

public sealed record DriverDto(string Id, string Name);