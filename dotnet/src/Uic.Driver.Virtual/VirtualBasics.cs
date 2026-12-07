using Uic.Domain;

namespace Uic.Driver.Virtual;

public enum Waveform
{
    Sine,
    Ramp,
    Random,
    Const,
}

public enum InjectedFault
{
    None,
    Drop,
    Timeout,
    Bad,
    Address,
    Disconnect,
}

/// <summary>
/// 虚拟设备的运行时配置：从设备 label 解析、装进一个可深比较的值对象，
/// 交给 <c>CoreUnify.InstanceAsync</c> 作单例键。
///
/// 为什么带 <see cref="DeviceId"/>：单例池按「配置值相等」复用实例。两台设备只要
/// 波形/故障参数恰好相同，深比较就会判等、拿到同一个 <c>IDaq</c>，把「每设备一条会话、
/// 串行采集」的模型破坏成「两台设备抢一条会话」。带上设备标识，这种情况就不可能发生。
/// </summary>
public sealed class VirtualBasics
{
    public string DeviceId { get; init; } = "";
    public Waveform Mode { get; init; } = Waveform.Sine;
    public InjectedFault Fault { get; init; } = InjectedFault.None;
    public int FaultAt { get; init; }
    public double PeriodSeconds { get; init; } = 60;
    public double Amplitude { get; init; } = 100;
    public double Baseline { get; init; } = 50;

    public static VirtualBasics From(Device device) => new()
    {
        DeviceId = device.Id,
        Mode = ParseMode(device),
        Fault = ParseFault(device),
        FaultAt = ParseInt(device, "faultAt", 0),
        PeriodSeconds = ParseDouble(device, "periodSeconds", 60),
        Amplitude = ParseDouble(device, "amplitude", 100),
        Baseline = ParseDouble(device, "baseline", 50),
    };

    // 设备参数以 label 形式承载（与旧驱动 SDK 的 configFields.scope=device 对应）。
    private static Waveform ParseMode(Device d) => (d.Label("mode") ?? "sine").ToLowerInvariant() switch
    {
        "ramp" => Waveform.Ramp,
        "random" => Waveform.Random,
        "const" => Waveform.Const,
        _ => Waveform.Sine,
    };

    private static InjectedFault ParseFault(Device d) => (d.Label("fault") ?? "none").ToLowerInvariant() switch
    {
        "drop" => InjectedFault.Drop,
        "timeout" => InjectedFault.Timeout,
        "bad" => InjectedFault.Bad,
        "address" => InjectedFault.Address,
        "disconnect" => InjectedFault.Disconnect,
        _ => InjectedFault.None,
    };

    private static int ParseInt(Device d, string key, int fallback)
        => int.TryParse(d.Label(key), System.Globalization.NumberStyles.Integer,
            System.Globalization.CultureInfo.InvariantCulture, out var v) ? v : fallback;

    private static double ParseDouble(Device d, string key, double fallback)
        => double.TryParse(d.Label(key), System.Globalization.NumberStyles.Float,
            System.Globalization.CultureInfo.InvariantCulture, out var v) ? v : fallback;
}