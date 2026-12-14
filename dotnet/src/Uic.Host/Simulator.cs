using System.Buffers.Binary;
using System.Diagnostics;
using System.Net;
using Microsoft.Extensions.Logging;
using Uic.Codec.Bacnet;
using Uic.Codec.Fins;
using Uic.Codec.Iec104;
using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Sim.Bacnet;
using Uic.Sim.Fins;
using Uic.Sim.Iec104;
using Uic.Sim.Mitsubishi;
using Uic.Sim.Modbus;
using Uic.Sim.S7;
using Uic.Sim.Ads;

namespace Uic.Host;

/// <summary>
/// 内置模拟现场：Modbus TCP 从站 + S7 从站 + BACnet/IP 从站 + MC 3E 从站 +
/// FINS（TCP/UDP）从站 + ADS/AMS 从站 + IEC 60870-5-104 从站 + 数据泵。
///
/// 它的价值在于「一条命令就能看到完整链路」——主站连的是真实网络、走的是真实
/// 协议帧、经真实编解码，只是对端换成了同进程的内存模型。比任何 mock 都更接近现场。
///
/// 七种从站同时起：Modbus、S7、BACnet、MC 3E、FINS、ADS 与 IEC 104 的地址模型互不相同
/// （寄存器序号 / 字节偏移 / 对象+属性 / 软元件 / 内存区+字位 / 符号 / IOA），合成一个模型
/// 只会让各边的点位互相迁就。分开七套内存更诚实。
///
/// FINS 一个模型同时服务 TCP 与 UDP：两种传输在 FINS 里只差最外层封装，内存区语义
/// 完全一致；分成两套反而会让「同一份示例配置走两条链路」读到不同的值。
/// IEC 104 同样一模型一端口：APDU 直接承载于 TCP，与前面那些「分帧+握手」的协议不是一类，
/// 但它的价值同样是「一条命令看到完整闭环」——示例配置一条通道指向它，开箱即可读到。
/// </summary>
public sealed class Simulator : IAsyncDisposable
{
    private readonly ModbusSlaveModel _model;
    private readonly S7SlaveModel _s7Model;
    private readonly BacnetSlaveModel _bacnetModel;
    private readonly McSlaveModel _mcModel;
    private readonly FinsSlaveModel _finsModel;
    private readonly AdsSlaveModel _adsModel;
    private readonly Iec104SlaveModel _iec104Model;
    private readonly object _gate = new();
    private readonly ModbusTcpSlaveServer _server;
    private readonly S7TcpSlaveServer _s7Server;
    private readonly BacnetUdpSlaveServer _bacnetServer;
    private readonly McTcpSlaveServer _mcServer;
    private readonly McTcpSlaveServer _mcAsciiServer;
    private readonly FinsSlaveServer _finsServer;
    private readonly AdsSlaveServer _adsServer;
    private readonly Iec104SlaveServer _iec104Server;
    private readonly CancellationTokenSource _cts = new();
    private readonly ILogger _log;
    private readonly TimeSpan _period;
    private Task? _pump;
    private long _counter;
    private int _disposed;

    public Simulator(
        int port, int s7Port, int bacnetPort, int mcPort, int finsPort, ILogger log,
        TimeSpan? period = null, int adsPort = 0, int iec104Port = 0, int mcAsciiPort = 0)
    {
        _log = log;
        _period = period ?? TimeSpan.FromSeconds(1);
        _model = new ModbusSlaveModel();
        _s7Model = new S7SlaveModel();
        _bacnetModel = new BacnetSlaveModel();
        _mcModel = new McSlaveModel();
        _finsModel = new FinsSlaveModel();
        _adsModel = new AdsSlaveModel();
        _iec104Model = new Iec104SlaveModel();

        Seed();
        SeedS7();
        SeedBacnet();
        SeedMc();
        SeedFins();
        SeedAds();
        SeedIec104();

        _server = new ModbusTcpSlaveServer(IPAddress.Loopback, port, _model, _gate);
        _s7Server = new S7TcpSlaveServer(IPAddress.Loopback, s7Port, _s7Model);
        _bacnetServer = BacnetUdpSlaveServer.Start(_bacnetModel, bacnetPort);
        _mcServer = new McTcpSlaveServer(IPAddress.Loopback, mcPort, _mcModel, McEncoding.Binary);
        // 同一份软元件内存、另一条监听口：ASCII 与二进制看到的是同一台 CPU 的同一个区。
        _mcAsciiServer = new McTcpSlaveServer(IPAddress.Loopback, mcAsciiPort, _mcModel, McEncoding.Ascii);
        _finsServer = FinsSlaveServer.Start(finsPort, _finsModel);
        _adsServer = new AdsSlaveServer(IPAddress.Loopback, adsPort, _adsModel);
        _iec104Server = Iec104SlaveServer.Start(iec104Port, _iec104Model);
        Port = port;
        S7Port = s7Port;
        BacnetPort = _bacnetServer.Port;
        FinsPort = _finsServer.Port;
        AdsPort = adsPort;
        Iec104Port = _iec104Server.Port;
    }

