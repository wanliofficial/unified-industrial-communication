using System.Buffers.Binary;
using System.Collections.Concurrent;
using System.Net;
using System.Net.Sockets;
using Uic.Codec.S7;
using Uic.Driver;

namespace Uic.Sim.S7;

/// <summary>
/// Fetch/Write 从站内存模型。DB 号 → 字节数组；M/I/Q 各一块固定大小的过程映像。
///
/// 用字节数组而不是「寄存器数组」：Fetch/Write 的 DB 区虽然按**字**寻址，但线上传的
/// 仍是字节流，且 M/I/Q 是纯字节寻址。按字组织会在「DB 的 DW 字号」与「M 的字节号」
/// 之间来回换算，那正是本协议最容易错的地方。
///
/// DB 必须**先装载**（<see cref="SeedDataBlock"/>）才存在：官方错误码 2 就是
/// 「Requested block does not exist」，用例要能验到它。
/// </summary>
public sealed class FetchWriteSlaveModel
{
    private const int AreaSize = 8192;

    private readonly ConcurrentDictionary<int, byte[]> _dataBlocks = new();
    private readonly byte[] _flags = new byte[AreaSize];
    private readonly byte[] _inputs = new byte[AreaSize];
    private readonly byte[] _outputs = new byte[AreaSize];

    /// <summary>已处理的请求数。用例用它断言「确实发过帧」。</summary>
    public int RequestCount;

    /// <summary>
    /// 最近一帧的 ORG ID 与长度字段（**线上原值**，DB 是字、M/I/Q 是字节）。
    /// 用例用它断言「合并后一帧覆盖多少字节」「DB 长度字段按字」——这些是帧里的数，
    /// 从读回的值只能间接推出来。
    /// </summary>
    public byte LastOrg;
    public int LastLengthField;

    /// <summary>新建数据块的大小。默认 4096 字节，够覆盖官方 8176 字节上限之外的常见场景。</summary>
    public int DataBlockSize { get; set; } = 4096;

    public byte[] Flags => _flags;
    public byte[] Inputs => _inputs;
    public byte[] Outputs => _outputs;

    /// <summary>取（必要时创建）一个数据块。只有 seed 与显式创建会走到这里。</summary>
    public byte[] DataBlock(int db, int? size = null)
        => _dataBlocks.GetOrAdd(db, _ => new byte[size ?? DataBlockSize]);

    public bool HasDataBlock(int db) => _dataBlocks.ContainsKey(db);

    /// <summary>按 ORG ID 取内存。DB 未装载时返回 false（对应官方错误码 2）。</summary>
    internal bool TryArea(byte org, int db, out byte[] memory)
    {
        switch (org)
        {
            case FetchWriteConstants.OrgDb:
                if (_dataBlocks.TryGetValue(db, out var block)) { memory = block; return true; }
                memory = Array.Empty<byte>();
                return false;

            case FetchWriteConstants.OrgM: memory = _flags; return true;
            case FetchWriteConstants.OrgI: memory = _inputs; return true;
            case FetchWriteConstants.OrgQ: memory = _outputs; return true;

            default:
                memory = Array.Empty<byte>();
                return false;
        }
    }

    public void SeedDataBlock(int db, int offset, params byte[] values)
    {
        var block = DataBlock(db);
        if (offset + values.Length > block.Length)
            throw new ArgumentOutOfRangeException(nameof(offset), "seed exceeds the data block");
        values.CopyTo(block, offset);
    }

    public void SeedDataBlock(int db, int offset, ushort value)
        => SeedDataBlock(db, offset, (byte)(value >> 8), (byte)(value & 0xFF));

    public void SeedFlagBit(int byteOffset, int bit, bool value) => SeedBit(_flags, byteOffset, bit, value);
    public void SeedInputBit(int byteOffset, int bit, bool value) => SeedBit(_inputs, byteOffset, bit, value);
    public void SeedOutputBit(int byteOffset, int bit, bool value) => SeedBit(_outputs, byteOffset, bit, value);

    private static void SeedBit(byte[] area, int byteOffset, int bit, bool value)
    {
        if (value) area[byteOffset] |= (byte)(1 << bit);
        else area[byteOffset] &= (byte)~(1 << bit);
    }
}

