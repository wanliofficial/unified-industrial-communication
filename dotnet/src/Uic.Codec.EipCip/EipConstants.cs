namespace Uic.Codec.EipCip;

/// <summary>
/// EtherNet/IP 封装层与 CIP 的固定量。集中在这里，避免命令字、端口、上限散落在封装、
/// 会话、驱动三处各写一份——任一处写错，其余两处都不会替它纠正。
/// </summary>
public static class EipConstants
{
    // 封装命令字（§2.1）。ListIdentity 用于探测，Register/UnRegister 管会话，
    // SendRRData 是 Class 3 unconnected 显式信息的主承载，SendUnitData 留给 Class 1（本版不用）。
    public const ushort CmdListIdentity = 0x0063;
    public const ushort CmdRegisterSession = 0x0065;
    public const ushort CmdUnRegisterSession = 0x0066;
    public const ushort CmdSendRRData = 0x006F;
    public const ushort CmdSendUnitData = 0x0070;

    /// <summary>封装头固定 24 字节，不含命令专属数据。</summary>
    public const int HeaderSize = 24;

    /// <summary>Register Session 命令数据的固定长度：协议版本 2B + 选项标志 2B。</summary>
    public const int RegisterDataSize = 4;

    public const int DefaultTcpPort = 44818;
    public const int DefaultUdpPort = 2222;

    /// <summary>Register Session 请求/响应的协议版本（§2.1）。</summary>
    public const ushort ProtocolVersion = 1;

    /// <summary>SendRRData 命令数据里的超时字段（秒），与 pycomm3 的 10 一致。</summary>
    public const ushort SendRRDataTimeout = 10;

    /// <summary>SendRRData 的 Unconnected Data Item 类型码（0x00B2；0x00B1 是 Connected）。</summary>
    public const ushort UnconnectedDataItem = 0x00B2;

    /// <summary>驱动侧单次读/写元素上限（保守值）；实现期按真机缓冲校正。</summary>
    public const int MaxReadElements = 500;
    public const int MaxWriteElements = 500;

    /// <summary>协议名，用于 <see cref="Uic.Driver.DriverException"/> 的 Protocol 字段。</summary>
    public const string ProtocolName = "ethernet-ip-cip";
}