using System.Text;
using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Sim.Mitsubishi;

/// <summary>
/// 把 1C 请求变成响应。纯函数：给定请求与内存模型返回响应字节，不碰流——
/// 与 <see cref="McSlaveHandler"/> 同一种分层，便于单测直接比对字节。
///
/// 为什么 1C 不能复用 3E 的 <see cref="McSlaveHandler.Handle"/>：帧层完全不同
/// （控制码 + 和校验 + ASCII 数据，没有副头也没有长度字段）。能复用的是**语义核心**
/// <see cref="McSlaveHandler.Execute"/>：软元件定位、点数校验、位/字打包三处只有一份。
///
/// 返回 <c>null</c> 表示「这条请求不能服务，断开连接」：1C 的错误码表在模块手册里
/// （p.348 只说「refer to the user's manual of the module used」），本仓没有那份手册，
/// 就不编一个码去骗现场——与 <see cref="McSlaveHandler.Handle1e"/> 同一条理由。
/// </summary>
public static class Mc1cSlaveHandler
{
    /// <summary>站号 2 + PC 号 2 + 命令 2 + 消息等待 1。</summary>
    private const int RouteLength = Mc1cConstants.StationLength + Mc1cConstants.PcLength +
                                    Mc1cConstants.CommandLength + Mc1cConstants.MessageWaitLength;

    public static byte[]? Handle(McSlaveModel model, ReadOnlySpan<byte> request,
        Mc1cFormat format = Mc1cFormat.Format1, Mc1cDeviceTable? table = null)
    {
        table ??= Mc1cProfiles.Melsec;
        // 首字节不是 ENQ：不是本协议的帧，后面的偏移全不可信，直接断链。
        if (request.Length < 1 || request[0] != Mc1cConstants.Enq) return null;

        // 格式 4：报文尾必须是 CR LF（p.32），剥掉后再按报文体解析——和校验范围不含 CR LF。
        var trailer = Mc1cConstants.TrailerLength(format);
        if (request.Length < 1 + trailer) return null;
        if (trailer > 0 && (request[^2] != Mc1cConstants.Cr || request[^1] != Mc1cConstants.Lf)) return null;

        var text = Encoding.ASCII.GetString(request[1..^trailer]);
        if (text.Length < RouteLength + Mc1cConstants.PointCountLength + Mc1cConstants.SumLength) return null;

        var command = text.Substring(Mc1cConstants.StationLength + Mc1cConstants.PcLength,
            Mc1cConstants.CommandLength);

        if (!Mc1cConstants.IsCommand(command)) return null;

        // 和校验覆盖「站号起至最后一个数据字符」：ENQ 已在上面剥掉，自身最后 2 字符。
        var body = text[..^Mc1cConstants.SumLength];
        if (!string.Equals(Mc1cConstants.Sum(Encoding.ASCII.GetBytes(body)), text[^Mc1cConstants.SumLength..],
                StringComparison.Ordinal))
            return null;

        var station = text[..Mc1cConstants.StationLength];
        var pc = text.Substring(Mc1cConstants.StationLength, Mc1cConstants.PcLength);
        var at = RouteLength;

        // 软元件码 1 字符（定时器/计数器 2 字符），编号 4 位（定时器/计数器 3 位）。
        if (!TryReadDevice(body, at, table, out var device, out var offset, out var dataStart))
            return null;

        if (dataStart + Mc1cConstants.PointCountLength > body.Length) return null;

        var countText = body.AsSpan(dataStart, Mc1cConstants.PointCountLength);
        int count;
        try
        {
            count = Mc1cConstants.DecodePointCount(countText);
        }
        catch (FormatException)
        {
            return null;
        }

        var bits = Mc1cConstants.IsBitCommand(command);
        var write = Mc1cConstants.IsWriteCommand(command);

        var data = body[(dataStart + Mc1cConstants.PointCountLength)..];
        var expected = write ? (bits ? count : count * 4) : 0;
        if (data.Length != expected) return null;

        Interlocked.Increment(ref model.RequestCount);

        var payload = write
            ? Mc1cCodec.TextToData(Encoding.ASCII.GetBytes(data), count, bits,
                table.Protocol, "write")
            : ReadOnlySpan<byte>.Empty;

        var result = McSlaveHandler.Execute(
            model,
            write ? McConstants.CommandBatchWrite : McConstants.CommandBatchRead,
            bits ? McConstants.SubcommandBit : McConstants.SubcommandWord,
            device, offset, count, payload);

        // 端码非零（越界、命令与软元件不符…）同样没有可写的厂商码：断链。
        if (result.EndCode != 0) return null;

        return write
            ? Acknowledge(station, pc, format)
            : Data(station, pc, result.Data, count, bits, format);
    }

