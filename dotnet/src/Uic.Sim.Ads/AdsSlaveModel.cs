using System.Buffers.Binary;
using System.Collections.Concurrent;

namespace Uic.Sim.Ads;

/// <summary>
/// ADS 从站内存模型：符号名 → 原始值字节，以及句柄 ↔ 符号名的映射。
///
/// 与真 PLC 的语义对齐到「够用」的程度：句柄必须由 <c>GET_SYMHANDLE_BYNAME</c> 分配，
/// 按名字找不到符号返回 0x710，释放后句柄不再可读。值按**线上原始字节**保存（ADS 是
/// PLC 原生小端），由主站按点位声明的小端格式解码——从站不替主站重排字节，
/// 否则回环测试就绕过了真正的字节序路径。
/// </summary>
public sealed class AdsSlaveModel
{
    private readonly ConcurrentDictionary<string, byte[]> _symbols = new(StringComparer.Ordinal);
    private readonly ConcurrentDictionary<uint, string> _handles = new();
    private int _nextHandle = 0x0FFF;

    /// <summary>已处理的 AMS 请求数。用例据此断言「确实发过帧 / 重建了几次句柄」。</summary>
    public int RequestCount;

    public ushort AdsState { get; set; } = 5;
    public ushort DeviceState { get; set; } = 1;
    public byte Major { get; set; } = 3;
    public byte Minor { get; set; } = 1;
    public ushort Build { get; set; } = 4024;
    public string DeviceName { get; set; } = "TwinCAT";

    // ---- 故障注入点 ----

    /// <summary>接下来 N 次按句柄读返回 0x711（符号版本失效），并作废被读的句柄。</summary>
    public int InvalidateNextReads;

    /// <summary>接下来 N 条请求不回响应（模拟丢包/超时）。</summary>
    public int DropNextResponses;

    /// <summary>回完下一条响应后主动断开 TCP 连接。</summary>
    public bool CloseAfterNextResponse { get; set; }

    public void Seed(string name, ReadOnlySpan<byte> value) => _symbols[name] = value.ToArray();

    /// <summary>按 PLC 原生小端存放一个 Int32。</summary>
    public void SeedInt32(string name, int value)
    {
        var bytes = new byte[4];
        BinaryPrimitives.WriteInt32LittleEndian(bytes, value);
        _symbols[name] = bytes;
    }

    public void SeedUInt16(string name, ushort value)
    {
        var bytes = new byte[2];
        BinaryPrimitives.WriteUInt16LittleEndian(bytes, value);
        _symbols[name] = bytes;
    }

    /// <summary>按 PLC 原生小端存放一个 Float32。</summary>
    public void SeedFloat(string name, float value)
    {
        var bytes = new byte[4];
        BinaryPrimitives.WriteSingleLittleEndian(bytes, value);
        _symbols[name] = bytes;
    }

    public void SeedUInt32(string name, uint value)
    {
        var bytes = new byte[4];
        BinaryPrimitives.WriteUInt32LittleEndian(bytes, value);
        _symbols[name] = bytes;
    }

    /// <summary>BOOL 在 ADS 里按 2 字节对齐存放（线上宽度与 Int16 相同）。</summary>
    public void SeedBool(string name, bool value)
        => _symbols[name] = new[] { value ? (byte)1 : (byte)0, (byte)0 };

    public bool HasSymbol(string name) => _symbols.ContainsKey(name);

    public byte[]? ValueOf(string name)
        => _symbols.TryGetValue(name, out var value) ? value.ToArray() : null;

    public int HandleCount => _handles.Count;

    internal uint AllocateHandle(string name)
    {
        var handle = (uint)Interlocked.Increment(ref _nextHandle);
        _handles[handle] = name;
        return handle;
    }

    internal bool TryResolve(uint handle, out string name) => _handles.TryGetValue(handle, out name!);

    internal void ReleaseHandle(uint handle) => _handles.TryRemove(handle, out _);
}
