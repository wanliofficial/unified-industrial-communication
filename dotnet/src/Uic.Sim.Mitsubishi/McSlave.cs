using System.Buffers.Binary;
using System.Collections.Concurrent;
using System.Net;
using System.Net.Sockets;
using System.Text;
using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Sim.Mitsubishi;

/// <summary>
/// MC 3E 从站内存模型：按软元件代码组织两套区——字区（D/W/ZR…）与位区（M/X/Y…）。
///
/// 为什么按「代码 + 字/位」而不是统一成一个寄存器数组：位软元件按 1 bit 编址、
/// 字软元件按 1 字编址，两者在帧里的数据打包完全不同（位是 2 点/字节，字是 2 字节/点）。
/// 合成一套存储会让「M10」与「D10」指到同一个位置，回环测试就失去意义。
/// </summary>
public sealed class McSlaveModel
{
    private const int AreaSize = 8192;

    // 区键是 ushort 而不是 byte：3E 的软元件码 1 字节，1E 是 2 字节 ASCII
    // （D = 4420H）。同一个模型要能同时伺候两代从站，键就必须放得下 1E 的码。
    private readonly ConcurrentDictionary<ushort, ushort[]> _words = new();
    private readonly ConcurrentDictionary<ushort, bool[]> _bits = new();

    /// <summary>已处理的请求数。用例用它断言「确实发过帧 / 切了几窗」。</summary>
    public int RequestCount;

    public ushort[] Words(ushort code) => _words.GetOrAdd(code, _ => new ushort[AreaSize]);
    public bool[] Bits(ushort code) => _bits.GetOrAdd(code, _ => new bool[AreaSize]);

    public void SeedWord(ushort code, int offset, ushort value)
    {
        var area = Words(code);
        if ((uint)offset >= (uint)area.Length)
            throw new ArgumentOutOfRangeException(nameof(offset), "seed exceeds the word area");
        area[offset] = value;
    }

    public void SeedBit(ushort code, int offset, bool value)
    {
        var area = Bits(code);
        if ((uint)offset >= (uint)area.Length)
            throw new ArgumentOutOfRangeException(nameof(offset), "seed exceeds the bit area");
        area[offset] = value;
    }

    public ushort WordAt(ushort code, int offset) => Words(code)[offset];
    public bool BitAt(ushort code, int offset) => Bits(code)[offset];

    internal bool TryWordArea(ushort code, out ushort[] area) => _words.TryGetValue(code, out area!);
    internal bool TryBitArea(ushort code, out bool[] area) => _bits.TryGetValue(code, out area!);
}

/// <summary>
/// 把 MC 3E 请求变成响应。纯函数：给定请求与内存模型返回响应字节，不碰套接字——
/// 与 <c>S7SlaveHandler</c>/<c>ModbusSlaveHandler</c> 同一种分层，便于单测直接比对字节。
///
/// 它按请求里的子命令区分「字单位 / 位单位」，并按软元件代码定位内存区：
/// 字设备只能被字子命令访问、位设备只能被位子命令访问，二者错配回端码而不是猜着读。
/// </summary>
public static class McSlaveHandler
{
    private const int CommandOffset = 11;
    private const int SubcommandOffset = 13;
    private const int DeviceOffset = 15;
    private const int DeviceCodeOffset = 18;
    private const int CountOffset = 19;
    private const int DataOffset = 21;

    /// <summary>语义结果：端码 + 二进制规范数据。两种编码共用，只是各自封成不同的帧。</summary>
    internal readonly record struct Result(ushort EndCode, byte[] Data)
    {
        public static Result Ok(byte[] data) => new(0x0000, data);
        public static Result Error(ushort code) => new(code, Array.Empty<byte>());
    }

    public static byte[] Handle(McSlaveModel model, ReadOnlySpan<byte> request)
    {
        if (request.Length < DataOffset ||
            request[0] != McConstants.RequestSubheader0 || request[1] != McConstants.RequestSubheader1)
            return Response(request, 0xC05F, ReadOnlySpan<byte>.Empty); // 请求内容/长度错误

        var requestDataLength = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(7, 2));
        if (request.Length != McConstants.HeaderLength + requestDataLength)
            return Response(request, 0xC05F, ReadOnlySpan<byte>.Empty);

        Interlocked.Increment(ref model.RequestCount);

