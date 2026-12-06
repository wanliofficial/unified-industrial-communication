using Uic.Domain;

namespace Uic.Driver;

/// <summary>
/// 把旧契约 <see cref="IConn"/> 包成 <see cref="IDeviceSession"/>。
///
/// 1a 过渡期的桥：<see cref="Uic.Engine.DeviceActor"/> 已改口只认 <see cref="IDeviceSession"/>，
/// 而除 Virtual 外的驱动仍按旧 <c>IDriver</c> 生产 <see cref="IConn"/>。两者方法签名一一对应，
/// 这层转发让旧驱动零改动即可接入新 actor；1b 逐驱动迁移、1c 删旧契约时它一并消失。
///
/// 它不是简单 alias：专门保留一层，是为了让「哪些驱动还没迁」在类型上可见，
/// 避免把旧 <c>IConn</c> 直接当 <see cref="IDeviceSession"/> 混进新路径。
/// </summary>
public sealed class DriverSession : IDeviceSession
{
    private readonly IConn _conn;

    public DriverSession(IConn conn) => _conn = conn ?? throw new ArgumentNullException(nameof(conn));

    public Task ProbeAsync(CancellationToken ct) => _conn.ProbeAsync(ct);

    public Task<IReadOnlyList<RawSample>> ReadAsync(IReadOnlyList<ReadSpan> spans, CancellationToken ct)
        => _conn.ReadAsync(spans, ct);

    public Task<IReadOnlyList<WriteResult>> WriteAsync(IReadOnlyList<WriteCommand> commands, CancellationToken ct)
        => _conn.WriteAsync(commands, ct);

    public ValueTask DisposeAsync() => _conn.DisposeAsync();
}