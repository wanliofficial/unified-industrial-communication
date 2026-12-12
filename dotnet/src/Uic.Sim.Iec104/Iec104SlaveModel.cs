using System.Buffers.Binary;
using System.Collections.Concurrent;
using Uic.Codec.Iec104;

namespace Uic.Sim.Iec104;

/// <summary>从站内存里的一个点位：TypeID + 去掉 IOA 后的定长信息体字节。</summary>
internal readonly record struct Iec104SlavePoint(byte TypeId, byte[] Info);

/// <summary>
/// IEC 104 从站内存模型：按 IOA 保存点位，总召唤时按 IOA 升序回一批 I 帧。
///
/// 只保存「TypeID + 信息体」而不是业务值：信息体里已经含质量位（SIQ/QDS），
/// 从站回放时原样发出，回环测试才能同时钉住值解码与质量映射；若在这里先归一成
/// double 再编码，质量位会在两层编解码之间被抹平，「坏质量」用例就失去了意义。
///
/// 计数器用普通字段、由服务器以 <see cref="System.Threading.Interlocked"/> 递增：
/// 与 FINS 从站一致，模型只承载状态，并发原语留在适配器一侧。
/// </summary>
public sealed class Iec104SlaveModel
{
    private readonly ConcurrentDictionary<int, Iec104SlavePoint> _points = new();

    /// <summary>响应里回显的公共地址 CA；默认 1，与驱动默认探活地址一致。</summary>
    public ushort CommonAddress { get; set; } = 1;

    /// <summary>收到的 STARTDT act 次数。重连用例据此断言「确实重新启动了数据传输」。</summary>
    public int StartDtCount;

    /// <summary>收到的总召唤（TypeID 100）次数。</summary>
    public int InterrogationCount;

    /// <summary>已写出的 I 帧总数（含总召唤激活确认）。</summary>
    public int SentIFrameCount;

    /// <summary>最近一次收到的 S 帧里的 N(R)：驱动只确认它真正读到的 I 帧。</summary>
    public int LastAckReceiveSequence;

    /// <summary>回完下一条请求后主动断开 TCP 连接（重连用例的故障注入）。</summary>
    public bool CloseAfterNextResponse { get; set; }

    public int PointCount => _points.Count;

    /// <summary>单点信息（M_SP_NA_1，type 1）：SIQ = 质量位 | SPI。</summary>
    public void SeedSinglePoint(int ioa, bool on, byte quality = 0) =>
        _points[ioa] = new Iec104SlavePoint(
            Iec104Constants.TypeSinglePoint,
            new[] { (byte)((quality & 0xF0) | (on ? Iec104Constants.SinglePointValue : 0)) });

    /// <summary>归一化测量值（M_ME_NA_1，type 9）：int16 小端 + QDS。</summary>
    public void SeedMeasuredNormalized(int ioa, short value, byte quality = 0)
    {
        var info = new byte[3];
        BinaryPrimitives.WriteInt16LittleEndian(info, value);
        info[2] = (byte)(quality & 0xF0);
        _points[ioa] = new Iec104SlavePoint(Iec104Constants.TypeMeasuredNormalized, info);
    }

    /// <summary>短浮点测量值（M_ME_NC_1，type 13）：float32 小端 + QDS。</summary>
    public void SeedMeasuredFloat(int ioa, float value, byte quality = 0)
    {
        var info = new byte[5];
        BinaryPrimitives.WriteUInt32LittleEndian(info, BitConverter.SingleToUInt32Bits(value));
        info[4] = (byte)(quality & 0xF0);
        _points[ioa] = new Iec104SlavePoint(Iec104Constants.TypeMeasuredFloat, info);
    }

    public void ClearPoints() => _points.Clear();

    /// <summary>按 IOA 升序取快照：总召唤必须按地址顺序回放，乱序会让数组读越界。</summary>
    internal IReadOnlyList<(int Ioa, Iec104SlavePoint Point)> Snapshot() =>
        _points.OrderBy(kv => kv.Key).Select(kv => (kv.Key, kv.Value)).ToArray();
}
