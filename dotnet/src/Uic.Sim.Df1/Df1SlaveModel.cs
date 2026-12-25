using Uic.Codec.Df1;

namespace Uic.Sim.Df1;

/// <summary>
/// DF1 从站的数据表：按「文件类型 + 文件号」存**字**数组。
///
/// 为什么用字而不是字节：DF1 的寻址单位就是字（元素 × 每元素字数 + 子元素），
/// 读写的 <c>Size</c> 是字节数但总是偶数；线上低字节先。用字存储、按需拆字节，
/// 比在字节数组里手工算偏移更不容易错。
///
/// 只实现本版驱动会发的文件类型（整数/位/浮点/定时器/计数器）。种子与读取辅助供
/// 回环用例构造场景，不猜手册没写的文件布局。
/// </summary>
public sealed class Df1SlaveModel
{
    private readonly Dictionary<(Df1FileKind Kind, int File), ushort[]> _files = new();

    /// <summary>已服务的请求数（用例据此断言「同窗合帧」）。</summary>
    public int RequestCount;

    /// <summary>一个文件的字数组；不存在时按需建立。</summary>
    public ushort[] File(Df1FileKind kind, int number)
    {
        if (!_files.TryGetValue((kind, number), out var words))
        {
            words = new ushort[256];
            _files[(kind, number)] = words;
        }

        return words;
    }

    /// <summary>按字偏移写入一个种子值（元素 × 每元素字数 + 子元素）。</summary>
    public void SeedWord(Df1FileKind kind, int file, int wordOffset, ushort value)
        => File(kind, file)[wordOffset] = value;

    /// <summary>按元素 + 子元素写入（定时器/计数器的 <c>.PRE</c> 等）。</summary>
    public void SeedElement(Df1FileKind kind, int file, int element, int subElement, ushort value)
        => SeedWord(kind, file, element * WordsPerElement(kind) + subElement, value);

    public ushort WordAt(Df1FileKind kind, int file, int wordOffset) => File(kind, file)[wordOffset];

    /// <summary>读一段字；越界或空窗由调用方先判，这里只负责搬运。</summary>
    public ushort[] ReadWords(Df1FileKind kind, int file, int wordOffset, int count)
    {
        var words = File(kind, file);
        var result = new ushort[count];
        Array.Copy(words, wordOffset, result, 0, count);
        return result;
    }

    /// <summary>写一段字。</summary>
    public void WriteWords(Df1FileKind kind, int file, int wordOffset, ReadOnlySpan<ushort> words)
    {
        var target = File(kind, file);
        for (var i = 0; i < words.Length; i++) target[wordOffset + i] = words[i];
    }

    /// <summary>一个元素占几个字（p.13-12/13-13：定时器/计数器 3 字，浮点 2 字）。</summary>
    public static int WordsPerElement(Df1FileKind kind) => kind switch
    {
        Df1FileKind.Float => 2,
        Df1FileKind.Timer or Df1FileKind.Counter => 3,
        _ => 1,
    };
}
