namespace Uic.Driver.Modbus;

/// <summary>
/// 厂商地址文法：<c>&lt;软元件名&gt;&lt;编号&gt;[.&lt;位号&gt;]</c> → <see cref="PointAddress"/>。
///
/// 为什么单独一层而不改 <see cref="AddressText"/>：标准文法是 <c>area:offset</c>，
/// 而厂商写法（<c>D100</c>、<c>X10</c>）根本没有冒号，且编号进制、位号语义、
/// 物理基址都随厂商与数据类型变化。把这些规则塞进共享解析器，等于让所有协议
/// 背四家 PLC 的软元件表。
///
/// 含 <c>:</c> / <c>#</c> 的地址原样交给 <see cref="AddressText"/>：迁移期
/// <c>holding:4196</c> 与 <c>file:1:0</c> 在 profile 设备上仍然可用。
/// </summary>
public static class ModbusAddress
{
    /// <summary>厂商文本 → 结构化地址；<see cref="ModbusProfile.None"/> 时等同标准解析。</summary>
    public static bool TryResolve(
        ModbusProfile profile, string? addressName, DataType dataType,
        out PointAddress? address, out string? error)
    {
        address = null;
        error = null;

        var text = addressName?.Trim();
        if (string.IsNullOrEmpty(text))
        {
            error = "addressName is required";
            return false;
        }

        if (profile == ModbusProfile.None) return AddressText.TryParse(text, out address, out error);

        // 标准文法 / MQTT 主题都不含「软元件名 + 八进制编号」的语义，按原样放行。
        if (text.Contains(':') || text.Contains('#'))
            return AddressText.TryParse(text, out address, out error);

        // 逐点站号（s=2;D100）与数据格式段（data=、len=、bcd=）本驱动不支持：
        // 静默丢掉前缀会让点表指向别的从站 / 别的字节序，必须在这里拒绝。
        if (text.Contains(';') || text.Contains('='))
        {
            error = $"'{text}': per-point address clauses are not supported by this driver; " +
                    "put the station on the device (unitId)";
            return false;
        }

        if (!TrySplit(text, out var areaName, out var numberText, out var bitText, out error))
            return false;

        var table = ModbusProfiles.Of(profile);
        if (!table.TryGet(areaName, out var area))
        {
            error = $"unknown device '{areaName}' in profile '{table.Name}'; " +
                    $"supported: {string.Join(", ", table.SupportedNames)}";
            return false;
        }

        if (!TryDecode(numberText, area.Radix, out var number))
        {
            error = $"'{text}': {area.Name} numbers are {area.Radix.ToString().ToLowerInvariant()}, " +
                    $"so '{numberText}' is not a valid number";
            return false;
        }

        int? bit = null;
        if (bitText is not null)
        {
            if (!int.TryParse(bitText, out var parsed))
            {
                error = $"'{text}': bit number '{bitText}' is not a decimal integer";
                return false;
            }

            bit = parsed;
        }

        return TryMap(table, area, text, number, bit, dataType, out address, out error);
    }

    /// <summary>厂商文本 → 标准 <c>area:offset[.bit]</c> 文本（驱动回填 <c>AddressName</c> 用）。</summary>
    public static bool TryNormalize(
        ModbusProfile profile, string? addressName, DataType dataType,
        out string? normalized, out string? error)
    {
        normalized = null;

        if (!TryResolve(profile, addressName, dataType, out var address, out error)) return false;

        normalized = AddressText.Format(address!);
        return true;
    }

    private static bool TrySplit(
        string text, out string area, out string number, out string? bit, out string? error)
    {
        area = number = string.Empty;
        bit = null;
        error = null;

        var i = 0;
        while (i < text.Length && char.IsAsciiLetter(text[i])) i++;

        if (i == 0)
        {
            error = $"'{text}': expected <device><number>[.bit], e.g. D100 or X10";
            return false;
        }

        area = text[..i].ToUpperInvariant();

        var digitsStart = i;
        while (i < text.Length && char.IsAsciiDigit(text[i])) i++;

        if (i == digitsStart)
        {
            error = $"'{text}': '{area}' needs a number, e.g. {area}0";
            return false;
        }

        number = text[digitsStart..i];

        if (i < text.Length && text[i] == '.')
        {
            var bitStart = ++i;
            while (i < text.Length && char.IsAsciiDigit(text[i])) i++;

            if (i == bitStart)
            {
                error = $"'{text}': bit number is missing after '.'";
                return false;
            }

            bit = text[bitStart..i];
        }

        if (i != text.Length)
        {
            error = $"'{text}': unexpected '{text[i..]}' after the device address";
            return false;
        }

        return true;
    }

    private static bool TryDecode(string digits, ModbusRadix radix, out int value)
    {
        value = 0;

        var basis = radix == ModbusRadix.Octal ? 8 : 10;
        long acc = 0;

        foreach (var c in digits)
        {
            var d = c - '0';
            if (d < 0 || d >= basis) return false;

            acc = acc * basis + d;
            if (acc > 0xFFFF) return false;
        }

        value = (int)acc;
        return true;
    }

