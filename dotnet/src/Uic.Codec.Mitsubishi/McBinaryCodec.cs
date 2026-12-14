namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 二进制 3E（<c>mitsubishi-mc-3e</c>）的编码策略：直接把 <see cref="McRead"/>/
/// <see cref="McWrite"/>/<see cref="McFrame"/> 的既有实现接上接口，不做任何表示转换。
///
/// 之所以还要这层薄包装：驱动只认 <see cref="IMcCodec"/>，二进制与 ASCII 走同一条
/// 读窗口/写帧路径；否则驱动里会长出一串「如果是 ASCII 就……」的分支。
/// </summary>
public sealed class McBinaryCodec : IMcCodec
{
    public const string ProtocolName = "mitsubishi-mc-3e";

    public static McBinaryCodec Instance { get; } = new();

    private McBinaryCodec() { }

    public McEncoding Encoding => McEncoding.Binary;

    public string Protocol => ProtocolName;

    public int HeaderLength => McConstants.HeaderLength;

    public int MaxReadWords => McConstants.MaxReadWords;

    public int MaxReadBits => McConstants.MaxReadBits;

    public int MaxWriteWords => McConstants.MaxWriteWords;

    public int MaxWriteBits => McConstants.MaxWriteBits;

    /// <summary>3E 二进制每字节一个数据字节；此值只用于长度校验。</summary>
    public int WireDataLength(int count, bool bits) => McWords.DataBytes(count, bits);

    public byte[] BuildRead(
        McStation station, McDeviceInfo device, int offset, int count, bool bits, string? protocol = null)
        => McRead.BuildRequest(station, device, offset, count, bits, protocol);

    public byte[] BuildWrite(
        McStation station, McDeviceInfo device, int offset, int count, bool bits,
        ReadOnlySpan<byte> data, string? protocol = null)
        => McWrite.BuildRequest(station, device, offset, count, bits, data, protocol);

    /// <summary>3E 头里就有长度字段：原样返回，<paramref name="expectedDataBytes"/> 留给解析阶段比对。</summary>
    public int ResponseBodyLength(
        ReadOnlySpan<byte> header, int expectedDataBytes, string? protocol = null)
        => McFrame.ResponseDataLength(header, protocol);

    public byte[] ParseRead(ReadOnlySpan<byte> frame, int count, bool bits, string? protocol = null)
        => McRead.ParseResponse(frame, McRead.DataBytes(count, bits), protocol);

    public McEndResult ParseWrite(ReadOnlySpan<byte> frame, string? protocol = null)
        => McWrite.ParseResponse(frame, protocol);
}
