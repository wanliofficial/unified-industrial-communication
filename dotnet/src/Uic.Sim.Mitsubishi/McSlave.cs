using System.Buffers.Binary;
using System.Collections.Concurrent;
using System.Net;
using System.Net.Sockets;
using System.Text;
using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Sim.Mitsubishi;

/// <summary>
/// MC 3E 从站内存模型：按软元件代码组织两套区——字区（D/W/ZR…）与位区（M/X/Y…）。
///
/// 为什么按「代码 + 字/位」而不是统一成一个寄存器数组：位软元件按 1 bit 编址、
/// 字软元件按 1 字编址，两者在帧里的数据打包完全不同（位是 2 点/字节，字是 2 字节/点）。
/// 合成一套存储会让「M10」与「D10」指到同一个位置，回环测试就失去意义。
/// </summary>
public sealed class McSlaveModel
{
    private const int AreaSize = 8192;

    private readonly ConcurrentDictionary<byte, ushort[]> _words = new();
    private readonly ConcurrentDictionary<byte, bool[]> _bits = new();

    /// <summary>已处理的请求数。用例用它断言「确实发过帧 / 切了几窗」。</summary>
    public int RequestCount;

    public ushort[] Words(byte code) => _words.GetOrAdd(code, _ => new ushort[AreaSize]);
    public bool[] Bits(byte code) => _bits.GetOrAdd(code, _ => new bool[AreaSize]);

    public void SeedWord(byte code, int offset, ushort value)
    {
        var area = Words(code);
        if ((uint)offset >= (uint)area.Length)
            throw new ArgumentOutOfRangeException(nameof(offset), "seed exceeds the word area");
        area[offset] = value;
    }

    public void SeedBit(byte code, int offset, bool value)
    {
        var area = Bits(code);
        if ((uint)offset >= (uint)area.Length)
            throw new ArgumentOutOfRangeException(nameof(offset), "seed exceeds the bit area");
        area[offset] = value;
    }

    public ushort WordAt(byte code, int offset) => Words(code)[offset];
    public bool BitAt(byte code, int offset) => Bits(code)[offset];

    internal bool TryWordArea(byte code, out ushort[] area) => _words.TryGetValue(code, out area!);
    internal bool TryBitArea(byte code, out bool[] area) => _bits.TryGetValue(code, out area!);
}

/// <summary>
/// 把 MC 3E 请求变成响应。纯函数：给定请求与内存模型返回响应字节，不碰套接字——
/// 与 <c>S7SlaveHandler</c>/<c>ModbusSlaveHandler</c> 同一种分层，便于单测直接比对字节。
///
/// 它按请求里的子命令区分「字单位 / 位单位」，并按软元件代码定位内存区：
/// 字设备只能被字子命令访问、位设备只能被位子命令访问，二者错配回端码而不是猜着读。
/// </summary>
public static class McSlaveHandler
{
    private const int CommandOffset = 11;
    private const int SubcommandOffset = 13;
    private const int DeviceOffset = 15;
    private const int DeviceCodeOffset = 18;
    private const int CountOffset = 19;
    private const int DataOffset = 21;

    /// <summary>语义结果：端码 + 二进制规范数据。两种编码共用，只是各自封成不同的帧。</summary>
    private readonly record struct Result(ushort EndCode, byte[] Data)
    {
        public static Result Ok(byte[] data) => new(0x0000, data);
        public static Result Error(ushort code) => new(code, Array.Empty<byte>());
    }

    public static byte[] Handle(McSlaveModel model, ReadOnlySpan<byte> request)
    {
        if (request.Length < DataOffset ||
            request[0] != McConstants.RequestSubheader0 || request[1] != McConstants.RequestSubheader1)
            return Response(request, 0xC05F, ReadOnlySpan<byte>.Empty); // 请求内容/长度错误

        var requestDataLength = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(7, 2));
        if (request.Length != McConstants.HeaderLength + requestDataLength)
            return Response(request, 0xC05F, ReadOnlySpan<byte>.Empty);

        Interlocked.Increment(ref model.RequestCount);