        var command = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(CommandOffset, 2));
        var subcommand = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(SubcommandOffset, 2));
        var offset = request[DeviceOffset] | (request[DeviceOffset + 1] << 8) | (request[DeviceOffset + 2] << 16);
        var code = request[DeviceCodeOffset];
        var count = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(CountOffset, 2));

        if (!TryFindByCode(McProfiles.Melsec, code, out var device))
            return Response(request, 0xC05C, ReadOnlySpan<byte>.Empty); // 软元件代码错误

        var result = Execute(model, command, subcommand, device, offset, count, request[DataOffset..]);
        return Response(request, result.EndCode, result.Data);
    }

    /// <summary>
    /// ASCII 3E 请求 → ASCII 3E 响应。只做「文本 ↔ 规范字节」的表示转换，
    /// 语义判定（软元件、命令、越界、端码）全部走与二进制同一个 <see cref="Execute"/>，
    /// 否则两套编码的内置从站迟早会给出不同的端码。
    /// </summary>
    public static byte[] HandleAscii(McSlaveModel model, ReadOnlySpan<byte> request)
    {
        if (request.Length < McAsciiCodec.RequestDataOffset ||
            request[0] != (byte)'5' || request[1] != (byte)'0' ||
            request[2] != (byte)'0' || request[3] != (byte)'0')
            return AsciiResponse(request, 0xC05F, ReadOnlySpan<char>.Empty);

        if (!McAsciiCodec.TryParseHex(request.Slice(14, 4), out var length) ||
            request.Length != McAsciiCodec.AsciiHeaderLength + length)
            return AsciiResponse(request, 0xC05F, ReadOnlySpan<char>.Empty);

        Interlocked.Increment(ref model.RequestCount);

        if (!McAsciiCodec.TryParseHex(request.Slice(22, 4), out var command) ||
            !McAsciiCodec.TryParseHex(request.Slice(26, 4), out var subcommand) ||
            !McAsciiCodec.TryParseHex(request.Slice(30, 6), out var offset) ||
            !McAsciiCodec.TryParseHex(request.Slice(36, 2), out var code) ||
            !McAsciiCodec.TryParseHex(request.Slice(38, 4), out var count))
            return AsciiResponse(request, 0xC05F, ReadOnlySpan<char>.Empty);

        var bits = subcommand == McConstants.SubcommandBit;
        var data = ReadOnlySpan<byte>.Empty;
        if (command == McConstants.CommandBatchWrite)
        {
            try
            {
                data = McAsciiCodec.Instance.TextToData(request[McAsciiCodec.RequestDataOffset..], count, bits);
            }
            catch (DriverException)
            {
                // 写数据的字符数/十六进制不合法：与二进制「长度字段与内容不符」同一个端码。
                return AsciiResponse(request, 0xC05F, ReadOnlySpan<char>.Empty);
            }
        }

        if (!TryFindByCode(McProfiles.Melsec, (ushort)code, out var device))
            return AsciiResponse(request, 0xC05C, ReadOnlySpan<char>.Empty);

        var result = Execute(model, (ushort)command, (ushort)subcommand, device, offset, count, data);
        var text = result.EndCode == 0 && result.Data.Length > 0
            ? McAsciiCodec.DataToText(result.Data, count, bits)
            : ReadOnlySpan<char>.Empty;

        return AsciiResponse(request, result.EndCode, text);
    }

    // ── A 兼容 1E ───────────────────────────────────────────────────────

    private const int A1ePcOffset = 1;
    private const int A1eDeviceOffset = 4;
    private const int A1eDeviceCodeOffset = 8;
    internal const int A1eCountOffset = 10;
    private const int A1eFixedOffset = 11;
    private const int A1eDataOffset = 12;

    /// <summary>
    /// A 兼容 1E 请求 → 响应。返回 <c>null</c> 表示「这条请求不能服务，断开连接」。
    ///
    /// 为什么用 <c>null</c> 而不是编一个结束码：1E 的结束码就是**模块自己的错误码**
    /// （手册 p.395 只说「参考所用模块的手册」），本章不列码表。内置从站没有那个模块的
    /// 码表，就只回答它能确定服务的请求；唯一带码的失败是手册写明的 <c>5BH</c> +
    /// 异常码 <c>10H</c>（PC 号错误），因为那个语义是确定的。
    /// </summary>
    public static byte[]? Handle1e(McSlaveModel model, ReadOnlySpan<byte> request)
    {
        const int headerLength = Mc1eConstants.StationHeaderLength + Mc1eConstants.DeviceAreaLength;
        if (request.Length < headerLength) return null;

        var command = request[0];
        if (command > Mc1eConstants.CommandWriteWords) return null;

        // ACPU 站号：FFH = 本站，01H–40H = 其它站（p.393）。0 与 >40H 是确定的 PC 号错误。
        var pc = request[A1ePcOffset];
        if (pc != McConstants.DefaultPc && (pc == 0 || pc > 0x40))
            return A1eResponse(command, Mc1eConstants.EndCodeAbnormal, ReadOnlySpan<byte>.Empty,
                Mc1eConstants.AbnormalPcNumber);

        // 固定值域必须是 0；不是 0 说明发帧方把字段拼错了，后面的偏移全不可信。
        if (request[A1eFixedOffset] != Mc1eConstants.FixedValue) return null;

        var offset = (int)BinaryPrimitives.ReadUInt32LittleEndian(request.Slice(A1eDeviceOffset, 4));
        var code = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(A1eDeviceCodeOffset, 2));
        var count = Mc1eConstants.DecodePoints(request[A1eCountOffset]);

        if (!TryFindByCode(Mc1eProfiles.Melsec, code, out var device)) return null;

        var bits = command is Mc1eConstants.CommandReadBits or Mc1eConstants.CommandWriteBits;
        var write = command is Mc1eConstants.CommandWriteBits or Mc1eConstants.CommandWriteWords;

        var expectedData = bits ? (count + 1) / 2 : count * 2;
        var expectedLength = A1eDataOffset + (write ? expectedData : 0);
        if (request.Length != expectedLength) return null;

        var command3e = write
            ? McConstants.CommandBatchWrite
            : McConstants.CommandBatchRead;
        var subcommand = bits ? McConstants.SubcommandBit : McConstants.SubcommandWord;

        Interlocked.Increment(ref model.RequestCount);

        var result = Execute(
            model, command3e, subcommand, device, offset, count,
            write ? request[A1eDataOffset..] : ReadOnlySpan<byte>.Empty);

        // 端码非零（越界、命令与软元件不符…）同样没有可写的厂商码：断链。
        return result.EndCode == 0
            ? A1eResponse(command, Mc1eConstants.EndCodeNormal, result.Data, abnormal: null)
            : null;
    }

    /// <summary>组 1E 响应：<c>副头|0x80</c> + 结束码（1 字节）+ [异常码] + 数据。没有长度字段。</summary>
    private static byte[] A1eResponse(
        byte command, byte endCode, ReadOnlySpan<byte> data, byte? abnormal)
    {
        var frame = new byte[Mc1eConstants.ResponseHeaderLength + (abnormal is null ? 0 : 1) + data.Length];
        frame[0] = (byte)(command + Mc1eConstants.ResponseOffset);
        frame[1] = endCode;

        var at = Mc1eConstants.ResponseHeaderLength;
        if (abnormal is { } code) frame[at++] = code;

        data.CopyTo(frame.AsSpan(at));
        return frame;
    }

    // ── A 兼容 1E ASCII ─────────────────────────────────────────────────

    /// <summary>
    /// A 兼容 1E ASCII 请求 → 响应。与 <see cref="Handle1e"/> 同一套语义判定
    /// （复用 <see cref="Execute"/>），只把字段解析/组帧换成文本表示：
    /// 请求头 24 字符（副头2+PC2+定时器4+码4+号8+点数2+固定2），响应头 4 字符。
    /// <c>null</c> 表示「这条请求不能服务，断开连接」（内置从站没有模块错误码表）。
    /// </summary>
    public static byte[]? Handle1eAscii(McSlaveModel model, ReadOnlySpan<byte> request)
    {
        if (request.Length < Mc1eAsciiCodec.RequestHeaderLength) return null;

        if (!McAsciiCodec.TryParseHex(request[..2], out var command) ||
            command > Mc1eConstants.CommandWriteWords) return null;

        if (!McAsciiCodec.TryParseHex(request.Slice(2, 2), out var pc)) return null;
        if (!McAsciiCodec.TryParseHex(request.Slice(8, 4), out var code)) return null;
        if (!McAsciiCodec.TryParseHex(request.Slice(12, 8), out var number)) return null;
        if (!McAsciiCodec.TryParseHex(request.Slice(20, 2), out var pointsRaw)) return null;
        if (!McAsciiCodec.TryParseHex(request.Slice(22, 2), out var fixedValue)) return null;

        // ACPU 站号：FFH = 本站，01H–40H = 其它站（p.393）。0 与 >40H 是确定的 PC 号错误。
        if (pc != McConstants.DefaultPc && (pc == 0 || pc > 0x40))
            return A1eAsciiResponse((byte)command, Mc1eConstants.EndCodeAbnormal,
                ReadOnlySpan<char>.Empty, Mc1eConstants.AbnormalPcNumber);

        // 固定值域必须是 0；不是 0 说明发帧方把字段拼错了，后面的偏移全不可信。
        if (fixedValue != Mc1eConstants.FixedValue) return null;

        var count = pointsRaw == 0 ? Mc1eConstants.MaxPoints : pointsRaw;

        if (!TryFindByCode(Mc1eProfiles.Melsec, (ushort)code, out var device)) return null;

        var bits = command is Mc1eConstants.CommandReadBits or Mc1eConstants.CommandWriteBits;
        var write = command is Mc1eConstants.CommandWriteBits or Mc1eConstants.CommandWriteWords;

        // 请求里的写数据字符数：位写 n 字符（不补齐）、字写 4n 字符；读命令没有数据。
        var expectedChars = write ? (bits ? count : count * 4) : 0;
        if (request.Length != Mc1eAsciiCodec.RequestHeaderLength + expectedChars) return null;

        ReadOnlySpan<byte> data = ReadOnlySpan<byte>.Empty;
        if (write)
        {
            try
            {
                data = McAsciiCodec.Instance.TextToData(
                    request[Mc1eAsciiCodec.RequestHeaderLength..], count, bits,
                    McProtocols.MitsubishiA1eAscii);
            }
            catch (DriverException)
            {
                // 写数据的字符数/十六进制不合法：与二进制「长度与内容不符」同一个处理（断链）。
                return null;
            }
        }

        var command3e = write ? McConstants.CommandBatchWrite : McConstants.CommandBatchRead;
        var subcommand = bits ? McConstants.SubcommandBit : McConstants.SubcommandWord;

        Interlocked.Increment(ref model.RequestCount);

        var result = Execute(model, command3e, subcommand, device, number, count, data);

        // 端码非零（越界、命令与软元件不符…）没有可写的厂商码：断链。
        if (result.EndCode != 0) return null;

        var text = result.Data.Length > 0
            ? McAsciiCodec.DataToText(result.Data, count, bits)
            : ReadOnlySpan<char>.Empty;

        // 位读奇数点：设备补 1 个 dummy '0'（p.403）。写响应没有数据，不补。
        if (bits && !write && count % 2 == 1)
        {
            var padded = new char[text.Length + 1];
            text.CopyTo(padded.AsSpan(0, text.Length));
            padded[^1] = '0';
            text = padded;
        }

        return A1eAsciiResponse((byte)command, Mc1eConstants.EndCodeNormal, text, abnormal: null);
    }

    /// <summary>组 1E ASCII 响应：副头 2 字符（命令 + 0x80）+ 结束码 2 字符 + [异常码 2] + 数据字符。</summary>
    private static byte[] A1eAsciiResponse(
        byte command, byte endCode, ReadOnlySpan<char> data, byte? abnormal)
    {
        var chars = new char[Mc1eAsciiCodec.ResponseHeaderLength + (abnormal is null ? 0 : 2) + data.Length];
        McAsciiCodec.WriteHex(chars.AsSpan(0, 2), command + Mc1eConstants.ResponseOffset, 2);
        McAsciiCodec.WriteHex(chars.AsSpan(2, 2), endCode, 2);

        var at = Mc1eAsciiCodec.ResponseHeaderLength;
        if (abnormal is { } code)
        {
            McAsciiCodec.WriteHex(chars.AsSpan(at, 2), code, 2);
            at += 2;
        }

        data.CopyTo(chars.AsSpan(at));
        return Encoding.ASCII.GetBytes(chars);
    }

    // ── iQ-R 4E ─────────────────────────────────────────────────────────

    private const int R4eCommandOffset = 15;
    private const int R4eSubcommandOffset = 17;
    private const int R4eDeviceOffset = 19;
    private const int R4eDeviceCodeOffset = 23;
    private const int R4eCountOffset = 25;
    private const int R4eDataOffset = 27;

    /// <summary>
    /// iQ-R 4E 请求 → 响应。与 <see cref="Handle"/> 同一套语义判定（复用 <see cref="Execute"/>），
    /// 只把字段偏移换成 4E 的：副头 6 + 路径 5 + 长度 2 + 定时器 2 = 15 字节头，
    /// 命令/子命令/设备号(4)/设备码(2)/点数(2) 依次排开。
    ///
    /// 子命令 <c>0002/0003</c> 归一化成 3E 的 <c>0000/0001</c> 再交给 <see cref="Execute"/>：
    /// 语义核心只认「字/位」，不认帧代际。
    /// </summary>
    public static byte[] Handle4e(McSlaveModel model, ReadOnlySpan<byte> request)
    {
        if (request.Length < R4eDataOffset ||
            request[0] != Mc4eConstants.RequestSubheader0 || request[1] != Mc4eConstants.RequestSubheader1)
            return R4eResponse(request, 0xC05F, ReadOnlySpan<byte>.Empty); // 请求内容/长度错误

        var requestDataLength = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(11, 2));
        if (request.Length != Mc4eConstants.HeaderLength + requestDataLength)
            return R4eResponse(request, 0xC05F, ReadOnlySpan<byte>.Empty);

        Interlocked.Increment(ref model.RequestCount);

        var command = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(R4eCommandOffset, 2));
        var subcommand = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(R4eSubcommandOffset, 2));
        var offset = (int)BinaryPrimitives.ReadUInt32LittleEndian(request.Slice(R4eDeviceOffset, 4));
        var code = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(R4eDeviceCodeOffset, 2));
        var count = BinaryPrimitives.ReadUInt16LittleEndian(request.Slice(R4eCountOffset, 2));

        if (!TryFindByCode(McProfiles.Melsec, code, out var device))
            return R4eResponse(request, 0xC05C, ReadOnlySpan<byte>.Empty); // 软元件代码错误

        // iQ-R 子命令 0002/0003 → 3E 的 0000/0001；其它值原样交给 Execute 报 0xC059。
        var subcommand3e = subcommand switch
        {
            Mc4eConstants.SubcommandWord => McConstants.SubcommandWord,
            Mc4eConstants.SubcommandBit => McConstants.SubcommandBit,
            _ => subcommand,
        };

        var result = Execute(model, command, subcommand3e, device, offset, count, request[R4eDataOffset..]);
        return R4eResponse(request, result.EndCode, result.Data);
    }

    /// <summary>
    /// 组 4E 响应：<c>D4 00</c> + 回显序号(2) + 保留(2) + 回显路径(5) + 响应数据长度(2) + 端码(2) + 数据。
    /// 长度从**端码**算起（含端码 2 字节），与请求「从监视定时器算起」同口径。
    /// </summary>
    private static byte[] R4eResponse(ReadOnlySpan<byte> request, ushort endCode, ReadOnlySpan<byte> data)
    {
        var frame = new byte[Mc4eConstants.HeaderLength + 2 + data.Length];
        frame[0] = Mc4eConstants.ResponseSubheader0;
        frame[1] = Mc4eConstants.ResponseSubheader1;
        frame[2] = request.Length > 2 ? request[2] : (byte)0; // 序号低
        frame[3] = request.Length > 3 ? request[3] : (byte)0; // 序号高
        // frame[4..6] 保留，恒 0。
        frame[6] = request.Length > 6 ? request[6] : (byte)0;  // network
        frame[7] = request.Length > 7 ? request[7] : (byte)0;  // pc
        frame[8] = request.Length > 8 ? request[8] : (byte)0;  // io low
        frame[9] = request.Length > 9 ? request[9] : (byte)0;  // io high
        frame[10] = request.Length > 10 ? request[10] : (byte)0; // station
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(11, 2), (ushort)(2 + data.Length));
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(13, 2), endCode);
        data.CopyTo(frame.AsSpan(Mc4eConstants.HeaderLength + 2));
        return frame;
    }

    /// <summary>
    /// 语义核心：一条请求 → 端码 + 数据。编码无关，二进制与 ASCII 共用；
    /// 软元件由调用方按**自己那代帧的码表**反查好再传进来（3E 1 字节、1E 2 字节 ASCII）。
    /// </summary>
    internal static Result Execute(
        McSlaveModel model, ushort command, ushort subcommand, McDeviceInfo device, int offset, int count,
        ReadOnlySpan<byte> data)
    {
        var bits = subcommand == McConstants.SubcommandBit;
        if (subcommand != McConstants.SubcommandWord && subcommand != McConstants.SubcommandBit)
            return Result.Error(0xC059);
        if (bits != device.IsBit)
            return Result.Error(0xC059); // 命令/子命令与设备不符

        return command switch
        {
            McConstants.CommandBatchRead => Read(model, device, offset, count, bits),
            McConstants.CommandBatchWrite => Write(model, device, offset, count, bits, data),
            _ => Result.Error(0xC059),
        };
    }

    private static Result Read(McSlaveModel model, McDeviceInfo device, int offset, int count, bool bits)
    {
        if (count < 1) return Result.Error(0xC052);

        if (bits)
        {
            var area = model.Bits(device.Code);
            if (offset + count > area.Length) return Result.Error(0xC056);

            var data = new byte[(count + 1) / 2];
            for (var i = 0; i < count; i++)
            {
                if (!area[offset + i]) continue;
                // 先出现的点在高 4 位、后出现的点在低 4 位。
                data[i / 2] |= (byte)(i % 2 == 0 ? 0x10 : 0x01);
            }

            return Result.Ok(data);
        }

        var words = model.Words(device.Code);
        if (offset + count > words.Length) return Result.Error(0xC056);

        var bytes = new byte[count * 2];
        for (var i = 0; i < count; i++)
            BinaryPrimitives.WriteUInt16LittleEndian(bytes.AsSpan(i * 2, 2), words[offset + i]); // 线上小端

        return Result.Ok(bytes);
    }

    private static Result Write(
        McSlaveModel model, McDeviceInfo device, int offset, int count, bool bits, ReadOnlySpan<byte> data)
    {
        if (count < 1) return Result.Error(0xC052);

        if (bits)
        {
            var needed = (count + 1) / 2;
            if (data.Length < needed) return Result.Error(0xC05F);

            var area = model.Bits(device.Code);
            if (offset + count > area.Length) return Result.Error(0xC056);

            for (var i = 0; i < count; i++)
                area[offset + i] = McWords.UnpackBit(data[i / 2], i % 2);

            return Result.Ok(Array.Empty<byte>());
        }

        if (data.Length < count * 2) return Result.Error(0xC05F);

        var words = model.Words(device.Code);
        if (offset + count > words.Length) return Result.Error(0xC056);

        for (var i = 0; i < count; i++)
            words[offset + i] = BinaryPrimitives.ReadUInt16LittleEndian(data.Slice(i * 2, 2)); // 线上小端

        return Result.Ok(Array.Empty<byte>());
    }

    /// <summary>
    /// 软元件代码 → 设备信息。codec 只暴露「名字 → 设备」，这里按代码反查一次。
    /// 必须按**对应代的表**反查：两代的 D 是 0xA8 与 0x4420H 两个不同的码，
    /// 拿 3E 的表去解 1E 报文只会得到「软元件代码错误」。
    /// </summary>
    private static bool TryFindByCode(McProfile profile, ushort code, out McDeviceInfo device)
    {
        foreach (var name in profile.SupportedDeviceNames)
        {
            if (profile.TryResolve(name, out var candidate) && candidate.Code == code)
            {
                device = candidate;
                return true;
            }
        }

        device = default;
        return false;
    }

    /// <summary>组响应：<c>D0 00</c> + 回显站参数 + 响应数据长度(端码 2 + 数据) + 端码 + 数据。</summary>
    private static byte[] Response(ReadOnlySpan<byte> request, ushort endCode, ReadOnlySpan<byte> data)
    {
        var frame = new byte[McConstants.HeaderLength + 2 + data.Length];
        frame[0] = McConstants.ResponseSubheader0;
        frame[1] = McConstants.ResponseSubheader1;
        frame[2] = request.Length > 2 ? request[2] : (byte)0; // network
        frame[3] = request.Length > 3 ? request[3] : (byte)0; // pc
        frame[4] = request.Length > 4 ? request[4] : (byte)0; // io low
        frame[5] = request.Length > 5 ? request[5] : (byte)0; // io high
        frame[6] = request.Length > 6 ? request[6] : (byte)0; // station
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(7, 2), (ushort)(2 + data.Length));
        BinaryPrimitives.WriteUInt16LittleEndian(frame.AsSpan(9, 2), endCode);
        data.CopyTo(frame.AsSpan(McConstants.HeaderLength + 2));
        return frame;
    }

    /// <summary>
    /// 组 ASCII 响应：<c>D000</c> + 回显站参数(10 字符) + 数据长度(4，端码起算、以字符计) +
    /// 端码(4) + 数据字符。
    /// </summary>
    private static byte[] AsciiResponse(
        ReadOnlySpan<byte> request, ushort endCode, ReadOnlySpan<char> data)
    {
        var chars = new char[McAsciiCodec.AsciiHeaderLength + 4 + data.Length];
        "D000".CopyTo(chars.AsSpan(0, 4));

        // 回显站参数：请求太短时补 '0'，与二进制响应「长度不足时补 0」保持一致。
        for (var i = 0; i < 10; i++)
            chars[4 + i] = 4 + i < request.Length ? (char)request[4 + i] : '0';

        McAsciiCodec.WriteHex(chars.AsSpan(14, 4), 4 + data.Length, 4);
        McAsciiCodec.WriteHex(chars.AsSpan(18, 4), endCode, 4);
        data.CopyTo(chars.AsSpan(McAsciiCodec.ResponseDataOffset));

        return Encoding.ASCII.GetBytes(chars);
    }
}

