using System.Globalization;
using Uic.Driver;

namespace Uic.Codec.Df1;

/// <summary>
/// DF1 的文件类型码（p.7-17）。只收 SLC 家族 `0F/A2` 三地址命令实际能寻址的五种：
/// 整数、位、浮点、定时器、计数器。手册同页还列了 status/control/string/ASCII/BCD 与
/// I/O 槽位地址（`8B`/`8C`），本版明确拒绝——它们的元素布局各不相同，没有手册之外的
/// 证据就不猜。
/// </summary>
public enum Df1FileKind
{
    Integer,
    Bit,
    Float,
    Timer,
    Counter,
}

/// <summary>
/// SLC 的 <c>file:element[/bit|.sub]</c> 地址。
///
/// 与 Modbus 的 <c>file:</c> 方言不是一回事：那是「文件号 + 记录号」，这里是
/// 「数据文件号 + 元素号 + 子元素」，且文件类型码由字母（<c>N/B/F/T/C</c>）决定。
/// 解析结果只保留**十进制数字**：窗口切分、组帧、切片解码都面对数字，字母的语义到此为止。
///
/// 子元素号是**字**序号（p.13-12 的 PLC-5 表，SLC 同构）：定时器/计数器每元素 3 个字，
/// <c>0</c> 控制字、<c>1</c> 预置值（<c>.PRE</c>）、<c>2</c> 当前值（<c>.ACC</c>）。
/// 位号（<c>/5</c>）不在线上子元素字段里表达——手册没有给「位文件 + 子元素 = 位号」的
/// 定义，驱动读整字后本地取位。
/// </summary>
public sealed record Df1Address
{
    /// <summary>字母：<c>N</c> 整数、<c>B</c> 位、<c>F</c> 浮点、<c>T</c> 定时器、<c>C</c> 计数器。</summary>
    public required char Letter { get; init; }

    public required int FileNumber { get; init; }

    public required Df1FileKind Kind { get; init; }

    /// <summary>元素号（十进制）。</summary>
    public required int Element { get; init; }

    /// <summary>子元素号（字序号）：0..2；整数/位/浮点恒为 0。</summary>
    public int SubElement { get; init; }

    /// <summary>位号 0..15；<c>-1</c> 表示整字。</summary>
    public int Bit { get; init; } = -1;

    /// <summary>该文件类型一个元素的字节数（p.13-12：定时器/计数器 3 字，浮点 2 字）。</summary>
    public int ElementBytes => Kind switch
    {
        Df1FileKind.Float => 4,
        Df1FileKind.Timer or Df1FileKind.Counter => 6,
        _ => 2,
    };

    /// <summary>文件类型码（p.7-17）。</summary>
    public byte FileTypeCode => Kind switch
    {
        Df1FileKind.Integer => 0x89,
        Df1FileKind.Bit => 0x85,
        Df1FileKind.Float => 0x8A,
        Df1FileKind.Timer => 0x86,
        Df1FileKind.Counter => 0x87,
        _ => throw new ArgumentOutOfRangeException(nameof(Kind), Kind, "unknown DF1 file kind"),
    };

    /// <summary>元素内的字序号（0..2）。整数/位/浮点没有子元素，恒为 0。</summary>
    public int WordInElement => Kind switch
    {
        Df1FileKind.Float => 0,
        Df1FileKind.Timer or Df1FileKind.Counter => SubElement,
        _ => 0,
    };

    /// <summary>文件内的**字**偏移。窗口切分与写后读回都按它对齐。</summary>
    public int WordOffset => Element * (ElementBytes / 2) + WordInElement;

    /// <summary>地址的规范文本（回写配置、错误消息用）。</summary>
    public string Text
    {
        get
        {
            var text = $"{Letter}{FileNumber.ToString(CultureInfo.InvariantCulture)}:" +
                       Element.ToString(CultureInfo.InvariantCulture);

            if (Bit >= 0) text += "/" + Bit.ToString(CultureInfo.InvariantCulture);
            else if (Kind is Df1FileKind.Timer or Df1FileKind.Counter)
                text += SubElement switch { 1 => ".PRE", 2 => ".ACC", _ => "" };

            return text;
        }
    }