        var command = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(CommandOffset, 2));
        var subcommand = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(SubcommandOffset, 2));
        var offset = request[DeviceOffset] | (request[DeviceOffset + 1] << 8) | (request[DeviceOffset + 2] << 16);
        var code = request[DeviceCodeOffset];
        var count = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(CountOffset, 2));

        var result = Execute(model, command, subcommand, code, offset, count, request[DataOffset..]);
        return Response(request, result.EndCode, result.Data);
    }

    /// <summary>
    /// ASCII 3E 请求 → ASCII 3E 响应。只做「文本 ↔ 规范字节」的表示转换，
    /// 语义判定（软元件、命令、越界、端码）全部走与二进制同一个 <see cref="Execute"/>，
    /// 否则两套编码的内置从站迟早会给出不同的端码。
    /// </summary>
    public static byte[] HandleAscii(McSlaveModel model, ReadOnlySpan<byte> request)
    {
        if (request.Length < McAsciiCodec.RequestDataOffset ||
            request[0] != (byte)'5' || request[1] != (byte)'0' ||
            request[2] != (byte)'0' || request[3] != (byte)'0')
            return AsciiResponse(request, 0xC05F, ReadOnlySpan<char>.Empty);

        if (!McAsciiCodec.TryParseHex(request.Slice(14, 4), out var length) ||
            request.Length != McAsciiCodec.AsciiHeaderLength + length)
            return AsciiResponse(request, 0xC05F, ReadOnlySpan<char>.Empty);

        Interlocked.Increment(ref model.RequestCount);

        if (!McAsciiCodec.TryParseHex(request.Slice(22, 4), out var command) ||
            !McAsciiCodec.TryParseHex(request.Slice(26, 4), out var subcommand) ||
            !McAsciiCodec.TryParseHex(request.Slice(30, 6), out var offset) ||
            !McAsciiCodec.TryParseHex(request.Slice(36, 2), out var code) ||
            !McAsciiCodec.TryParseHex(request.Slice(38, 4), out var count))
            return AsciiResponse(request, 0xC05F, ReadOnlySpan<char>.Empty);

        var bits = subcommand == McConstants.SubcommandBit;
        var data = ReadOnlySpan<byte>.Empty;
        if (command == McConstants.CommandBatchWrite)
        {
            try
            {
                data = McAsciiCodec.Instance.TextToData(request[McAsciiCodec.RequestDataOffset..], count, bits);
            }
            catch (DriverException)
            {
                // 写数据的字符数/十六进制不合法：与二进制「长度字段与内容不符」同一个端码。
                return AsciiResponse(request, 0xC05F, ReadOnlySpan<char>.Empty);
            }
        }

        var result = Execute(model, (ushort)command, (ushort)subcommand, (byte)code, offset, count, data);
        var text = result.EndCode == 0 && result.Data.Length > 0
            ? McAsciiCodec.DataToText(result.Data, count, bits)
            : ReadOnlySpan<char>.Empty;

        return AsciiResponse(request, result.EndCode, text);
    }

    /// <summary>语义核心：一条请求 → 端码 + 数据。编码无关，二进制与 ASCII 共用。</summary>
    private static Result Execute(
        McSlaveModel model, ushort command, ushort subcommand, byte code, int offset, int count,
        ReadOnlySpan<byte> data)
    {
        if (!TryFindByCode(code, out var device))
            return Result.Error(0xC05C); // 软元件代码错误

        var bits = subcommand == McConstants.SubcommandBit;
        if (subcommand != McConstants.SubcommandWord && subcommand != McConstants.SubcommandBit)
            return Result.Error(0xC059);
        if (bits != device.IsBit)
            return Result.Error(0xC059); // 命令/子命令与设备不符

        return command switch
        {
            McConstants.CommandBatchRead => Read(model, device, offset, count, bits),
            McConstants.CommandBatchWrite => Write(model, device, offset, count, bits, data),
            _ => Result.Error(0xC059),
        };
    }

    private static Result Read(McSlaveModel model, McDeviceInfo device, int offset, int count, bool bits)
    {
        if (count < 1) return Result.Error(0xC052);

        if (bits)
        {
            var area = model.Bits(device.Code);
            if (offset + count > area.Length) return Result.Error(0xC056);

            var data = new byte[(count + 1) / 2];
            for (var i = 0; i < count; i++)
            {
                if (!area[offset + i]) continue;
                // 先出现的点在高 4 位、后出现的点在低 4 位。
                data[i / 2] |= (byte)(i % 2 == 0 ? 0x10 : 0x01);
            }

            return Result.Ok(data);
        }

        var words = model.Words(device.Code);
        if (offset + count > words.Length) return Result.Error(0xC056);

        var bytes = new byte[count * 2];
        for (var i = 0; i < count; i++)
            BinaryPrimitives.WriteUInt16LittleEndian(bytes.AsSpan(i * 2, 2), words[offset + i]); // 线上小端

        return Result.Ok(bytes);
    }

    private static Result Write(
        McSlaveModel model, McDeviceInfo device, int offset, int count, bool bits, ReadOnlySpan<byte> data)
    {
        if (count < 1) return Result.Error(0xC052);

        if (bits)
        {
            var needed = (count + 1) / 2;
            if (data.Length < needed) return Result.Error(0xC05F);

            var area = model.Bits(device.Code);
            if (offset + count > area.Length) return Result.Error(0xC056);

            for (var i = 0; i < count; i++)
                area[offset + i] = McWords.UnpackBit(data[i / 2], i % 2);

            return Result.Ok(Array.Empty<byte>());
        }

        if (data.Length < count * 2) return Result.Error(0xC05F);

        var words = model.Words(device.Code);
        if (offset + count > words.Length) return Result.Error(0xC056);

        for (var i = 0; i < count; i++)
            words[offset + i] = BinaryPrimitives.ReadUInt16LittleEndian(data.Slice(i * 2, 2)); // 线上小端

        return Result.Ok(Array.Empty<byte>());
    }

    /// <summary>软元件代码 → 设备信息。codec 只暴露「名字 → 设备」，这里按代码反查一次。</summary>
    private static bool TryFindByCode(byte code, out McDeviceInfo device)
    {
        foreach (var name in McAddress.SupportedDeviceNames)
        {
            if (McAddress.TryResolve(name, out var candidate) && candidate.Code == code)
            {
                device = candidate;
                return true;
            }
        }

        device = default;
        return false;
    }

    /// <summary>组响应：<c>D0 00</c> + 回显站参数 + 响应数据长度(端码 2 + 数据) + 端码 + 数据。</summary>
    private static byte[] Response(ReadOnlySpan<byte> request, ushort endCode, ReadOnlySpan<byte> data)
    {
        var frame = new byte[McConstants.HeaderLength + 2 + data.Length];
        frame[0] = McConstants.ResponseSubheader0;
        frame[1] = McConstants.ResponseSubheader1;
        frame[2] = request.Length > 2 ? request[2] : (byte)0; // network
        frame[3] = request.Length > 3 ? request[3] : (byte)0; // pc
        frame[4] = request.Length > 4 ? request[4] : (byte)0; // io low
        frame[5] = request.Length > 5 ? request[5] : (byte)0; // io high
        frame[6] = request.Length > 6 ? request[6] : (byte)0; // station
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(7, 2), (ushort)(2 + data.Length));
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(9, 2), endCode);
        data.CopyTo(frame.AsSpan(McConstants.HeaderLength + 2));
        return frame;
    }

    /// <summary>
    /// 组 ASCII 响应：<c>D000</c> + 回显站参数(10 字符) + 数据长度(4，端码起算、以字符计) +
    /// 端码(4) + 数据字符。
    /// </summary>
    private static byte[] AsciiResponse(
        ReadOnlySpan<byte> request, ushort endCode, ReadOnlySpan<char> data)
    {
        var chars = new char[McAsciiCodec.AsciiHeaderLength + 4 + data.Length];
        "D000".CopyTo(chars.AsSpan(0, 4));

        // 回显站参数：请求太短时补 '0'，与二进制响应「长度不足时补 0」保持一致。
        for (var i = 0; i < 10; i++)
            chars[4 + i] = 4 + i < request.Length ? (char)request[4 + i] : '0';

        McAsciiCodec.WriteHex(chars.AsSpan(14, 4), 4 + data.Length, 4);
        McAsciiCodec.WriteHex(chars.AsSpan(18, 4), endCode, 4);
        data.CopyTo(chars.AsSpan(McAsciiCodec.ResponseDataOffset));

        return Encoding.ASCII.GetBytes(chars);
    }
}

