using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// MC (MELSEC Communication) 3E 二进制帧的常量：副头部、命令、子命令、批量上限、
/// 默认站参数。
///
/// 3E 帧是「9 字节固定头 + 命令区」：先按头里的请求数据长度算出整帧长度，
/// 再一次性收发。没有握手、没有事务号——每次请求独立，因此对端乱序响应
/// 不会像 Modbus 那样需要事务号校验。
/// </summary>
public static class McConstants
{
    // 副头部：请求 0x5000，响应 0xD0。
    public const byte RequestSubheader0 = 0x50;
    public const byte RequestSubheader1 = 0x00;
    public const byte ResponseSubheader0 = 0xD0;
    public const byte ResponseSubheader1 = 0x00;

    // 命令：0x0401 批量读，0x1401 批量写。
    public const ushort CommandBatchRead = 0x0401;
    public const ushort CommandBatchWrite = 0x1401;

    // 子命令：0x0000 字单位，0x0001 位单位。
    public const ushort SubcommandWord = 0x0000;
    public const ushort SubcommandBit = 0x0001;

    /// <summary>默认站参数：网络号 0 / PC 号 0xFF（本机）/ I/O 号 0x03FF / 站号 0。</summary>
    public const byte DefaultNetwork = 0x00;
    public const byte DefaultPc = 0xFF;
    public const ushort DefaultIoModule = 0x03FF;
    public const byte DefaultStation = 0x00;

    /// <summary>默认监视定时器：0x0010，单位 250 ms（= 4 s）。真实超时仍由传输层决定。</summary>
    public const ushort DefaultMonitorTimer = 0x0010;

    // 批量上限：本版取跨型号的保守子集，超限切窗，不做「尽量塞满」的赌博。
    public const int MaxReadWords = 480;
    public const int MaxReadBits = 3584;
    public const int MaxWriteWords = 480;
    public const int MaxWriteBits = 3584;

    /// <summary>头固定部分长度（9 字节）：副头 2 + 网络/PC/I/O/站 5 + 数据长度 2。</summary>
    public const int HeaderLength = 9;

    /// <summary>命令区里「软元件号 3 字节 + 软元件代码 1 字节 + 点数 2 字节」的固定长度。</summary>
    public const int DeviceAreaLength = 6;
}
