using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>协议名解析出的「厂商表 + 线上编码」。</summary>
public readonly record struct McDialect(McProfile Profile, McEncoding Encoding)
{
    /// <summary>反查协议名（注册表与错误消息用）。</summary>
    public string Protocol => McProtocols.ToProtocol(Profile, Encoding);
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

    private static readonly (string Protocol, McDialect Dialect)[] Table =
    {
        (MitsubishiBinary, new McDialect(McProfiles.Melsec, McEncoding.Binary)),
        (MitsubishiAscii, new McDialect(McProfiles.Melsec, McEncoding.Ascii)),
        (KeyenceBinary, new McDialect(McProfiles.Keyence, McEncoding.Binary)),
        (KeyenceAscii, new McDialect(McProfiles.Keyence, McEncoding.Ascii)),
        (PanasonicBinary, new McDialect(McProfiles.Panasonic, McEncoding.Binary)),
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
            $"protocol '{protocol}' is not an MC 3E dialect; supported: {string.Join(", ", Names)}");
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

    /// <summary>表 + 编码 → 协议名。松下没有 ASCII 形态，组合不成立时明确拒绝。</summary>
    public static string ToProtocol(McProfile profile, McEncoding encoding)
    {
        foreach (var (name, dialect) in Table)
            if (ReferenceEquals(dialect.Profile, profile) && dialect.Encoding == encoding)
                return name;

        throw new DriverException(ErrorKind.Unsupported, profile.Name, "open",
            $"{profile.Name} MC has no {encoding} dialect; supported: {string.Join(", ", Names)}");
    }
}