/// <summary>
/// 把 Fetch/Write 请求帧变成响应帧。纯函数：给定请求与内存模型返回响应字节，
/// 不碰套接字。这样同一份逻辑能被 TCP 从站、单测与黄金帧校验共用——
/// 与 <c>S7SlaveHandler</c> 是同一种分层。
///
/// 返回 <c>null</c> 表示「按官方例外直接断链」：M/I/Q 的 WRITE 越界时 PLC 不回错误码，
/// 而是把 TCP 连接拆掉。用例要能验到这条，所以它必须是返回值而不是异常。
/// </summary>
public static class FetchWriteSlaveHandler
{
    public static byte[]? Handle(FetchWriteSlaveModel model, ReadOnlySpan<byte> request)
    {
        if (request.Length < FetchWriteConstants.HeaderLength)
            throw DriverException.ProtocolError("siemens-fetch-write", "slave",
                $"request is {request.Length} bytes, shorter than the 16-byte header");

        if (request[0] != FetchWriteConstants.SystemId0 || request[1] != FetchWriteConstants.SystemId1)
            throw DriverException.ProtocolError("siemens-fetch-write", "slave",
                $"request does not start with \"S5\" (got 0x{request[0]:x2} 0x{request[1]:x2})");

        if (request[2] != FetchWriteConstants.HeaderLengthField ||
            request[3] != FetchWriteConstants.OpCodeId ||
            request[4] != FetchWriteConstants.OpCodeLength ||
            request[6] != FetchWriteConstants.OrgField ||
            request[7] != FetchWriteConstants.OrgFieldLength ||
            request[14] != FetchWriteConstants.EmptyField ||
            request[15] != FetchWriteConstants.RequestEmptyLength)
        {
            throw DriverException.ProtocolError("siemens-fetch-write", "slave",
                "request header does not match the FETCH/WRITE structure");
        }

        var op = request[5];
        if (op is not (FetchWriteConstants.OpFetch or FetchWriteConstants.OpWrite))
            throw DriverException.ProtocolError("siemens-fetch-write", "slave",
                $"unexpected OP code 0x{op:x2}; expected 0x05 (FETCH) or 0x03 (WRITE)");

        Interlocked.Increment(ref model.RequestCount);

        var org = request[8];
        var db = request[9];
        var startField = BinaryPrimitives.ReadUInt16BigEndian(request.Slice(10, 2));
        var lengthField = BinaryPrimitives.ReadUInt16BigEndian(request.Slice(12, 2));

        model.LastOrg = org;
        model.LastLengthField = lengthField;

        // 长度字段的单位随区而变：DB 是字，M/I/Q 是字节。
        var byteCount = org == FetchWriteConstants.OrgDb ? lengthField * 2 : lengthField;

        // 起始地址的单位同样随区而变：DB 是 DW 字号，M/I/Q 是字节号。
        var byteStart = org == FetchWriteConstants.OrgDb ? startField * 2 : startField;

        if (org is not (FetchWriteConstants.OrgDb or FetchWriteConstants.OrgM
                        or FetchWriteConstants.OrgI or FetchWriteConstants.OrgQ))
        {
            return Response(op, FetchWriteConstants.ErrInvalidOrg, ReadOnlySpan<byte>.Empty);
        }

        if (!model.TryArea(org, db, out var memory))
        {
            // 官方错误码 2：请求的块不存在（DB 没装载）。
            return Response(op, FetchWriteConstants.ErrBlockMissing, ReadOnlySpan<byte>.Empty);
        }

        if (byteStart + byteCount > memory.Length)
        {
            // 官方明示例外：M/I/Q 的 WRITE 越界时 PLC 不回错误码，直接断 TCP。
            if (op == FetchWriteConstants.OpWrite && org != FetchWriteConstants.OrgDb)
                return null;

            return Response(op, FetchWriteConstants.ErrBlockTooSmall, ReadOnlySpan<byte>.Empty);
        }

        if (op == FetchWriteConstants.OpFetch)
            return Response(op, FetchWriteConstants.ErrOk, memory.AsSpan(byteStart, byteCount));

        // WRITE：数据段从偏移 16 起。
        if (request.Length < FetchWriteConstants.HeaderLength + byteCount)
            throw DriverException.ProtocolError("siemens-fetch-write", "slave",
                $"WRITE declares {byteCount} data byte(s) but the frame carries " +
                $"{request.Length - FetchWriteConstants.HeaderLength}");

        request.Slice(FetchWriteConstants.HeaderLength, byteCount).CopyTo(memory.AsSpan(byteStart, byteCount));
        return Response(op, FetchWriteConstants.ErrOk, ReadOnlySpan<byte>.Empty);
    }

