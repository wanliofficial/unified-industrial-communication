using System.Text.Json.Serialization;

namespace Snet.Model.@event;

/// <summary>
/// 所有异步事件参数的根类。
///
/// 取消令牌只用于「这次分发还该不该继续」，不参与序列化（它是运行时概念，
/// 写进 JSON 既无意义也会在反序列化侧失败）。
/// </summary>
public class EventArgsAsync
{
    /// <summary>安静的空实例，等价于 <see cref="System.EventArgs.Empty"/>。</summary>
    public static EventArgsAsync Empty { get; } = new();

    public EventArgsAsync() { }

    public EventArgsAsync(CancellationToken cancellationToken) => CancellationToken = cancellationToken;

    /// <summary>协作取消信号。序列化时忽略。</summary>
    [JsonIgnore]
    public CancellationToken CancellationToken { get; init; }

    /// <summary>
    /// 令牌不可取消时复用 <see cref="Empty"/>，避免为「无事发生」的常见路径
    /// 每次分配一个对象；可取消时才新建。
    /// </summary>
    public static EventArgsAsync CreateOrDefault(CancellationToken token = default)
        => token.CanBeCanceled ? new EventArgsAsync(token) : Empty;
}

/// <summary>
/// 标准 <see cref="EventHandler{TEventArgs}"/> 的异步版本。
///
/// <c>in TEvent</c>（逆变）允许把「处理基类事件」的委托当作「处理派生事件」用，
/// 与 BCL 的 EventHandler 保持一致。
/// </summary>
public delegate Task EventHandlerAsync<in TEvent>(object? sender, TEvent e)
    where TEvent : EventArgsAsync;

/// <summary>
/// 线程安全的异步事件包装器（值类型）。
///
/// 为什么用不可变快照 + CAS：读路径（InvokeAsync）不加锁，写路径（增删）用
/// CAS 发布新的委托链，多个生产者也不会互相覆盖。调用开始只捕获一次快照，
/// 本次分发中途的增删留给下一次——这是「一次触发看一个稳定视图」的语义。
///
/// 值类型带来的已知代价（文档明确）：复制包装器会复制同一快照引用，
/// 在某副本上增删不会回流到其它副本；<see cref="Takeover(in EventingWrapperAsync{TEvent})"/>
/// 只应在初始化阶段、无并发时调用。
/// </summary>
public struct EventingWrapperAsync<TEvent> where TEvent : EventArgsAsync
{
    private EventHandlerAsync<TEvent>? _handlers;
    private string _context;
    private Func<Exception, string, CancellationToken, Task>? _onException;

    public EventingWrapperAsync(string context, Func<Exception, string, CancellationToken, Task>? onException)
    {
        _handlers = null;
        _context = context;
        _onException = onException;
    }

    /// <summary>没有订阅者。</summary>
    public bool IsEmpty => Volatile.Read(ref _handlers) is null;

    /// <summary>订阅一个处理程序；null 为无操作。</summary>
    public void AddHandler(EventHandlerAsync<TEvent>? handler)
    {
        if (handler is null) return;
        var current = Volatile.Read(ref _handlers);
        while (true)
        {
            var next = (EventHandlerAsync<TEvent>?)Delegate.Combine(current, handler);
            var prior = Interlocked.CompareExchange(ref _handlers, next, current);
            if (ReferenceEquals(prior, current)) return; // 提交成功
            current = prior;                            // 有并发写，重试
        }
    }

    /// <summary>取消订阅；null 或未订阅均为无操作。</summary>
    public void RemoveHandler(EventHandlerAsync<TEvent>? handler)
    {
        if (handler is null) return;
        var current = Volatile.Read(ref _handlers);
        while (true)
        {
            var next = (EventHandlerAsync<TEvent>?)Delegate.Remove(current, handler);
            var prior = Interlocked.CompareExchange(ref _handlers, next, current);
            if (ReferenceEquals(prior, current)) return;
            current = prior;
        }
    }

    /// <summary>
    /// 按注册顺序逐个 await 触发。
    ///
    /// 取消异常静默（订阅者正常退出，不该污染其余订阅者）；其它异常交给
    /// onException；若回调缺失或回调自身抛错则向外传播（此时后续 handler 可能不执行）。
    /// </summary>
    public async Task InvokeAsync(object? sender, TEvent e)
    {
        var snapshot = Volatile.Read(ref _handlers);
        if (snapshot is null) return;

        foreach (var d in snapshot.GetInvocationList())
        {
            var handler = (EventHandlerAsync<TEvent>)d;
            try
            {
                await handler(sender, e).ConfigureAwait(false);
            }
            catch (OperationCanceledException)
            {
                // 订阅者主动退出：静默，继续后续 handler。
            }
            catch (Exception ex)
            {
                if (_onException is null) throw;
                await _onException(ex, _context, e.CancellationToken).ConfigureAwait(false);
            }
        }
    }

    /// <summary>
    /// 从另一个包装器接管当时快照与上下文。仅用于初始化、无并发阶段。
    /// </summary>
    public void Takeover(in EventingWrapperAsync<TEvent> source)
    {
        _handlers = source._handlers;
        _context = source._context;
        _onException = source._onException;
    }
}