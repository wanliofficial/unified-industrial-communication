using Snet.Model.@enum;
using Snet.Model.data;

namespace Snet.Core.handler;

/// <summary>
/// 地址处理管道：把驱动读回的原始值（通常是字符串）落成带质量的 <see cref="AddressValue"/>。
///
/// 本阶段只实现前两段：
///   1. 空值检查 —— null/空白直接标 <see cref="QualityType.Exception"/>；
///   2. DataTypeConvert —— 按 AddressDetails 声明的类型解析（数组走 JSON）。
/// 后两段（反射 Parse / MQ Produce）留待订阅与扩展子项目实现，此处按「成功」直通。
///
/// 为什么空值单独标 Exception 而不是当普通坏值：空值意味着「这次根本没读到」，
/// 与「读到了但解析不了」（DataTypeError）、「读到了但值不合规」（ParseError）
/// 是三种不同的运维信息，混在一起会让现场排查失去方向。
/// </summary>
public static class AddressHandler
{
    /// <summary>
    /// 对单个地址执行处理管道。返回的 AddressValue 已带上原 AddressDetails 的配置。
    /// </summary>
    public static AddressValue? ExecuteDispose(this AddressDetails addressDetails, object? value, string? message)
    {
        if (addressDetails is null) return null;

        var text = value?.ToString();
        if (string.IsNullOrWhiteSpace(text))
            return new AddressValue(QualityType.Exception, null, value, message).SET(addressDetails);

        object? converted;
        try
        {
            converted = ByteConverter.ConvertString(text, addressDetails.AddressDataType);
        }
        catch (Exception ex)
        {
            return new AddressValue(QualityType.DataTypeError, null, value, $"{message} 数据类型转换失败:{ex.Message}")
                .SET(addressDetails);
        }

        // Parse（反射）与 Produce（MQ）后两段留桩：直接以 Normal 返回。
        return new AddressValue(QualityType.Normal, converted, value, message).SET(addressDetails);
    }

    /// <summary>字符串特化入口：语义同 <see cref="ExecuteDispose"/>，便于调用方免装箱。</summary>
    public static AddressValue? ExecuteSpecialDispose(this AddressDetails addressDetails, string? value, string? message)
        => addressDetails.ExecuteDispose(value, message);

    /// <summary>关闭所有虚拟地址实例。子项目 0 无状态，直接返回。</summary>
    public static void Shutdown()
    {
    }

    /// <summary>异步关闭。子项目 0 无状态，直接完成。</summary>
    public static Task ShutdownAsync() => Task.CompletedTask;
}