    /// <summary>
    /// 解析「软元件码 + 编号」。1C 的软元件码是 ASCII，定时器/计数器占 2 字符——
    /// 先按 2 字符试（<c>TS/TC/CS/CC/TN/CN</c>），不中再按 1 字符。
    /// </summary>
    private static bool TryReadDevice(
        string body, int at, Mc1cDeviceTable table,
        out McDeviceInfo device, out int offset, out int dataStart)
    {
        device = default;
        offset = 0;
        dataStart = 0;

        if (at + 1 > body.Length) return false;

        // 定时器/计数器：2 字符码 + 3 位编号。
        if (at + 2 <= body.Length)
        {
            var two = body.Substring(at, 2);
            if (table.TryGetNumber(two, out var number2) && number2.Digits == 3 &&
                TryNumber(body, at + 2, number2, out offset) &&
                table.TryResolve(two, out device))
            {
                dataStart = at + 2 + number2.Digits;
                return true;
            }
        }

        var one = body[at].ToString();
        if (!table.TryGetNumber(one, out var number) || number.Digits != 4) return false;
        if (!TryNumber(body, at + 1, number, out offset)) return false;
        if (!table.TryResolve(one, out device)) return false;

        dataStart = at + 1 + number.Digits;
        return true;
    }

    private static bool TryNumber(string body, int at, Mc1cNumber number, out int offset)
    {
        offset = 0;
        if (at + number.Digits > body.Length) return false;

        // 基数由表决定（三菱 X/Y 十六进制、汇川 X/Y 八进制），与主站共用同一份口径。
        return number.TryParse(body.AsSpan(at, number.Digits), out offset);
    }

    /// <summary>写响应：<c>ACK</c> + 站号 + PC 号（5 字节，无和校验；格式 4 再加 <c>CR LF</c>）。</summary>
    private static byte[] Acknowledge(string station, string pc, Mc1cFormat format)
    {
        var text = string.Concat("\u0006", station, pc);
        return Encoding.ASCII.GetBytes(format == Mc1cFormat.Format4 ? text + "\r\n" : text);
    }

    /// <summary>
    /// 读响应：<c>STX</c> + 站号 + PC 号 + 数据 + <c>ETX</c> + 和校验（格式 4 再加 <c>CR LF</c>）。
    /// 和校验范围含 <c>ETX</c>，不含 <c>STX</c>、自身与 <c>CR LF</c>。
    /// </summary>
    private static byte[] Data(
        string station, string pc, ReadOnlySpan<byte> data, int count, bool bits, Mc1cFormat format)
    {
        var text = string.Concat(station, pc, Mc1cCodec.DataToText(data, count, bits), "\u0003");
        var sum = Mc1cConstants.Sum(Encoding.ASCII.GetBytes(text));
        var frame = string.Concat("\u0002", text, sum);

        return Encoding.ASCII.GetBytes(format == Mc1cFormat.Format4 ? frame + "\r\n" : frame);
    }
}

/// <summary>
/// 跑在任意 <see cref="Stream"/> 上的 1C 从站（测试用 pty 主端）。
///
/// 为什么不做成 <c>uic sim</c> 的监听口：模拟器只提供 TCP 从站，而 1C 是串行帧
/// （没有以太网形态）。回环用伪终端完成——真实的 tty 层才会暴露半双工串帧、
/// 关闭打断读这类串口专属缺陷，内存流伪造不出这些。
///
/// 收帧：先等 <c>ENQ</c>，再按「命令 + 点数」算整帧长度。**不扫描和校验找边界**：
/// 数据区是 ASCII 十六进制，<c>05H</c> 不会出现在里面，但按请求算长度能顺带校验
/// 「对端是不是按我说的点数发的」。
/// </summary>
public sealed class Mc1cStreamSlave : IAsyncDisposable
{
    private readonly Stream _stream;
    private readonly McSlaveModel _model;
    private readonly CancellationTokenSource _cts = new();
    private Task? _loop;

    public Mc1cStreamSlave(
        Stream stream, McSlaveModel model, Mc1cFormat format = Mc1cFormat.Format1,
        Mc1cDeviceTable? table = null)
    {
        _stream = stream;
        _model = model;
        Format = format;
        Table = table ?? Mc1cProfiles.Melsec;
    }