    public int Port { get; }
    public int S7Port { get; }
    public int BacnetPort { get; }

    /// <summary>
    /// FINS 从站的实际监听端口。TCP 与 UDP 共用同一个端口号（两个独立协议号，
    /// 可以绑同一端口），所以示例配置的两条通道都指向它。
    /// </summary>
    public int FinsPort { get; }

    /// <summary>
    /// MC 从站的实际监听端口。构造时传 0 表示让系统分配，这时必须等
    /// <see cref="Start"/> 真正绑定后从 <see cref="McTcpSlaveServer"/> 读回真实端口——
    /// 用例靠它把示例配置指到从站上。
    /// </summary>
    public int McPort { get; private set; }

    /// <summary>MC 3E ASCII 从站的实际监听端口（构造传 0 时由系统分配，<see cref="Start"/> 后才有值）。</summary>
    public int McAsciiPort { get; private set; }

    /// <summary>ADS/AMS 从站的实际监听端口；构造时传 0 时由系统分配，<see cref="Start"/> 后才是真实值。</summary>
    public int AdsPort { get; private set; }

    /// <summary>
    /// IEC 60870-5-104 从站的实际监听端口。构造时传 0 时由系统分配，<see cref="Start"/> 后
    /// 才是真实值——用例靠它把示例配置的 104 通道指到从站上。
    /// </summary>
    public int Iec104Port { get; private set; }
    public ModbusSlaveModel Model => _model;
    public S7SlaveModel S7Model => _s7Model;
    public BacnetSlaveModel BacnetModel => _bacnetModel;
    public McSlaveModel McModel => _mcModel;
    public FinsSlaveModel FinsModel => _finsModel;
    public AdsSlaveModel AdsModel => _adsModel;
    public Iec104SlaveModel Iec104Model => _iec104Model;

    public void Start()
    {
        _server.Start();
        _s7Server.Start();
        _mcServer.Start();
        McPort = _mcServer.Port;
        _mcAsciiServer.Start();
        McAsciiPort = _mcAsciiServer.Port;
        _adsServer.Start();
        AdsPort = _adsServer.Port;
        _iec104Server.Start();
        Iec104Port = _iec104Server.Port;
        _pump = Task.Run(() => PumpAsync(_cts.Token));
        _log.LogInformation("modbus slave listening on 127.0.0.1:{Port}", Port);
        _log.LogInformation("s7 slave listening on 127.0.0.1:{Port}", S7Port);
        _log.LogInformation("bacnet/ip slave listening on 127.0.0.1:{Port}/udp", BacnetPort);
        _log.LogInformation("mc 3e slave listening on 127.0.0.1:{Port}", McPort);
        _log.LogInformation("mc 3e ascii slave listening on 127.0.0.1:{Port}", McAsciiPort);
        _log.LogInformation("fins slave listening on 127.0.0.1:{Port} (tcp+udp)", FinsPort);
        _log.LogInformation("ads slave listening on 127.0.0.1:{Port} (ams/tcp)", AdsPort);
        _log.LogInformation("iec 104 slave listening on 127.0.0.1:{Port} (iec104)", Iec104Port);
    }

    private void Seed()
    {
        // 与 DemoConfig 的点位布局一一对应：温度/压力是 float64，计数是 uint32，报警是线圈。
        lock (_gate)
        {
            WriteDouble(0, 55.5);
            WriteDouble(4, 101.25);
            WriteFloat(10, 123.4f);
            _model.Holding[8] = 0;
            _model.Holding[9] = 0;
            _model.SeedCoils(3, false);
        }
    }

    private void SeedS7()
    {
        // S7 的点位用字节偏移：DB1 里的温度 0..7、压力 8..15、计数 16..19，
        // 再加一个标志位 M0.0。与 DemoConfig 的 s7-1 设备对应。
        var db = _s7Model.DataBlock(1);
        WriteS7Double(db, 0, 55.5);
        WriteS7Double(db, 8, 101.25);
        BinaryPrimitives.WriteUInt32BigEndian(db.AsSpan(16, 4), 0);
        _s7Model.SeedFlagBit(0, 0, false);
    }

