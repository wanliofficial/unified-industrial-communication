using System.Runtime.CompilerServices;
using System.Text.Json;
using Snet.Model.@enum;
using Snet.Model.@event;

namespace Snet.Model.data;

// 结果模型层次（严格照 Snet）：
//
//   EventArgsAsync
//    ├── BaseModel(Status,Message,Time)
//    │    ├── EventInfoResult
//    │    └── ResultModel(+ResultData)
//    │         ├── EventDataResult
//    │         └── OperateResult(+RunTime)
//    └── EventLanguageResult(Status,Message,Language,Time)  ← 平行分支，不继承 BaseModel
//
// 为什么把 Time 放在 BaseModel 而非 OperateResult：BaseModel 是事件与操作结果共同的根，
// 时间戳是「这次结果产生于何时」的通用语义，不该被操作层独占。

/// <summary>
/// 带状态信息的结果基类。<see cref="Time"/> 默认取构造时刻。
/// </summary>
public class BaseModel : EventArgsAsync
{
    public bool Status { get; set; }
    public string? Message { get; set; }
    public DateTime Time { get; set; } = DateTime.Now;

    public BaseModel() { }

    /// <summary>拷贝构造：保留原时间戳（事件转发时不能把它重置为拷贝时刻）。</summary>
    public BaseModel(BaseModel result)
    {
        Status = result.Status;
        Message = result.Message;
        Time = result.Time;
    }

    public BaseModel(bool status, string? message)
    {
        Status = status;
        Message = message;
    }

    public BaseModel(bool status, string? message, DateTime time)
    {
        Status = status;
        Message = message;
        Time = time;
    }

    public bool GetDetails(out string? message)
    {
        message = Message;
        return Status;
    }

    public bool GetDetails(out BaseModel result)
    {
        result = this;
        return Status;
    }

    public override string ToString() => JsonSerializer.Serialize(this);
}

/// <summary>
/// 带通用数据载荷的结果模型。
/// </summary>
public class ResultModel : BaseModel
{
    public object? ResultData { get; set; }

    public ResultModel() { }

    public ResultModel(ResultModel result) : base(result)
    {
        ResultData = result.ResultData;
    }

    public ResultModel(bool status, string? message, object? resultData = null) : base(status, message)
    {
        ResultData = resultData;
    }

    public ResultModel(bool status, string? message, DateTime time, object? resultData = null) : base(status, message, time)
    {
        ResultData = resultData;
    }

    /// <summary>把载荷当作 T 取回；类型不符返回 default，而不是抛错。</summary>
    public T? GetSource<T>() => ResultData is T t ? t : default;

    public bool GetDetails(out object? resultData)
    {
        resultData = ResultData;
        return Status;
    }

    public bool GetDetails<T>(out T? resultData)
    {
        resultData = ResultData is T t ? t : default;
        return Status;
    }

    public bool GetDetails(out object? resultData, out string? message)
    {
        resultData = ResultData;
        message = Message;
        return Status;
    }

    public bool GetDetails(out string? message, out object? resultData)
    {
        message = Message;
        resultData = ResultData;
        return Status;
    }

    public bool GetDetails<T>(out T? resultData, out string? message)
    {
        resultData = ResultData is T t ? t : default;
        message = Message;
        return Status;
    }

    public bool GetDetails<T>(out string? message, out T? resultData)
    {
        message = Message;
        resultData = ResultData is T t ? t : default;
        return Status;
    }
}

/// <summary>
/// 统一操作结果。工厂默认 <see cref="RunTime"/> = 8ms，是 Snet 的既定占位值，
/// 不是真实耗时——真实计时由 CoreUnify.BegOperate/EndOperate 填充。
/// </summary>
public class OperateResult : ResultModel
{
    public int RunTime { get; set; }

    public OperateResult() { }

    public OperateResult(OperateResult result) : base(result)
    {
        RunTime = result.RunTime;
    }

