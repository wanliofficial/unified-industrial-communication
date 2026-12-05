using System.Diagnostics;

namespace Snet.Core.management;

/// <summary>
/// 日志门面（子项目 0 桩）。
///
/// 真正的 Snet 用 Serilog 落盘/落控制台，并支持按实例配置与外部回调；
/// 本阶段只保证「调用点存在且不会因日志而失败」——日志是横切能力，绝不该成为
/// 新代码的依赖门槛或异常源。后续日志子项目会把这个门面接到 Serilog 上。
/// </summary>
public static class LogManager
{
    public static void Debug(string message) => System.Diagnostics.Debug.WriteLine(message);

    public static void Trace(string message) => System.Diagnostics.Trace.WriteLine(message);

    public static void Info(string message) => System.Diagnostics.Trace.WriteLine($"[INFO] {message}");

    public static void Warning(string message) => System.Diagnostics.Trace.WriteLine($"[WARN] {message}");

    public static void Error(string message) => System.Diagnostics.Trace.WriteLine($"[ERROR] {message}");

    public static void Fatal(string message) => System.Diagnostics.Trace.WriteLine($"[FATAL] {message}");
}