    /// <summary>
    /// BACnet 的对象模型：analog-input:1 的 present-value 是温度、analog-input:2 是压力，
    /// analog-input:3 的 present-value 是计数，binary-input:1 的 present-value 是运行状态。
    /// 与 DemoConfig 的 bacnet-1 设备一一对应。
    ///
    /// 属性号用 `BacnetConstants` 里的常量：present-value=85。对象标识符是
    /// 「10 位类型 + 22 位实例」，所以这里按类型 0（analog-input）/ 3（binary-input）种。
    /// </summary>
    private void SeedBacnet()
    {
        const int analogInput = 0;
        const int binaryInput = 3;

        _bacnetModel.Set(analogInput, 1, BacnetConstants.PropertyPresentValue,
            DataValue.Number(DataType.Float, 55.5), DataType.Float);
        _bacnetModel.Set(analogInput, 2, BacnetConstants.PropertyPresentValue,
            DataValue.Number(DataType.Float, 101.25), DataType.Float);
        _bacnetModel.Set(analogInput, 3, BacnetConstants.PropertyPresentValue,
            DataValue.Number(DataType.UInt32, 0), DataType.UInt32);
        _bacnetModel.Set(binaryInput, 1, BacnetConstants.PropertyPresentValue,
            DataValue.Boolean(false), DataType.Bool);

        // object-name 也种一份：点名是「给人看的属性」，配错属性号时读它比读 present-value 好排查。
        _bacnetModel.Set(analogInput, 1, BacnetConstants.PropertyObjectName,
            DataValue.String("AHU-1 Supply Temperature"), DataType.String);
    }

    /// <summary>
    /// MC 3E 的软元件模型：D0/D1 是温度（float32）、D2/D3 是压力、D4/D5 是计数（uint32），
    /// M0 是运行状态。与 DemoConfig 的 mc-1 设备点位一一对应。
    ///
    /// 三菱把 32 位值按「低字在前」摆，线上每个 16 位字又是小端；驱动先把每字字节对调、
    /// 再按 `cdab` 重排成值。因此这里只需要写入「低字在前」的两个字值。
    /// </summary>
    private void SeedMc()
    {
        var d = McCode("D");
        var m = McCode("M");
        WriteMcFloat(d, 0, 55.5f);
        WriteMcFloat(d, 2, 101.25f);
        WriteMcUInt32(d, 4, 0);
        _mcModel.SeedBit(m, 0, false);
    }

    /// <summary>
    /// FINS 的演示内存：DM:100 是温度（0.1 °C 单位）、CIO:0.0 是运行状态、
    /// DM:200 起是两元素的无符号整数数组。与 DemoConfig 的两条 FINS 设备一一对应。
    ///
    /// 位用 <c>CIO:0.0</c> 而不是 <c>DM:0.0</c>：CIO 是位访问最常用的区，也顺带覆盖
    /// 「bit 区代码与 word 区代码不是同一个字节」这条容易写错的映射。
    /// </summary>
    private void SeedFins()
    {
        _finsModel.SeedWord(Fin("DM", 100), (ushort)555);
        _finsModel.SeedBit(Fin("CIO", 0, bit: 0), false);
        _finsModel.SeedWord(Fin("DM", 200), 0);
        _finsModel.SeedWord(Fin("DM", 201), 0);
    }

    /// <summary>
    /// IEC 60870-5-104 的演示内存：IOA 1 是运行状态（单点 M_SP_NA_1）、IOA 2 是温度
    /// （短浮点 M_ME_NC_1）、IOA 3 是计数（短浮点承载原始 UInt32）、IOA 4 是压力。
    /// 与 DemoConfig 的 iec104-1 设备点位一一对应（addressName=<c>1:IOA</c>）。
    /// 温度/压力/计数走同一条正弦脉搏，与前面六条链路同源。
    /// </summary>
    private void SeedIec104()
    {
        _iec104Model.SeedSinglePoint(1, on: false);
        _iec104Model.SeedMeasuredFloat(2, 55.5f);
        _iec104Model.SeedMeasuredUInt32(3, 0);
        _iec104Model.SeedMeasuredFloat(4, 101.25f);
    }

    /// <summary>
    /// ADS 的演示符号：温度/压力是 Float32、计数是 UInt32、运行状态是 BOOL。
    /// 与 DemoConfig 的 ads-1 点位一一对应。值按 PLC 原生小端存放，主站用 DCBA 还原。
    /// </summary>
    private void SeedAds()
    {
        _adsModel.SeedFloat("MAIN.Temp", 55.5f);
        _adsModel.SeedFloat("MAIN.Pressure", 101.25f);
        _adsModel.SeedUInt32("MAIN.Counter", 0);
        _adsModel.SeedBool("MAIN.Running", false);
    }