/// <summary>
/// TCP 从站：MC 3E 没有会话状态，一条连接上一次只服务一个请求即可，
/// 与真实 CPU 的「请求/响应」行为一致。
/// </summary>
public sealed class McTcpSlaveServer : IAsyncDisposable
{
    private readonly TcpListener _listener;
    private readonly McSlaveModel _model;
    private readonly McEncoding _encoding;
    private readonly int _headerLength;
    private readonly CancellationTokenSource _cts = new();
    private readonly List<Task> _clients = new();
    private Task? _acceptLoop;
    private int _closed;

    public McTcpSlaveServer(IPAddress address, int port, McSlaveModel model, McEncoding encoding = McEncoding.Binary)
    {
        _listener = new TcpListener(address, port);
        _model = model;
        _encoding = encoding;
        _headerLength = McCodecs.For(encoding).HeaderLength;
    }

    public McSlaveModel Model => _model;

    /// <summary>这条监听口说哪种编码。一个端口只说一种：不做首字节自动识别。</summary>
    public McEncoding Encoding => _encoding;

    public int Port => ((IPEndPoint)_listener.LocalEndpoint).Port;

    public void Start()
    {
        _listener.Start();
        _acceptLoop = Task.Run(() => AcceptLoopAsync(_cts.Token));
    }