    /// <summary>
    /// 解析 <c>N7:0</c>、<c>B3:0/5</c>、<c>F8:0</c>、<c>T4:0.PRE</c>、<c>T4:0.ACC</c>。
    ///
    /// 文件号与元素号允许 0..65535：≥255 时线上用 <c>FF</c> + 2 字节展开（p.7-17），
    /// 所以这里不把它们卡在 254。子元素只认 0/1/2（定时器/计数器）与
    /// <c>.PRE</c>/<c>.ACC</c> 两个助记符。
    /// </summary>
    public static Df1Address Parse(string? addressName, string protocol)
    {
        var text = addressName?.Trim();
        if (string.IsNullOrEmpty(text))
            throw DriverException.Address(protocol, "encode", "addressName is required");

        var colon = text.IndexOf(':');
        if (colon < 2)
            throw DriverException.Address(protocol, "encode",
                $"cannot parse '{text}'; expected <N|B|F|T|C><file>:<element>[/bit|.PRE|.ACC]");

        var letter = char.ToUpperInvariant(text[0]);
        if (!TryKind(letter, out var kind))
            throw DriverException.Address(protocol, "encode",
                $"unsupported file type '{text[0]}' in '{text}'; " +
                "ab-df1 supports N (integer), B (bit), F (float), T (timer), C (counter)");

        if (!int.TryParse(text.AsSpan(1, colon - 1), NumberStyles.None, CultureInfo.InvariantCulture, out var file))
            throw DriverException.Address(protocol, "encode",
                $"'{text}': file number must be decimal digits 0..65535");

        if (file > 0xFFFF)
            throw DriverException.Address(protocol, "encode",
                $"'{text}': file number {file} exceeds the 16-bit expanded field (0..65535)");

        var rest = text[(colon + 1)..];
        var suffix = rest.IndexOfAny(new[] { '/', '.' });
        var elementText = suffix < 0 ? rest : rest[..suffix];

        if (!int.TryParse(elementText, NumberStyles.None, CultureInfo.InvariantCulture, out var element))
            throw DriverException.Address(protocol, "encode",
                $"'{text}': element must be decimal digits 0..65535");

        if (element > 0xFFFF)
            throw DriverException.Address(protocol, "encode",
                $"'{text}': element {element} exceeds the 16-bit expanded field (0..65535)");

        var bit = -1;
        var sub = 0;

        if (suffix >= 0)
        {
            var tail = rest[suffix..];

            if (tail[0] == '/')
            {
                if (!int.TryParse(tail.AsSpan(1), NumberStyles.None, CultureInfo.InvariantCulture, out bit) ||
                    bit is < 0 or > 15)
                    throw DriverException.Address(protocol, "encode",
                        $"'{text}': bit number must be 0..15");

                if (kind is Df1FileKind.Float or Df1FileKind.Timer or Df1FileKind.Counter)
                    throw DriverException.Address(protocol, "encode",
                        $"'{text}': {letter} files do not take a /bit suffix; " +
                        "only N and B words are bit-addressable in this version");
            }
            else
            {
                if (kind is not (Df1FileKind.Timer or Df1FileKind.Counter))
                    throw DriverException.Address(protocol, "encode",
                        $"'{text}': {letter} files have no sub-element; " +
                        "only T and C take .PRE (preset) or .ACC (accumulated)");

                var name = tail[1..].ToUpperInvariant();
                sub = name switch
                {
                    "PRE" => 1,
                    "ACC" => 2,
                    "0" => 0,
                    "1" => 1,
                    "2" => 2,
                    _ => throw DriverException.Address(protocol, "encode",
                        $"'{text}': {letter} sub-element must be 0, 1 (.PRE), or 2 (.ACC); " +
                        "status-bit names (.EN/.DN/.TT) are not defined by the DF1 manual"),
                };
            }
        }

        return new Df1Address
        {
            Letter = letter,
            FileNumber = file,
            Kind = kind,
            Element = element,
            SubElement = sub,
            Bit = bit,
        };
    }

    private static bool TryKind(char letter, out Df1FileKind kind)
    {
        switch (letter)
        {
            case 'N': kind = Df1FileKind.Integer; return true;
            case 'B': kind = Df1FileKind.Bit; return true;
            case 'F': kind = Df1FileKind.Float; return true;
            case 'T': kind = Df1FileKind.Timer; return true;
            case 'C': kind = Df1FileKind.Counter; return true;
            default: kind = default; return false;
        }
    }
}