    private void PumpFins(double t)
    {
        // 温度沿用同一条脉搏，放大 10 倍存进 UInt16：现场 PLC 常把 0.1 °C 当整数传，
        // 这样演示点位的数值范围与 Modbus/S7 的温度一一对应，肉眼就能对上曲线。
        _finsModel.SeedWord(Fin("DM", 100), (ushort)Math.Round((55.5 + 30 * Math.Sin(2 * Math.PI * t / 30)) * 10));
        _finsModel.SeedBit(Fin("CIO", 0, bit: 0), _counter % 20 < 3);
        _finsModel.SeedWord(Fin("DM", 200), (ushort)((ulong)_counter >> 16));
        _finsModel.SeedWord(Fin("DM", 201), (ushort)_counter);
    }

    /// <summary>ADS 侧同一份脉搏：六条链路读到的温度/压力/计数必须同源。</summary>
    private void PumpAds(double t)
    {
        _adsModel.SeedFloat("MAIN.Temp", (float)(55.5 + 30 * Math.Sin(2 * Math.PI * t / 30)));
        _adsModel.SeedFloat("MAIN.Pressure", (float)(101.25 + 10 * Math.Sin(2 * Math.PI * t / 45)));
        _adsModel.SeedUInt32("MAIN.Counter", (uint)_counter);
        _adsModel.SeedBool("MAIN.Running", _counter % 20 < 3);
    }

    /// <summary>IEC 104 侧同一份脉搏：七条链路读到的温度/压力/计数必须同源。</summary>
    private void PumpIec104(double t)
    {
        _iec104Model.SeedSinglePoint(1, _counter % 20 < 3);
        _iec104Model.SeedMeasuredFloat(2, (float)(55.5 + 30 * Math.Sin(2 * Math.PI * t / 30)));
        _iec104Model.SeedMeasuredUInt32(3, (uint)_counter);
        _iec104Model.SeedMeasuredFloat(4, (float)(101.25 + 10 * Math.Sin(2 * Math.PI * t / 45)));
    }

    /// <summary>按区名 + 字地址（可选位）构造 FINS 地址，省掉每处 PointAddress 中转。</summary>
    private static FinsAddress Fin(string area, int word, int bit = -1)
        => FinsAddress.From(PointAddress.Register(area, word, bit));

    private async Task PumpAsync(CancellationToken ct)
    {
        var started = Stopwatch.GetTimestamp();
        var period = _period;
        var db = _s7Model.DataBlock(1);
        var mcD = McCode("D");
        var mcM = McCode("M");

        while (!ct.IsCancellationRequested)
        {
            var t = Stopwatch.GetElapsedTime(started).TotalSeconds;

            lock (_gate)
            {
                // 30 秒一个完整正弦周期，幅值 30，基值 55.5。
                WriteDouble(0, 55.5 + 30 * Math.Sin(2 * Math.PI * t / 30));
                WriteDouble(4, 101.25 + 10 * Math.Sin(2 * Math.PI * t / 45));
                WriteFloat(10, (float)(100 + 40 * Math.Sin(2 * Math.PI * t / 60)));
                _counter = (long)(t * 10);
                _model.Holding[8] = (ushort)(_counter >> 16);
                _model.Holding[9] = (ushort)(_counter & 0xFFFF);
                _model.SeedCoils(3, _counter % 20 < 3);

                // S7 侧同一份脉搏：现场联调时两条链路的曲线应当长得一模一样，
                // 否则看曲线分不清「协议读错了」还是「模拟源不同」。
                WriteS7Double(db, 0, 55.5 + 30 * Math.Sin(2 * Math.PI * t / 30));
                WriteS7Double(db, 8, 101.25 + 10 * Math.Sin(2 * Math.PI * t / 45));
                BinaryPrimitives.WriteUInt32BigEndian(db.AsSpan(16, 4), (uint)_counter);
                _s7Model.SeedFlagBit(0, 0, _counter % 20 < 3);

                // BACnet 侧同样跟这条脉搏：三个协议的曲线一模一样，
                // 「哪条链路读错了」才一眼看得出。
                PumpBacnet(t);

                // MC 侧也跟同一条脉搏：四条链路读到的温度/压力/计数必须同源。
                WriteMcFloat(mcD, 0, (float)(55.5 + 30 * Math.Sin(2 * Math.PI * t / 30)));
                WriteMcFloat(mcD, 2, (float)(101.25 + 10 * Math.Sin(2 * Math.PI * t / 45)));
                WriteMcUInt32(mcD, 4, (uint)_counter);
                _mcModel.SeedBit(mcM, 0, _counter % 20 < 3);

                // FINS 侧同样跟这条脉搏：五条链路读到的温度必须同源。
                PumpFins(t);

                // ADS 侧同样跟这条脉搏：六条链路读到的温度必须同源。
                PumpAds(t);

                // IEC 104 侧同样跟这条脉搏：七条链路读到的温度必须同源。
                PumpIec104(t);
            }

            try { await Task.Delay(period, ct).ConfigureAwait(false); }
            catch (OperationCanceledException) { return; }
        }
    }