    private static bool TryMap(
        ModbusProfileTable table, ModbusArea area, string text, int number, int? bit,
        DataType dataType, out PointAddress? address, out string? error)
    {
        address = null;
        error = null;

        if (bit is not null && dataType != DataType.Bool)
        {
            error = $"'{text}': a .bit suffix requires DataType.Bool (got {dataType})";
            return false;
        }

        if (dataType == DataType.Bool)
        {
            switch (area.BitMode)
            {
                case ModbusBitMode.None:
                    error = $"'{text}': {area.Name} has no bit access in profile '{table.Name}'";
                    return false;

                case ModbusBitMode.Index when bit is not null:
                    error = $"'{text}': {area.Name} is a bit area; a .bit suffix is meaningless";
                    return false;

                case ModbusBitMode.Index:
                    return MapBit(area.Bits!, table, area, text, number, -1, out address, out error);

                case ModbusBitMode.WordBit:
                {
                    if (bit is null)
                    {
                        error = $"'{text}' as Bool needs a bit number, e.g. {area.Name}0.0";
                        return false;
                    }

                    if (!TryCheckBit(text, bit.Value, 15, out error)) return false;

                    return MapBit(area.Bits!, table, area, text, number * 16 + bit.Value, bit.Value,
                        out address, out error);
                }

                case ModbusBitMode.ByteBit:
                {
                    if (bit is null)
                    {
                        error = $"'{text}' as Bool needs a bit number, e.g. {area.Name}0.0";
                        return false;
                    }

                    if (!TryCheckBit(text, bit.Value, 7, out error)) return false;

                    return MapBit(area.Bits!, table, area, text, number * 8 + bit.Value, bit.Value,
                        out address, out error);
                }

                case ModbusBitMode.RegisterBit:
                    return MapRegisterBit(table, area, text, number, bit, out address, out error);

                case ModbusBitMode.RegisterByteBit:
                {
                    if (bit is null)
                    {
                        error = $"'{text}' as Bool needs a bit number, e.g. {area.Name}0.0";
                        return false;
                    }

                    if (!TryCheckBit(text, bit.Value, 7, out error)) return false;

                    var register = number / 2;
                    if (!area.Words!.TryMap(register, out var offset))
                    {
                        error = $"'{text}' is outside {area.Name} {Describe(area.Words!)} " +
                                $"in profile '{table.Name}'";
                        return false;
                    }

                    address = PointAddress.Register(KindOf(area.Words!), offset,
                        (number % 2) * 8 + bit.Value);
                    return true;
                }

                default:
                    error = $"'{text}': unsupported bit mode {area.BitMode}";
                    return false;
            }
        }

        // 数值访问
        switch (area.WordMode)
        {
            case ModbusWordMode.None:
                error = $"'{text}': {area.Name} is a bit area in profile '{table.Name}'; " +
                        "use DataType.Bool";
                return false;

            case ModbusWordMode.Index:
                return MapWord(area.Words!, table, area, text, number, out address, out error);

            case ModbusWordMode.DoubleWord:
            {
                if (number > 0x7FFF)
                {
                    error = $"'{text}' maps beyond the 16-bit Modbus address space";
                    return false;
                }

                return MapWord(area.Words!, table, area, text, number * 2, out address, out error);
            }

            case ModbusWordMode.HalfWord:
            {
                if (number % 2 != 0)
                {
                    error = $"'{text}': {area.Name} needs an even byte number (got {number}); " +
                            "an odd byte shares its word with the previous one";
                    return false;
                }

                return MapWord(area.Words!, table, area, text, number / 2, out address, out error);
            }

            default:
                error = $"'{text}': unsupported word mode {area.WordMode}";
                return false;
        }
    }

    private static bool MapBit(
        ModbusSpace space, ModbusProfileTable table, ModbusArea area, string text,
        int index, int bit, out PointAddress? address, out string? error)
    {
        error = null;

        if (!space.TryMap(index, out var offset))
        {
            error = $"'{text}' is outside {area.Name} {Describe(space)} in profile '{table.Name}'";
            address = null;
            return false;
        }

        address = PointAddress.Register(KindOf(space), offset, bit);
        return true;
    }

    private static bool MapWord(
        ModbusSpace space, ModbusProfileTable table, ModbusArea area, string text,
        int index, out PointAddress? address, out string? error)
    {
        error = null;

        if (!space.TryMap(index, out var offset))
        {
            error = $"'{text}' is outside {area.Name} {Describe(space)} in profile '{table.Name}'";
            address = null;
            return false;
        }

        address = PointAddress.Register(KindOf(space), offset);
        return true;
    }

    private static bool MapRegisterBit(
        ModbusProfileTable table, ModbusArea area, string text, int number, int? bit,
        out PointAddress? address, out string? error)
    {
        error = null;

        if (bit is not null && !TryCheckBit(text, bit.Value, 15, out error)) { address = null; return false; }

        if (!area.Words!.TryMap(number, out var offset))
        {
            error = $"'{text}' is outside {area.Name} {Describe(area.Words!)} in profile '{table.Name}'";
            address = null;
            return false;
        }

        address = PointAddress.Register(KindOf(area.Words!), offset, bit ?? -1);
        return true;
    }

    private static bool TryCheckBit(string text, int bit, int max, out string? error)
    {
        error = null;
        if (bit is >= 0 && bit <= max) return true;

        error = $"'{text}': bit {bit} is outside 0..{max}";
        return false;
    }

    private static string KindOf(ModbusSpace space) => space.Kind switch
    {
        ModbusSpaceKind.Coil => "coil",
        ModbusSpaceKind.Discrete => "discrete",
        ModbusSpaceKind.Holding => "holding",
        ModbusSpaceKind.Input => "input",
        _ => throw new ArgumentOutOfRangeException(nameof(space), space.Kind, "unknown modbus space"),
    };

    private static string Describe(ModbusSpace space)
    {
        if (space.Segments is null) return $"0..{space.Count - 1}";

        return string.Join(" / ", space.Segments.Select(s => $"{s.Start}..{s.Start + s.Count - 1}"));
    }
}