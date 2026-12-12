using System.Buffers.Binary;
using System.Text;
using Uic.Codec.Ads;

namespace Uic.Sim.Ads;

/// <summary>
/// 把一条 ADS 请求体变成响应体。纯函数：给定命令字、请求体与内存模型返回响应字节，
/// 不碰套接字，便于逐条对拍手册。
///
/// 只实现主站本期用到的服务：ReadState / ReadDeviceInfo / Read / Write / ReadWrite。
/// 索引组只认 0xF003（名字→句柄）、0xF005（按句柄读写）、0xF006（释放句柄），
/// 其余一律 0x702（invalid index group）——从站「猜着接受」会让主站的索引组错误
/// 在回环里永远发现不了。
/// </summary>
public static class AdsSlaveHandler
{
    public static byte[] Handle(AdsSlaveModel model, ushort commandId, ReadOnlySpan<byte> body)
    {
        Interlocked.Increment(ref model.RequestCount);

        return commandId switch
        {
            AdsConstants.CmdReadState => ReadState(model),
            AdsConstants.CmdReadDeviceInfo => DeviceInfo(model),
            AdsConstants.CmdRead => Read(model, body),
            AdsConstants.CmdWrite => Write(model, body),
            AdsConstants.CmdReadWrite => ReadWrite(model, body),
            _ => Result(0x701),
        };
    }

    private static byte[] ReadState(AdsSlaveModel model)
    {
        var body = new byte[8];
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(4, 2), model.AdsState);
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(6, 2), model.DeviceState);
        return body;
    }

    private static byte[] DeviceInfo(AdsSlaveModel model)
    {
        var body = new byte[24];
        body[4] = model.Major;
        body[5] = model.Minor;
        BinaryPrimitives.WriteUInt16LittleEndian(body.AsSpan(6, 2), model.Build);
        var name = new byte[16];
        Encoding.ASCII.GetBytes(model.DeviceName).AsSpan(0, Math.Min(16, model.DeviceName.Length)).CopyTo(name);
        name.CopyTo(body, 8);
        return body;
    }

    /// <summary>Read：IndexGroup(4) + IndexOffset(4)=句柄 + Length(4)。</summary>
    private static byte[] Read(AdsSlaveModel model, ReadOnlySpan<byte> body)
    {
        if (body.Length < 12) return Result(0x704); // invalid access

        var group = BinaryPrimitives.ReadUInt32LittleEndian(body[..4]);
        var handle = BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(4, 4));
        var length = BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(8, 4));

        if (group != AdsConstants.IdxGroupReadWirSymValByHandle) return Result(0x702);
        if (!model.TryResolve(handle, out var name)) return Result(0x710);

        if (model.InvalidateNextReads > 0)
        {
            Interlocked.Decrement(ref model.InvalidateNextReads);
            model.ReleaseHandle(handle);
            return Result(AdsErrorCode.SymbolVersionInvalid);
        }

        return DataResult(model.ValueOf(name), (int)length);
    }

    /// <summary>Write：IndexGroup(4) + IndexOffset(4) + Length(4) + Data(n)。</summary>
    private static byte[] Write(AdsSlaveModel model, ReadOnlySpan<byte> body)
    {
        if (body.Length < 12) return Result(0x704);

        var group = BinaryPrimitives.ReadUInt32LittleEndian(body[..4]);
        var offset = BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(4, 4));
        var length = BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(8, 4));

        if (group == AdsConstants.IdxGroupReadWirSymValByHandle)
        {
            if (body.Length < 12 + length) return Result(0x705); // invalid size
            if (!model.TryResolve(offset, out var name)) return Result(0x710);
            model.Seed(name, body.Slice(12, (int)length));
            return Result(0);
        }

        if (group == AdsConstants.IdxGroupReleaseSymHandle)
        {
            // RELEASE_SYMHANDLE 把 4B 句柄放在数据里，IndexOffset=0。
            if (body.Length < 16) return Result(0x705);
            model.ReleaseHandle(BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(12, 4)));
            return Result(0);
        }

        return Result(0x702);
    }

    /// <summary>ReadWrite：IndexGroup(4) + IndexOffset(4) + ReadLength(4) + WriteLength(4) + WriteData(n)。</summary>
    private static byte[] ReadWrite(AdsSlaveModel model, ReadOnlySpan<byte> body)
    {
        if (body.Length < 16) return Result(0x704);

        var group = BinaryPrimitives.ReadUInt32LittleEndian(body[..4]);
        var offset = BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(4, 4));
        var readLength = BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(8, 4));
        var writeLength = BinaryPrimitives.ReadUInt32LittleEndian(body.Slice(12, 4));

        if (body.Length < 16 + writeLength) return Result(0x705);
        var writeData = body.Slice(16, (int)writeLength);

        if (group == AdsConstants.IdxGroupGetSymHandleByName)
        {
            var name = Encoding.UTF8.GetString(writeData).TrimEnd('\0');
            if (!model.HasSymbol(name)) return Result(0x710);

            var handle = model.AllocateHandle(name);
            var data = new byte[4];
            BinaryPrimitives.WriteUInt32LittleEndian(data, handle);
            return DataResult(data, 4);
        }

        if (group == AdsConstants.IdxGroupReadWirSymValByHandle)
        {
            if (!model.TryResolve(offset, out var name)) return Result(0x710);
            return DataResult(model.ValueOf(name), (int)readLength);
        }

        return Result(0x702);
    }

    /// <summary>Result(4)=0 + Length(4) + Data。值不足 length 时右补 0（标量按声明长度读）。</summary>
    private static byte[] DataResult(byte[]? value, int length)
    {
        var data = new byte[Math.Max(0, length)];
        if (value is not null)
            value.AsSpan(0, Math.Min(value.Length, data.Length)).CopyTo(data);

        var body = new byte[8 + data.Length];
        BinaryPrimitives.WriteUInt32LittleEndian(body.AsSpan(4, 4), (uint)data.Length);
        data.CopyTo(body, 8);
        return body;
    }

    private static byte[] Result(uint code)
    {
        var body = new byte[4];
        BinaryPrimitives.WriteUInt32LittleEndian(body, code);
        return body;
    }
}
