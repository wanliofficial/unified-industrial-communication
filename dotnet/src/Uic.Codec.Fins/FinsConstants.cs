namespace Uic.Codec.Fins;

/// <summary>
/// FINS 的固定字段与容量上限。
///
/// 这里只放「协议本身规定」的数：服务码、报文长度上限、默认端口。
/// 内存区代码属于寻址语义，集中放在 <see cref="FinsAddress"/> 的区表里，
/// 避免出现「常量类一半是协议、一半是业务映射」的双重事实来源。
/// </summary>
public static class FinsConstants
{
    /// <summary>MRC：内存区命令的主请求码。</summary>
    public const byte MainRequestMemoryArea = 0x01;

    /// <summary>SRC：内存区读。</summary>
    public const byte SubRequestMemoryAreaRead = 0x01;

    /// <summary>SRC：内存区写。</summary>
    public const byte SubRequestMemoryAreaWrite = 0x02;

    /// <summary>FINS 头固定长度：ICF..SID 共 10 字节；其后紧跟 2 字节 MRC/SRC。</summary>
    public const int HeaderLength = 10;

    /// <summary>命令码长度（MRC + SRC）。</summary>
    public const int CommandLength = 2;

    /// <summary>0101/0102 参数区长度：area code 1 + word address 2 + bit 1 + count 2。</summary>
    public const int MemoryAreaParameterLength = 6;

    /// <summary>默认 TCP/UDP 端口（W421/W342 现场约定）。</summary>
    public const int DefaultPort = 9600;

    /// <summary>单条 FINS 报文上限；读窗口按它折算 word/bit 数量。</summary>
    public const int MaxMessageBytes = 1016;

    /// <summary>单个 0101 读窗口最多 499 个 word（1016 − 12 头 − 6 参数 = 998 字节）。</summary>
    public const int MaxReadWords = 499;

    /// <summary>bit mode 一个 bit 一个 byte，单窗口最多 998 点。</summary>
    public const int MaxReadBits = 998;

    /// <summary>FINS 地址字段是 16 位，字/位地址共用这一上限。</summary>
    public const int MaxAddress = 0xFFFF;
}
