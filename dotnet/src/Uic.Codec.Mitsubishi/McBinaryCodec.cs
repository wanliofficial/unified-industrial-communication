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

    public byte[] BuildRead(McStation station, McDeviceInfo device, int offset, int count, bool bits)
        => McRead.BuildRequest(station, device, offset, count, bits);

    public byte[] BuildWrite(
        McStation station, McDeviceInfo device, int offset, int count, bool bits, ReadOnlySpan<byte> data)
        => McWrite.BuildRequest(station, device, offset, count, bits, data);

    public int ResponseDataLength(ReadOnlySpan<byte> header) => McFrame.ResponseDataLength(header);

    public byte[] ParseRead(ReadOnlySpan<byte> frame, int count, bool bits)
        => McRead.ParseResponse(frame, McRead.DataBytes(count, bits));

    public McEndResult ParseWrite(ReadOnlySpan<byte> frame) => McWrite.ParseResponse(frame);
}