    private async Task AcceptLoopAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            TcpClient client;
            try
            {
                client = await _listener.AcceptTcpClientAsync(ct).ConfigureAwait(false);
            }
            catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException)
            {
                return;
            }

            var task = Task.Run(() => ServeAsync(client, ct), ct);
            lock (_clients) _clients.Add(task);
        }
    }

    private async Task ServeAsync(TcpClient client, CancellationToken ct)
    {
        using (client)
        {
            client.NoDelay = true;
            var stream = client.GetStream();
            var header = new byte[_headerLength];

            while (!ct.IsCancellationRequested)
            {
                var request = await ReadFrameAsync(stream, header, ct).ConfigureAwait(false);
                if (request is null) return;

                byte[] response;
                try
                {
                    response = _encoding == McEncoding.Ascii
                        ? McSlaveHandler.HandleAscii(_model, request)
                        : McSlaveHandler.Handle(_model, request);
                }
                catch (DriverException)
                {
                    // 坏帧不改协议状态：丢掉这一条，连接继续。
                    continue;
                }

                await stream.WriteAsync(response, ct).ConfigureAwait(false);
            }
        }
    }

    /// <summary>
    /// 先读固定头（二进制 9 字节 / ASCII 18 字符），再按头里的「请求数据长度」
    /// （从监视定时器起算）读剩余。长度字段的编码不同，但「先读头再算总量」的流程一致。
    /// </summary>
    private async Task<byte[]?> ReadFrameAsync(NetworkStream stream, byte[] header, CancellationToken ct)
    {
        var read = 0;
        while (read < header.Length)
        {
            var n = await stream.ReadAsync(header.AsMemory(read), ct).ConfigureAwait(false);
            if (n == 0) return null;
            read += n;
        }

        int dataLength;
        if (_encoding == McEncoding.Ascii)
        {
            // ASCII 的长度以字符计；不是十六进制或短得离谱的帧直接放弃这条连接。
            if (!McAsciiCodec.TryParseHex(header.AsSpan(14, 4), out dataLength) || dataLength < 24)
                return null;
        }
        else
        {
            dataLength = BinaryPrimitives.ReadUInt16LittleEndian(header.AsSpan(7, 2));
        }

        var total = header.Length + dataLength;
        if (total < header.Length || total > 0x4000) return null;

        var frame = new byte[total];
        header.CopyTo(frame, 0);
        read = header.Length;

        while (read < total)
        {
            var n = await stream.ReadAsync(frame.AsMemory(read), ct).ConfigureAwait(false);
            if (n == 0) return null;
            read += n;
        }

        return frame;
    }

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _closed, 1) != 0) return;

        await _cts.CancelAsync().ConfigureAwait(false);
        _listener.Stop();

        if (_acceptLoop is not null)
        {
            try { await _acceptLoop.ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
        }

        Task[] clients;
        lock (_clients) clients = _clients.ToArray();
        try { await Task.WhenAll(clients).ConfigureAwait(false); } catch { /* 同上 */ }

        _cts.Dispose();
    }
}