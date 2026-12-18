using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>协议名解析出的「厂商表 + 线上编码 + 帧代际」。</summary>
public readonly record struct McDialect(
    McProfile Profile, McEncoding Encoding, McFrameKind Frame = McFrameKind.Qna3E)
{
    /// <summary>反查协议名（注册表与错误消息用）。</summary>
    public string Protocol => McProtocols.ToProtocol(this);
}

/// <summary>
/// MC 3E 的协议名 → (软元件表, 编码)。
///
/// 协议名是通道的声明：一个端口属于哪家 PLC、说二进制还是 ASCII，全由它决定。
/// 编码已在 <see cref="McCodecs"/> 里拆开，这里把「厂商」也放到同一层解析——
/// 工厂只按名字注册，不从地址或首字节去猜厂商（猜错会让整张点表读成错的区）。
/// </summary>
public static class McProtocols
{
    public const string MitsubishiBinary = "mitsubishi-mc-3e";
    public const string MitsubishiAscii = "mitsubishi-mc-3e-ascii";
    public const string KeyenceBinary = "keyence-mc-3e";
    public const string KeyenceAscii = "keyence-mc-3e-ascii";
    public const string PanasonicBinary = "panasonic-mc-3e";

    /// <summary>A 兼容 1E 二进制（A 系列世代；没有长度字段、软元件码 2 字节）。</summary>
    public const string MitsubishiA1e = "mitsubishi-a1e";

    /// <summary>
    /// A 兼容 1E ASCII（同一代帧的文本形态；没有长度字段、没有 STX/ETX，软元件码在号之前）。
    /// 帧结构与 3E ASCII 不同，见 <see cref="Mc1eAsciiCodec"/>。
    /// </summary>
    public const string MitsubishiA1eAscii = "mitsubishi-a1e-ascii";

    /// <summary>
    /// 计算机链接 1C 帧（串行；ASCII 控制码 + 和校验，没有长度字段、没有副头）。
    /// 只有 format 1 与串口两种形态，见 <see cref="Mc1cConstants"/>。
    /// </summary>
    public const string Mitsubishi1c = "mitsubishi-1c";

    /// <summary>
    /// 汇川计算机链接（H1U/H2U/H3U 串行从站）。与 <see cref="Mitsubishi1c"/> 同一套帧体，
    /// 差异是软元件表（<c>X/Y</c> 八进制、位 <c>T/C</c> 用裸字母）、站号 <c>00</c>–<c>0F</c>
    /// 与缺省格式 4，见 <see cref="Mc1cProfiles.Inovance"/>。
    /// </summary>
    public const string InovanceComputerLink = "inovance-computer-link";

    /// <summary>
    /// iQ-R 的 4E 二进制帧（副头带序号、设备号 4 字节、设备码 2 字节、子命令 <c>0002/0003</c>）。
    /// 本实现是 iQ-R 方言；Q/L 的 4E（子命令 <c>0000/0001</c>、3 字节设备号 + 1 字节码）不支持。
    /// </summary>
    public const string MitsubishiMc4e = "mitsubishi-mc-4e";

    private static readonly (string Protocol, McDialect Dialect)[] Table =
    {
        (MitsubishiBinary, new McDialect(McProfiles.Melsec, McEncoding.Binary)),
        (MitsubishiAscii, new McDialect(McProfiles.Melsec, McEncoding.Ascii)),
        (KeyenceBinary, new McDialect(McProfiles.Keyence, McEncoding.Binary)),
        (KeyenceAscii, new McDialect(McProfiles.Keyence, McEncoding.Ascii)),
        (PanasonicBinary, new McDialect(McProfiles.Panasonic, McEncoding.Binary)),
        (MitsubishiA1e, new McDialect(Mc1eProfiles.Melsec, McEncoding.Binary, McFrameKind.A1E)),
        (MitsubishiA1eAscii, new McDialect(Mc1eProfiles.Melsec, McEncoding.Ascii, McFrameKind.A1E)),
        (Mitsubishi1c, new McDialect(Mc1cProfiles.Melsec.Profile, McEncoding.Binary, McFrameKind.Mc1C)),
        (InovanceComputerLink, new McDialect(Mc1cProfiles.Inovance.Profile, McEncoding.Binary, McFrameKind.Mc1C)),
        (MitsubishiMc4e, new McDialect(McProfiles.Melsec, McEncoding.Binary, McFrameKind.R4E)),
    };

    /// <summary>注册名，顺序固定（契约用例按它断言存在性）。</summary>
    public static IReadOnlyList<string> Names { get; } = Table.Select(t => t.Protocol).ToArray();

    /// <summary>
    /// 解析协议名。空名按三菱二进制——驱动单测直接构造通道时没有协议名的常态；
    /// 未知名（包括装配错的别的协议）抛 <see cref="ErrorKind.Unsupported"/>，
    /// 不猜厂商、不猜编码。
    /// </summary>
    public static McDialect Resolve(string? protocol)
    {
        if (string.IsNullOrWhiteSpace(protocol))
            return new McDialect(McProfiles.Melsec, McEncoding.Binary);

        if (TryResolve(protocol, out var dialect)) return dialect;

        throw new DriverException(ErrorKind.Unsupported, protocol, "open",
            $"protocol '{protocol}' is not an MC dialect; supported: {string.Join(", ", Names)}");
    }

    /// <summary>协议名 → 方言；不是本族协议名返回 false（供编码层做兼容查询）。</summary>
    public static bool TryResolve(string? protocol, out McDialect dialect)
    {
        dialect = default;
        if (string.IsNullOrWhiteSpace(protocol)) return false;

        foreach (var (name, known) in Table)
        {
            if (!string.Equals(name, protocol, StringComparison.Ordinal)) continue;
            dialect = known;
            return true;
        }

        return false;
    }

    /// <summary>
    /// 方言 → 协议名。帧代际也参与匹配：1E 的软元件表与二进制 3E 的编码值相同，
    /// 只按「表 + 编码」找会把 1E 错认成 <c>mitsubishi-mc-3e</c>。
    /// </summary>
    public static string ToProtocol(McDialect dialect)
    {
        foreach (var (name, known) in Table)
            if (ReferenceEquals(known.Profile, dialect.Profile) &&
                known.Encoding == dialect.Encoding &&
                known.Frame == dialect.Frame)
                return name;

        throw new DriverException(ErrorKind.Unsupported, dialect.Profile.Name, "open",
            $"{dialect.Profile.Name} MC has no {dialect.Encoding}/{dialect.Frame} dialect; " +
            $"supported: {string.Join(", ", Names)}");
    }

    /// <summary>
    /// 表 + 编码 → **3E** 协议名（既有的厂商 × 编码调用点用）。
    /// 1E 只能走 <see cref="ToProtocol(McDialect)"/>：它的编码也是 Binary，按二元组找会撞车。
    /// </summary>
    public static string ToProtocol(McProfile profile, McEncoding encoding)
        => ToProtocol(new McDialect(profile, encoding, McFrameKind.Qna3E));
}
