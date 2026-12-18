using System.Collections.Concurrent;

namespace Uic.Sim.HostLink;

/// <summary>
/// Host Link 从站内存模型：按「区名 + 字地址」保存 16 位 word，位访问读写同一块 word 的某一位。
///
/// 区名而不是 area code 作键：FA（FINS 命令）用 area code 寻址，C-mode 用 RR/RD 命令寻址，
/// 但两者指向的是同一片 PLC 内存。若按各自命令分开存，「FA 写、C-mode 读」这种跨命令
/// 回环就会读到两个互不相干的值，测试也就抓不到「两种负载映射到同一地址」的错。
/// </summary>
public sealed class HostLinkSlaveModel
{
    private readonly ConcurrentDictionary<(string Area, int Word), ushort> _words = new();

    /// <summary>本从站应答的单元号 0..31；与请求单元号不一致的帧一律沉默。</summary>
    public byte Unit { get; init; }

    /// <summary>已处理的请求数。用例据此断言确实发过帧。</summary>
    public int RequestCount;

    /// <summary>非空时所有响应都返回该结束码且不带数据（FA 用 2 字节、C-mode 取低字节）。</summary>
    public ushort? ForcedEndCode { get; set; }

    /// <summary>接下来 N 条请求不响应（模拟丢帧 / 超时）。</summary>
    public int DropNextResponses;

    public void Seed(string area, int word, ushort value) => _words[(Normalize(area), word)] = value;

    public void SeedBit(string area, int word, int bit, bool value)
    {
        var mask = (ushort)(1 << bit);
        _words.AddOrUpdate(
            (Normalize(area), word),
            _ => value ? mask : (ushort)0,
            (_, current) => value ? (ushort)(current | mask) : (ushort)(current & ~mask));
    }

    public ushort WordAt(string area, int word) =>
        _words.TryGetValue((Normalize(area), word), out var value) ? value : (ushort)0;

    public bool BitAt(string area, int word, int bit) => (WordAt(area, word) & (1 << bit)) != 0;

    internal void SetWord(string area, int word, ushort value) => _words[(Normalize(area), word)] = value;

    internal void SetBit(string area, int word, int bit, bool value)
    {
        var mask = (ushort)(1 << bit);
        _words.AddOrUpdate(
            (Normalize(area), word),
            _ => value ? mask : (ushort)0,
            (_, current) => value ? (ushort)(current | mask) : (ushort)(current & ~mask));
    }

    private static string Normalize(string area) => area.Trim().ToUpperInvariant();
}
