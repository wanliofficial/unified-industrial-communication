using Serilog.Events;

namespace Snet.Model.data;

/// <summary>
/// 日志行为配置（每个实例一份）。
///
/// 为什么字段这么多却都是「可空/带默认」：日志是横切关注点，默认值必须能让
/// 「什么都不配」也正常工作——开文件、开控制台、写 logs 目录、留 30 天。
/// 调用方只有在需要偏离默认时才动它，避免每个驱动都重复一遍样板配置。
/// </summary>
public class LogModel
{
    /// <summary>总开关：false 时所有输出（含控制台）都关闭。</summary>
    public bool Out { get; set; } = true;

    /// <summary>控制台输出开关。null 表示沿用全局默认（不覆盖）。</summary>
    public bool? ConsoleOut { get; set; } = null;

    /// <summary>日志文件子目录名。</summary>
    public string FolderName { get; set; } = "logs";

    /// <summary>低级别详细日志的回退目录名。</summary>
    public string GrassrootsDefaultFolderName { get; set; } = "details";

    /// <summary>日志文件扩展名。</summary>
    public string FileSuffix { get; set; } = ".log";

    /// <summary>日志根目录。默认随程序所在目录走，便于随应用一起打包/清理。</summary>
    public string FileLocation { get; set; } = AppContext.BaseDirectory;

    /// <summary>时间戳格式（含微秒，便于高吞吐场景排序）。</summary>
    public string InfoTimeFormat { get; set; } = "yyyy-MM-dd HH:mm:ss.ffffff";

    /// <summary>日志保留天数。</summary>
    public int HistoryTime { get; set; } = 30;

    /// <summary>每条日志的同步通知回调（如入库）。null 表示不转发。</summary>
    public Action<object, LogEventLevel, string?, Exception?>? Notice { get; set; } = null;

    /// <summary>每条日志的异步通知回调。与同步回调互斥使用。</summary>
    public Func<object, LogEventLevel, string?, Exception?, Task>? NoticeAsync { get; set; } = null;

    public LogModel() { }
}