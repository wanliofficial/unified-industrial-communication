namespace Uic.Codec.Mitsubishi;

/// <summary>
/// MC 的两种线上编码。帧结构、命令、端码完全一致，差别只在「字节还是十六进制文本」：
/// 二进制帧头以字节计、长度以字节计；ASCII 帧头以字符计、长度以字符计。
///
/// 编码与帧代际是**两个正交的维度**：3E 有二进制/ASCII 两种（<c>mitsubishi-mc-3e</c> /
/// <c>-ascii</c>），A 兼容 1E 也有二进制/ASCII 两种（<c>mitsubishi-a1e</c> /
/// <c>mitsubishi-a1e-ascii</c>）。所以本枚举只表示「字节 / 文本」，不表示帧代际；
/// 具体是 3E 还是 1E 由 <see cref="McFrameKind"/> 决定（见 <see cref="McDialect"/>）。
/// 计算机链接 1C 是第三类形态（<c>ENQ</c>/<c>ACK</c>/<c>STX</c>/<c>ETX</c> + 和校验），
/// 走自己的 codec，不塞进这个枚举。
/// </summary>
public enum McEncoding
{
    /// <summary>二进制（3E 或 1E 视帧代际而定）。</summary>
    Binary = 0,

    /// <summary>ASCII 文本（3E 或 1E 视帧代际而定）。</summary>
    Ascii = 1,
}

/// <summary>
/// 编码策略：把「读一窗 / 写一帧」的语义请求翻成线上字节，再把回包翻回
/// **二进制规范字节**。
///
/// 为什么把差异收在这一层：两种编码的命令、子命令、软元件号、点数、端码语义
/// 完全相同，只有「文本 ↔ 字节」的表示不同。让驱动按编码分支会把这套区别
/// 抄进窗口切分、逐点解码、写-改-写三处；收进 codec 后，驱动仍然只面对
/// 二进制规范字节（字小端、位 2 点/字节），解码路径零改动。
///
/// 接口只暴露驱动真正需要的东西：组帧、回包长度探测、回包解析。窗口上限、
/// 端码分类、字节序这些共用规则仍由 <see cref="McConstants"/>/<see cref="McEndCode"/>/
/// <see cref="McWords"/> 提供，不在两种编码里各写一份。
/// </summary>
public interface IMcCodec
{
    McEncoding Encoding { get; }

    /// <summary>错误消息里标识编码的协议名（<c>mc-3e</c> / <c>mc-3e-ascii</c>）。</summary>
    string Protocol { get; }

    /// <summary>先读多少字节才能算出整帧长度：二进制 9，ASCII 18（长度字段在字符 14..17），1E 2。</summary>
    int HeaderLength { get; }

    /// <summary>
    /// 每帧点数上限。3E 取跨型号的保守子集（字 480 / 位 3584）；
    /// 1E 的点数字段只有 1 字节，所以四项都是 256。驱动按它切窗、按它拒绝超长单点。
    /// </summary>
    int MaxReadWords { get; }

    int MaxReadBits { get; }

    int MaxWriteWords { get; }

    int MaxWriteBits { get; }

    /// <summary>
    /// 一次请求在**线上**占多少数据字符（不是二进制规范字节）。
    ///
    /// 二进制编码返回字节数；ASCII 编码（3E/1E/1C）返回字符数：位 1 字符/点、字 4 字符/点。
    /// 1E ASCII 的位读还会把奇数点补齐成偶数个字符（手册 p.403），这里一并返回补齐后的值。
    /// 1C 的回包没有长度字段，<c>STX</c> 形态的剩余字节数只能用这个值算；3E 的
    /// <see cref="ResponseBodyLength"/> 走头里的长度字段，1E 的走「结束码 + 点数」，此值只用于后续长度校验。
    /// </summary>
    int WireDataLength(int count, bool bits);

    byte[] BuildRead(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        string? protocol = null);

    /// <summary>
    /// 组写帧。<paramref name="data"/> 是二进制规范字节（字按 MC 线上小端、位按
    /// 2 点/字节），由驱动用 <see cref="McWords"/> 排好；本层只负责表示转换。
    /// <paramref name="protocol"/> 让错误消息点名言中的通道（厂商 + 编码）。
    /// </summary>
    byte[] BuildWrite(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        ReadOnlySpan<byte> data, string? protocol = null);

    /// <summary>
    /// 收帧计划：已读到的头之后还要读多少字节。
    ///
    /// 3E 把头里的长度字段原样返回（<paramref name="expectedDataBytes"/> 只用于后续校验）；
    /// **1E 没有长度字段**，只能按「结束码 + 请求点数」推算——先看结束码：
    /// 非零时数据一个都不发（<c>5BH</c> 例外，它后面跟 1 字节异常码），
    /// 为零时才按 <paramref name="expectedDataBytes"/> 读。这条公式写错的表现是
    /// 「把结束码当长度低字节」，一次就会把后面的字节流全部错位。
    /// </summary>
    int ResponseBodyLength(
        ReadOnlySpan<byte> header, int expectedDataBytes, string? protocol = null);

    /// <summary>解析读响应，返回二进制规范字节（与二进制编码的数据完全一致）。</summary>
    byte[] ParseRead(ReadOnlySpan<byte> frame, int count, bool bits, string? protocol = null);

    McEndResult ParseWrite(ReadOnlySpan<byte> frame, string? protocol = null);
}

/// <summary>编码 → 3E codec 实例。无状态，按编码固定复用。1E 用 <see cref="Mc1eCodecs"/>。</summary>
public static class McCodecs
{
    public static IMcCodec For(McEncoding encoding) => encoding switch
    {
        McEncoding.Ascii => McAsciiCodec.Instance,
        _ => McBinaryCodec.Instance,
    };

    /// <summary>
    /// 协议名 → 编码；不是本族的协议名返回 <c>null</c>。
    /// 厂商表由 <see cref="McProtocols"/> 决定，这里只回答「说哪种编码」。
    /// </summary>
    public static McEncoding? FromProtocol(string protocol)
        => McProtocols.TryResolve(protocol, out var dialect) ? dialect.Encoding : null;

    /// <summary>
    /// 编码 → 三菱协议名。厂商不同则协议名不同，新代码请用
    /// <see cref="McProtocols.ToProtocol(McProfile, McEncoding)"/>；本方法保留给只关心
    /// 编码的既有用例与默认三菱场景。
    /// </summary>
    public static string ToProtocol(McEncoding encoding)
        => McProtocols.ToProtocol(McProfiles.Melsec, encoding);
}