    public OperateResult(OperateResult result, int runTime) : this(result)
    {
        RunTime = runTime;
    }

    public OperateResult(bool status, string? message, int runTime, object? resultData = null)
        : base(status, message, resultData)
    {
        RunTime = runTime;
    }

    public static OperateResult CreateSuccessResult(string msg, int? runTime = null)
        => new(true, msg, runTime ?? 8);

    public static OperateResult CreateSuccessResult<T>(string msg, T data, int? runTime = null)
        => new(true, msg, runTime ?? 8, data);

    public static OperateResult CreateFailureResult(string msg, int? runTime = null)
        => new(false, msg, runTime ?? 8);
}

/// <summary>信息/状态事件结果。</summary>
public class EventInfoResult : BaseModel
{
    public EventInfoResult() { }
    public EventInfoResult(bool status, string message) : base(status, message) { }
    public EventInfoResult(EventInfoResult result) : base(result) { }

    public static EventInfoResult CreateSuccessResult(string msg) => new(true, msg);
    public static EventInfoResult CreateFailureResult(string msg) => new(false, msg);
}

/// <summary>数据采集事件结果。</summary>
public class EventDataResult : ResultModel
{
    public EventDataResult() { }
    public EventDataResult(bool status, string message, object? resultData = null) : base(status, message, resultData) { }
    public EventDataResult(EventDataResult result) : base(result) { }

    public static EventDataResult CreateSuccessResult(string msg) => new(true, msg);
    public static EventDataResult CreateSuccessResult<T>(string msg, T data) => new(true, msg, data);
    public static EventDataResult CreateFailureResult(string msg) => new(false, msg);

    public bool GetDetails(out EventDataResult result)
    {
        result = this;
        return Status;
    }
}

/// <summary>
/// 语言变更事件结果。**不继承** BaseModel（Snet 的平行分支），自带 Status/Message/Language/Time。
/// </summary>
public class EventLanguageResult : EventArgsAsync
{
    public bool Status { get; set; }
    public string? Message { get; set; }
    public LanguageType? Language { get; set; }
    public DateTime Time { get; set; } = DateTime.Now;

    public EventLanguageResult() { }

    public static EventLanguageResult CreateSuccessResult(string msg) => new() { Status = true, Message = msg };
    public static EventLanguageResult CreateSuccessResult(string msg, LanguageType? language)
        => new() { Status = true, Message = msg, Language = language };
    public static EventLanguageResult CreateFailureResult(string msg) => new() { Status = false, Message = msg };
    public static EventLanguageResult CreateFailureResult(string msg, LanguageType? language)
        => new() { Status = false, Message = msg, Language = language };

    public bool GetDetails(out string? message)
    {
        message = Message;
        return Status;
    }

    public bool GetDetails(out LanguageType? language)
    {
        language = Language;
        return Status;
    }

    public bool GetDetails(out string? message, out LanguageType? language)
    {
        message = Message;
        language = Language;
        return Status;
    }

    public bool GetDetails(out EventLanguageResult result)
    {
        result = this;
        return Status;
    }
}

/// <summary>
/// 捕获调用点的异常。用 [CallerFilePath]/[CallerMemberName]/[CallerLineNumber]
/// 把「哪一行抛的」写进消息，省去跨层排查时翻栈。
/// </summary>
public class CustomException : Exception
{
    public CustomException() { }
    public CustomException(string message) : base(message) { }

    public static CustomException Create(
        string? msg,
        [CallerFilePath] string file = "",
        [CallerMemberName] string member = "",
        [CallerLineNumber] int line = 0)
        => new($"file {Path.GetFileName(file)} the {member} method {line} line exception: {msg}");

    public static CustomException CreateAsync(
        Task task,
        [CallerFilePath] string file = "",
        [CallerMemberName] string member = "",
        [CallerLineNumber] int line = 0)
        => Create(task.Exception?.Message, file, member, line);
}