/// <summary>
/// TCP 从站：MC 没有会话状态，一条连接上一次只服务一个请求即可，
/// 与真实 CPU 的「请求/响应」行为一致。
///
/// 一个监听口只说一代帧（3E / A 兼容 1E / iQ-R 4E），不做首字节自动识别：真机也不会。
/// 各代的收帧方式不同——3E 与 4E 头里有请求数据长度（偏移不同），1E 没有，
/// 只能按「命令 + 点数」算。
/// </summary>
public sealed class McTcpSlaveServer : IAsyncDisposable
{
    private readonly TcpListener _listener;
    private readonly McSlaveModel _model;
    private readonly McEncoding _encoding;
    private readonly McFrameKind _frame;
    private readonly int _headerLength;
    private readonly CancellationTokenSource _cts = new();
    private readonly List<Task> _clients = new();
    private Task? _acceptLoop;
    private int _closed;

    public McTcpSlaveServer(
        IPAddress address, int port, McSlaveModel model,
        McEncoding encoding = McEncoding.Binary, McFrameKind frame = McFrameKind.Qna3E)
    {
        _listener = new TcpListener(address, port);
        _model = model;
        _encoding = encoding;
        _frame = frame;
        _headerLength = frame switch
        {
            McFrameKind.A1E => encoding == McEncoding.Ascii
                ? Mc1eAsciiCodec.RequestHeaderLength
                : Mc1eConstants.StationHeaderLength + Mc1eConstants.DeviceAreaLength,
            McFrameKind.R4E => Mc4eConstants.HeaderLength,
            _ => McCodecs.For(encoding).HeaderLength,
        };
    }