    public McSlaveModel Model => _model;

    /// <summary>消息封装格式（格式 1 / 格式 4）。格式 4 的请求与响应都带尾部 <c>CR LF</c>。</summary>
    public Mc1cFormat Format { get; }

    /// <summary>从站说的那家软元件表（决定编号基数与软元件码）。</summary>
    public Mc1cDeviceTable Table { get; }

    public void Start() => _loop = Task.Run(() => RunAsync(_cts.Token));

    private async Task RunAsync(CancellationToken token)
    {
        var buffer = new byte[1024];
        var filled = 0;

        try
        {
            while (!token.IsCancellationRequested)
            {
                var read = await _stream.ReadAsync(buffer.AsMemory(filled), token).ConfigureAwait(false);
                if (read == 0) return;

                filled += read;

                while (TryTakeFrame(buffer.AsSpan(0, filled), out var frameLength))
                {
                    var frame = buffer.AsSpan(0, frameLength).ToArray();
                    var response = Mc1cSlaveHandler.Handle(_model, frame, Format, Table);
                    if (response is null) return; // 不能服务：断开（与 Handle1e 同一条约定）

                    await _stream.WriteAsync(response, token).ConfigureAwait(false);
                    await _stream.FlushAsync(token).ConfigureAwait(false);

                    filled -= frameLength;
                    Buffer.BlockCopy(buffer, frameLength, buffer, 0, filled);
                }
            }
        }
        catch (OperationCanceledException)
        {
            // 正常关闭。
        }
        catch (IOException)
        {
            // 对端关掉 pty：测试结束。
        }
    }

    /// <summary>
    /// 从缓冲里切出一整帧。返回 <c>false</c> 表示还需要更多字节。
    /// 长度公式与 <c>Mc1cCodec.Build</c> 对称：站号 2 + PC 号 2 + 命令 2 + 等待 1
    /// + 软元件（1-2 + 4/3）+ 点数 2 + 写数据 + 和校验 2（格式 4 再加 <c>CR LF</c> 2）。
    /// </summary>
    private bool TryTakeFrame(ReadOnlySpan<byte> buffer, out int length)
    {
        length = 0;
        if (buffer.Length < 1 || buffer[0] != Mc1cConstants.Enq) return false;

        // 站号 2 + PC 号 2 + 命令 2 + 等待 1 = 7。
        const int route = Mc1cConstants.StationLength + Mc1cConstants.PcLength +
                          Mc1cConstants.CommandLength + Mc1cConstants.MessageWaitLength;
        if (buffer.Length < 1 + route + 1) return false;

        var command = Encoding.ASCII.GetString(buffer.Slice(1 + Mc1cConstants.StationLength +
                                                           Mc1cConstants.PcLength, Mc1cConstants.CommandLength));
        if (!Mc1cConstants.IsCommand(command)) return false;

        var at = 1 + route;
        var timerCounter = buffer.Length >= at + 2 &&
                           Table.TryGetNumber(Encoding.ASCII.GetString(buffer.Slice(at, 2)), out var two) &&
                           two.Digits == 3;

        at += timerCounter ? 2 : 1;
        at += timerCounter ? Mc1cConstants.TimerCounterNumberLength : Mc1cConstants.DeviceNumberLength;

        if (buffer.Length < at + Mc1cConstants.PointCountLength) return false;

        int count;
        try
        {
            count = Mc1cConstants.DecodePointCount(
                Encoding.ASCII.GetString(buffer.Slice(at, Mc1cConstants.PointCountLength)).AsSpan());
        }
        catch (FormatException)
        {
            return false;
        }

        var bits = Mc1cConstants.IsBitCommand(command);
        var write = Mc1cConstants.IsWriteCommand(command);

        at += Mc1cConstants.PointCountLength;
        at += write ? (bits ? count : count * 4) : 0;
        at += Mc1cConstants.SumLength;
        at += Mc1cConstants.TrailerLength(Format);

        if (buffer.Length < at) return false;

        length = at;
        return true;
    }

    public async ValueTask DisposeAsync()
    {
        await _cts.CancelAsync().ConfigureAwait(false);

        if (_loop is not null)
        {
            try { await _loop.ConfigureAwait(false); }
            catch { /* 关闭期异常忽略 */ }
        }

        _cts.Dispose();
    }
}
