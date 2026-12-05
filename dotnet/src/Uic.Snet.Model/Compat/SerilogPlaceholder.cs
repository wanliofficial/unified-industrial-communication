// Serilog 占位类型。
//
// ILog 的签名里出现了 Serilog.Events.LogEventLevel。子项目 0 不引 Serilog，
// 这里提供同形枚举，保证 ILog 签名「一模一样」；等「日志」子项目真正引用 Serilog 时，
// 定义 SERILOG 并删除本文件即可（届时该类型来自官方包）。
#if !SERILOG
namespace Serilog.Events;

public enum LogEventLevel
{
    Verbose = 0,
    Debug = 1,
    Information = 2,
    Warning = 3,
    Error = 4,
    Fatal = 5,
}
#endif