    public McSlaveModel Model => _model;

    /// <summary>这条监听口说哪种编码。一个端口只说一种：不做首字节自动识别。</summary>
    public McEncoding Encoding => _encoding;

    /// <summary>这条监听口说哪一代帧。</summary>
    public McFrameKind Frame => _frame;

    public int Port => ((IPEndPoint)_listener.LocalEndpoint).Port;

    public void Start()
    {
        _listener.Start();
        _acceptLoop = Task.Run(() => AcceptLoopAsync(_cts.Token));
    }

    private async Task AcceptLoopAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            TcpClient client;
            try
            {
                client = await _listener.AcceptTcpClientAsync(ct).ConfigureAwait(false);
            }
            catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException)
            {
                return;
            }

            var task = Task.Run(() => ServeAsync(client, ct), ct);
            lock (_clients) _clients.Add(task);
        }
    }

    private async Task ServeAsync(TcpClient client, CancellationToken ct)
    {
        using (client)
        {
            client.NoDelay = true;
            var stream = client.GetStream();
            var header = new byte[_headerLength];

            while (!ct.IsCancellationRequested)
            {
                var request = await ReadFrameAsync(stream, header, ct).ConfigureAwait(false);
                if (request is null) return;

                byte[]? response;
                try
                {
                    response = _frame switch
                    {
                        McFrameKind.A1E => _encoding == McEncoding.Ascii
                            ? McSlaveHandler.Handle1eAscii(_model, request)
                            : McSlaveHandler.Handle1e(_model, request),
                        McFrameKind.R4E => McSlaveHandler.Handle4e(_model, request),
                        _ => _encoding == McEncoding.Ascii
                            ? McSlaveHandler.HandleAscii(_model, request)
                            : McSlaveHandler.Handle(_model, request),
                    };
                }
                catch (DriverException)
                {
                    // 坏帧不改协议状态：丢掉这一条，连接继续。
                    continue;
                }

                // 1E 的「无法服务」用断链表达（内置从站没有模块错误码表，见 Handle1e）。
                if (response is null) return;

                await stream.WriteAsync(response, ct).ConfigureAwait(false);
            }
        }
    }

    /// <summary>
    /// 先读固定头（3E 二进制 9 字节 / 3E ASCII 18 字符 / 1E 二进制 12 字节 / 1E ASCII 24 字符 /
    /// 4E 二进制 13 字节），再读剩余。
    ///
    /// 3E 与 4E 的剩余长度来自头里的「请求数据长度」（3E 偏移 7、4E 偏移 11）；
    /// **1E 的请求里没有长度字段**，只能由「命令 + 点数」推：二进制位写 ⌈n/2⌉ 字节、
    /// 字写 2n 字节；ASCII 位写 n 字符、字写 4n 字符；读命令没有写数据。
    /// 这也是 1E 的请求头必须读满才能定总量的原因。
    /// </summary>
    private async Task<byte[]?> ReadFrameAsync(NetworkStream stream, byte[] header, CancellationToken ct)
    {
        var read = 0;
        while (read < header.Length)
        {
            var n = await stream.ReadAsync(header.AsMemory(read), ct).ConfigureAwait(false);
            if (n == 0) return null;
            read += n;
        }

        int dataLength;
        if (_frame == McFrameKind.A1E)
        {
            if (_encoding == McEncoding.Ascii)
            {
                // 1E ASCII 没有长度字段：写命令的数据长度只能按「命令 + 点数」算（点数 "00" = 256），
                // 且以**字符**计——位写 n 字符、字写 4n 字符。
                if (!McAsciiCodec.TryParseHex(header.AsSpan(0, 2), out var asciiCommand) ||
                    asciiCommand > Mc1eConstants.CommandWriteWords)
                    return null;

                if (!McAsciiCodec.TryParseHex(header.AsSpan(20, 2), out var asciiPoints))
                    return null;

                var points = asciiPoints == 0 ? Mc1eConstants.MaxPoints : asciiPoints;
                dataLength = asciiCommand == Mc1eConstants.CommandWriteBits ? points
                    : asciiCommand == Mc1eConstants.CommandWriteWords ? points * 4
                    : 0;
            }
            else
            {
                // 1E 没有长度字段：写命令的数据长度只能按「命令 + 点数」算（点数 00H = 256）。
                var command = header[0];
                if (command > Mc1eConstants.CommandWriteWords) return null;

                var points = Mc1eConstants.DecodePoints(header[McSlaveHandler.A1eCountOffset]);
                dataLength = command switch
                {
                    Mc1eConstants.CommandWriteBits => (points + 1) / 2,
                    Mc1eConstants.CommandWriteWords => points * 2,
                    _ => 0,
                };
            }
        }
        else if (_frame == McFrameKind.R4E)
        {
            // 4E 头里有长度字段（偏移 11，从监视定时器算起），与 3E 同构，只是偏移不同。
            dataLength = BinaryPrimitives.ReadUInt16LittleEndian(header.AsSpan(11, 2));
        }
        else if (_encoding == McEncoding.Ascii)
        {
            // ASCII 的长度以字符计；不是十六进制或短得离谱的帧直接放弃这条连接。
            if (!McAsciiCodec.TryParseHex(header.AsSpan(14, 4), out dataLength) || dataLength < 24)
                return null;
        }
        else
        {
            dataLength = BinaryPrimitives.ReadUInt16LittleEndian(header.AsSpan(7, 2));
        }

        var total = header.Length + dataLength;
        if (total < header.Length || total > 0x4000) return null;

        var frame = new byte[total];
        header.CopyTo(frame, 0);
        read = header.Length;

        while (read < total)
        {
            var n = await stream.ReadAsync(frame.AsMemory(read), ct).ConfigureAwait(false);
            if (n == 0) return null;
            read += n;
        }

        return frame;
    }

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _closed, 1) != 0) return;

        await _cts.CancelAsync().ConfigureAwait(false);
        _listener.Stop();

        if (_acceptLoop is not null)
        {
            try { await _acceptLoop.ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
        }

        Task[] clients;
        lock (_clients) clients = _clients.ToArray();
        try { await Task.WhenAll(clients).ConfigureAwait(false); } catch { /* 同上 */ }

        _cts.Dispose();
    }
}