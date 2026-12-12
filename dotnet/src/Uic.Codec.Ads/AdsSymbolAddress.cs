using System.Buffers.Binary;
using System.Text;

namespace Uic.Codec.Ads;

/// <summary>
/// ADS 符号访问标准路径的请求体构造：先 <c>GET_SYMHANDLE_BYNAME</c>（名字→句柄），
/// 再 <c>READ/WRITE_SYMVAL_BYHANDLE</c>（句柄→值），断开/在线变更时 <c>RELEASE_SYMHANDLE</c>。
///
/// 符号名以 UTF-8 + NUL 结尾写入（否则服务器无法确定名字边界）。句柄是 32 位，
/// 在 by-handle 服务里作为 <c>IndexOffset</c>，读/写/读写都复用同一索引组 0xF005。
/// 本类只产出请求体与会解析句柄响应，实际收发由驱动的 <c>AdsDaq</c> 负责。
/// </summary>
public static class AdsSymbolAddress
{
    /// <summary>
    /// GET_SYMHANDLE_BYNAME：写符号名（null 结尾），读 4B 句柄。
    ///
    /// 这是 ReadWrite(0x0009) 服务而非 Write：它要返回句柄，而 Write 只回 Result。
    /// ReadLength 固定 4，WriteLength 由名字长度决定。
    /// </summary>
    public static byte[] BuildGetHandleByName(string name)
    {
        var nameBytes = Encoding.UTF8.GetBytes(name);
        var data = new byte[nameBytes.Length + 1]; // +1 为 NUL
        nameBytes.CopyTo(data, 0);
        return AdsCommands.BuildReadWrite(
            AdsConstants.IdxGroupGetSymHandleByName, 0, readLength: 4, data);
    }

    /// <summary>READ_SYMVAL_BYHANDLE：按句柄读 <paramref name="length"/> 字节。</summary>
    public static byte[] BuildReadByHandle(uint handle, uint length)
        => AdsCommands.BuildRead(AdsConstants.IdxGroupReadWirSymValByHandle, handle, length);

    /// <summary>WRITE_SYMVAL_BYHANDLE：按句柄写值。</summary>
    public static byte[] BuildWriteByHandle(uint handle, ReadOnlySpan<byte> data)
        => AdsCommands.BuildWrite(AdsConstants.IdxGroupReadWirSymValByHandle, handle, data);

    /// <summary>READWRITE_SYMVAL_BYHANDLE：按句柄先写后读（命令字 + 回读状态类点）。</summary>
    public static byte[] BuildReadWriteByHandle(uint handle, uint readLength, ReadOnlySpan<byte> writeData)
        => AdsCommands.BuildReadWrite(AdsConstants.IdxGroupReadWirSymValByHandle, handle, readLength, writeData);

    /// <summary>RELEASE_SYMHANDLE：写 4B 句柄（IndexOffset 固定 0，句柄放在数据里）。</summary>
    public static byte[] BuildReleaseHandle(uint handle)
    {
        var data = new byte[4];
        BinaryPrimitives.WriteUInt32LittleEndian(data, handle);
        return AdsCommands.BuildWrite(AdsConstants.IdxGroupReleaseSymHandle, 0, data);
    }

    /// <summary>
    /// 解析 GET_SYMHANDLE_BYNAME 的 ReadWrite 响应：Result(4) + Length(4) + Handle(4)。
    /// Result!=0 抛 DriverException；数据不足 4 字节按协议错误处理。
    /// </summary>
    public static uint ParseHandleResponse(ReadOnlySpan<byte> response)
    {
        var parsed = AdsCommands.ParseReadWrite(response);
        if (parsed.Data.Length < 4)
            throw Uic.Driver.DriverException.ProtocolError("ads", "symhandle",
                $"ADS handle data needs 4 bytes, got {parsed.Data.Length}");
        return BinaryPrimitives.ReadUInt32LittleEndian(parsed.Data);
    }
}