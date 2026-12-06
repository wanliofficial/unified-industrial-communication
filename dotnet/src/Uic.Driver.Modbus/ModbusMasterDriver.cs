using Uic.Codec.Modbus;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Modbus;

public enum ModbusLink
{
    Tcp,
    Rtu,
    Ascii,
}

/// <summary>
/// Modbus 主站驱动。三种链路共用同一份 PDU 编解码，只在分帧层不同——
/// 这样异常码分类、部分失败保留好样本、批量写逐项结果等语义不会分叉。
/// </summary>
public sealed class ModbusMasterDriver : IDriver
{
    private readonly Func<OpenContext, IModbusFraming> _framingFactory;

    private ModbusMasterDriver(DriverMeta meta, Func<OpenContext, IModbusFraming> framingFactory)
    {
        Meta = meta;
        _framingFactory = framingFactory;
    }

    public DriverMeta Meta { get; }

    public static ModbusMasterDriver Tcp() => new(
        new DriverMeta
        {
            Id = "modbus-tcp",
            Name = "Modbus TCP",
            Version = "1.0.0",
            Roles = new[] { DriverRole.Master },
            Transports = new[] { "tcp" },
            AddressKinds = new[] { AddressKind.Register, AddressKind.File },
            Capabilities = new Capabilities(
                Read: CapState.Supported,
                Write: CapState.Supported,
                MultiRead: CapState.Supported,
                BitAccess: CapState.Supported),
            Description = "Modbus TCP 主站：FC1/2/3/4/5/6/15/16/20/21，位访问、文件记录与四种字序。",
            ConfigFields = new[]
            {
                new ConfigField("transport.host", "主机", "string", Required: true,
                    Placeholder: "192.168.1.10", Scope: "channel"),
                new ConfigField("transport.port", "端口", "int", Required: true, Default: 502, Scope: "channel"),
            },
        },
        ctx => new TcpFraming(ctx.Channel, ctx.Device.UnitId));

    public static ModbusMasterDriver Rtu() => new(
        new DriverMeta
        {
            Id = "modbus-rtu",
            Name = "Modbus RTU",
            Version = "1.0.0",
            Roles = new[] { DriverRole.Master },
            Transports = new[] { "serial" },
            AddressKinds = new[] { AddressKind.Register, AddressKind.File },
            Capabilities = new Capabilities(
                Read: CapState.Supported,
                Write: CapState.Supported,
                MultiRead: CapState.Supported,
                BitAccess: CapState.Supported),
            Description = "Modbus RTU 主站：CRC 校验、多设备共享同一串口、半双工事务串行、文件记录读写。",
            ConfigFields = new[]
            {
                new ConfigField("transport.port", "串口", "string", Required: true,
                    Placeholder: "/dev/ttyUSB0", Scope: "channel"),
                new ConfigField("transport.baud", "波特率", "int", Default: 9600, Scope: "channel"),
            },
        },
        ctx => new RtuFraming(ctx.Channel, ctx.Device.UnitId));

    public static ModbusMasterDriver Ascii() => new(
        new DriverMeta
        {
            Id = "modbus-ascii",
            Name = "Modbus ASCII",
            Version = "1.0.0",
            Roles = new[] { DriverRole.Master },
            Transports = new[] { "serial" },
            AddressKinds = new[] { AddressKind.Register, AddressKind.File },
            Capabilities = new Capabilities(
                Read: CapState.Supported,
                Write: CapState.Supported,
                MultiRead: CapState.Supported,
                BitAccess: CapState.Supported),
            Description = "Modbus ASCII 主站：LRC 校验、冒号/CRLF 边界、可读报文、文件记录读写。",
            ConfigFields = new[]
            {
                new ConfigField("transport.port", "串口", "string", Required: true, Scope: "channel"),
                new ConfigField("transport.baud", "波特率", "int", Default: 9600, Scope: "channel"),
            },
        },
        ctx => new AsciiFraming(ctx.Channel, ctx.Device.UnitId));

    public IConn Open(OpenContext context) => new ModbusConn(context, _framingFactory(context));

    private sealed class ModbusConn : IConn
    {
        private readonly OpenContext _ctx;
        private readonly IModbusFraming _framing;
        private readonly ModbusCodec _codec;
        private bool _disposed;

        public ModbusConn(OpenContext ctx, IModbusFraming framing)
        {
            _ctx = ctx;
            _framing = framing;
            _codec = new ModbusCodec(ctx.Device.Id);
        }

        public async Task ProbeAsync(CancellationToken ct)
        {
            // 探活读一个保持寄存器：读成功即链路与会话都可用。
            var point = new PointRef(
                "_probe",
                Address.Register("holding", 0, 1),
                DataType.UInt16,
                _ctx.Device.ByteOrder,
                1);

            var pdu = _codec.EncodeRead(new[] { point });
            var response = await _framing.RoundTripAsync(pdu, ct).ConfigureAwait(false);
            var samples = _codec.DecodeRead(new[] { point }, response);

            if (samples.Count != 1 || samples[0].Quality != Quality.Good)
                throw DriverException.ProtocolError(_ctx.Channel.Protocol, "probe",
                    "probe read returned no good sample");
        }

        public async Task<IReadOnlyList<RawSample>> ReadAsync(IReadOnlyList<ReadSpan> spans, CancellationToken ct)
        {
            var all = new List<RawSample>();

            foreach (var span in spans)
            {
                try
                {
                    var pdu = _codec.EncodeRead(span.Points);
                    var response = await _framing.RoundTripAsync(pdu, ct).ConfigureAwait(false);
                    all.AddRange(_codec.DecodeRead(span.Points, response));
                }
                catch (OperationCanceledException) when (ct.IsCancellationRequested)
                {
                    throw;
                }
                catch (DriverException ex)
                {
                    // 单个窗口失败不拖垮整轮：其余窗口照常返回。
                    all.AddRange(span.Points.Select(p =>
                        new RawSample(p.Id, null, QualityMap.From(ex.Kind), null, ex.Message)));
                }
                catch (Exception ex)
                {
                    all.AddRange(span.Points.Select(p =>
                        new RawSample(p.Id, null, Quality.Bad, null, ex.Message)));
                }
            }

            return all;
        }

        public async Task<IReadOnlyList<WriteResult>> WriteAsync(IReadOnlyList<WriteCommand> commands, CancellationToken ct)
        {
            var results = new List<WriteResult>(commands.Count);

            foreach (var cmd in commands)
            {
                try
                {
                    var pdu = _codec.EncodeWrite(cmd);
                    var response = await _framing.RoundTripAsync(pdu, ct).ConfigureAwait(false);
                    results.Add(_codec.DecodeWrite(cmd, response));
                }
                catch (OperationCanceledException) when (ct.IsCancellationRequested)
                {
                    throw;
                }
                catch (DriverException ex)
                {
                    results.Add(new WriteResult(cmd.Point.Id, false, QualityMap.From(ex.Kind),
                        DateTimeOffset.UtcNow, ex.Message));
                }
                catch (Exception ex)
                {
                    results.Add(new WriteResult(cmd.Point.Id, false, Quality.Bad,
                        DateTimeOffset.UtcNow, ex.Message));
                }
            }

            return results;
        }

        public async ValueTask DisposeAsync()
        {
            if (_disposed) return;
            _disposed = true;
            await _framing.DisposeAsync().ConfigureAwait(false);
        }
    }
}