    /// <summary>组响应帧：16 字节头 + 可选数据段。</summary>
    private static byte[] Response(byte requestOp, byte error, ReadOnlySpan<byte> data)
    {
        var frame = new byte[FetchWriteConstants.HeaderLength + data.Length];

        frame[0] = FetchWriteConstants.SystemId0;
        frame[1] = FetchWriteConstants.SystemId1;
        frame[2] = FetchWriteConstants.HeaderLengthField;
        frame[3] = FetchWriteConstants.OpCodeId;
        frame[4] = FetchWriteConstants.OpCodeLength;
        frame[5] = requestOp == FetchWriteConstants.OpFetch
            ? FetchWriteConstants.OpFetchAck
            : FetchWriteConstants.OpWriteAck;
        frame[6] = FetchWriteConstants.AckField;
        frame[7] = FetchWriteConstants.AckFieldLength;
        frame[8] = error;
        frame[9] = FetchWriteConstants.EmptyField;
        frame[10] = FetchWriteConstants.ResponseEmptyLength;
        // 偏移 11–15 官方原文是 "free"，留 0。

        data.CopyTo(frame.AsSpan(FetchWriteConstants.HeaderLength));
        return frame;
    }
}

/// <summary>
/// TCP 从站：16 字节定长头 + 按请求推导的数据段。
///
/// 一条连接上一次只服务一个请求，与真实 CPU 的行为一致（Fetch/Write 是严格一问一答，
/// 帧里没有序号，并发即错位）。这样用例里「发一帧、读一帧」的推理才成立。
/// </summary>
public sealed class FetchWriteTcpSlaveServer : IAsyncDisposable
{
    private readonly TcpListener _listener;
    private readonly FetchWriteSlaveModel _model;
    private readonly CancellationTokenSource _cts = new();
    private readonly List<Task> _clients = new();
    private Task? _acceptLoop;
    private int _closed;

    public FetchWriteTcpSlaveServer(IPAddress address, int port, FetchWriteSlaveModel model)
    {
        _listener = new TcpListener(address, port);
        _model = model;
    }

    public FetchWriteSlaveModel Model => _model;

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
            var header = new byte[FetchWriteConstants.HeaderLength];

            while (!ct.IsCancellationRequested)
            {
                var frame = await ReadFrameAsync(stream, header, ct).ConfigureAwait(false);
                if (frame is null) return;

                byte[]? response;
                try
                {
                    response = FetchWriteSlaveHandler.Handle(_model, frame);
                }
                catch (DriverException)
                {
                    // 坏帧不改协议状态：丢掉这一条，连接继续。
                    continue;
                }

                // null = 官方例外：M/I/Q 的 WRITE 越界，PLC 直接断链。
                if (response is null) return;

                await stream.WriteAsync(response, ct).ConfigureAwait(false);
            }
        }
    }

    /// <summary>
    /// 读一条完整请求：先读 16 字节头，再按头里的区与长度字段推导数据段长度。
    /// 只有 WRITE 带数据段；FETCH 读完头就是一整帧。
    /// </summary>
    private static async Task<byte[]?> ReadFrameAsync(
        NetworkStream stream, byte[] header, CancellationToken ct)
    {
        var read = 0;
        while (read < header.Length)
        {
            var n = await stream.ReadAsync(header.AsMemory(read), ct).ConfigureAwait(false);
            if (n == 0) return null;
            read += n;
        }

        if (header[0] != FetchWriteConstants.SystemId0 || header[1] != FetchWriteConstants.SystemId1)
            return null;

        var dataBytes = 0;
        if (header[5] == FetchWriteConstants.OpWrite)
        {
            var lengthField = BinaryPrimitives.ReadUInt16BigEndian(header.AsSpan(12, 2));
            dataBytes = header[8] == FetchWriteConstants.OrgDb ? lengthField * 2 : lengthField;
        }

        if (dataBytes == 0) return header;

        var frame = new byte[header.Length + dataBytes];
        header.CopyTo(frame, 0);
        await stream.ReadExactlyAsync(frame.AsMemory(header.Length), ct).ConfigureAwait(false);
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