    private void PumpBacnet(double t)
    {
        const int analogInput = 0;
        const int binaryInput = 3;

        _bacnetModel.Set(analogInput, 1, BacnetConstants.PropertyPresentValue,
            DataValue.Number(DataType.Float, (float)(55.5 + 30 * Math.Sin(2 * Math.PI * t / 30))),
            DataType.Float);
        _bacnetModel.Set(analogInput, 2, BacnetConstants.PropertyPresentValue,
            DataValue.Number(DataType.Float, (float)(101.25 + 10 * Math.Sin(2 * Math.PI * t / 45))),
            DataType.Float);
        _bacnetModel.Set(analogInput, 3, BacnetConstants.PropertyPresentValue,
            DataValue.Number(DataType.UInt32, _counter), DataType.UInt32);
        _bacnetModel.Set(binaryInput, 1, BacnetConstants.PropertyPresentValue,
            DataValue.Boolean(_counter % 20 < 3), DataType.Bool);
    }

    /// <summary>按 Modbus 的寄存器顺序（大端）写入一个 double，占 4 个寄存器。</summary>
    private void WriteDouble(int offset, double value)
    {
        Span<byte> buffer = stackalloc byte[8];
        BinaryPrimitives.WriteDoubleBigEndian(buffer, value);

        for (var i = 0; i < 4; i++)
        {
            _model.Holding[offset + i] = (ushort)((buffer[i * 2] << 8) | buffer[i * 2 + 1]);
        }
    }

    /// <summary>按 Modbus 的寄存器顺序（大端）写入一个 float，占 2 个寄存器。</summary>
    private void WriteFloat(int offset, float value)
    {
        Span<byte> buffer = stackalloc byte[4];
        BinaryPrimitives.WriteSingleBigEndian(buffer, value);

        for (var i = 0; i < 2; i++)
        {
            _model.Holding[offset + i] = (ushort)((buffer[i * 2] << 8) | buffer[i * 2 + 1]);
        }
    }

    /// <summary>S7 直接按字节写：DB 本来就是字节数组，不需要寄存器换算。</summary>
    private static void WriteS7Double(byte[] block, int offset, double value)
        => BinaryPrimitives.WriteDoubleBigEndian(block.AsSpan(offset, 8), value);

    /// <summary>
    /// 三菱 32 位值：低 16 位在低地址字、高 16 位在高地址字（与值的大端字节序配合，
    /// 由驱动侧 `cdab` 还原）。
    /// </summary>
    private void WriteMcUInt32(ushort code, int offset, uint value)
    {
        _mcModel.SeedWord(code, offset, (ushort)(value & 0xFFFF));
        _mcModel.SeedWord(code, offset + 1, (ushort)(value >> 16));
    }

    private void WriteMcFloat(ushort code, int offset, float value)
        => WriteMcUInt32(code, offset, BitConverter.SingleToUInt32Bits(value));

    private static ushort McCode(string name)
        => McAddress.TryResolve(name, out var device)
            ? device.Code
            : throw new InvalidOperationException($"unknown MC device '{name}'");

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _disposed, 1) != 0) return;

        await _cts.CancelAsync().ConfigureAwait(false);

        if (_pump is not null)
        {
            try { await _pump.ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
        }

        await _server.DisposeAsync().ConfigureAwait(false);
        await _s7Server.DisposeAsync().ConfigureAwait(false);
        await _bacnetServer.DisposeAsync().ConfigureAwait(false);
        await _mcServer.DisposeAsync().ConfigureAwait(false);
        await _mcAsciiServer.DisposeAsync().ConfigureAwait(false);
        await _finsServer.DisposeAsync().ConfigureAwait(false);
        await _adsServer.DisposeAsync().ConfigureAwait(false);
        await _iec104Server.DisposeAsync().ConfigureAwait(false);
        _cts.Dispose();
    }
}
