using System.Buffers.Binary;
using System.Text;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// Wave 3 UDT 模板（0x6C）与结构体编解码：成员项 8B 布局（info/rawType/byteOffset）、
/// BOOL 位别名、内建 STRING 结构、按偏移解码与编码、以及句柄三级解析。
/// 编解码两侧都以同一份手算模板与值字节为基准，不写「编码一次再解码回来」的自洽断言。
/// </summary>
internal static class CipStructCodecTests
{
    private const ushort Handle = 0x0102;
    private const int StructureSize = 104;

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("value_struct/nested_and_ordinal_lookup", OrdinalLookup));
        tests.Add(new TestCase("eip/struct_template_parses_members", TemplateParsesMembers));
        tests.Add(new TestCase("eip/struct_template_bool_alias_bit", TemplateBoolAliasBit));
        tests.Add(new TestCase("eip/struct_template_string_0fce", TemplateString));
        tests.Add(new TestCase("eip/struct_decode_scalars_by_offset", DecodeScalarsByOffset));
        tests.Add(new TestCase("eip/struct_decode_bool_bit_and_array", DecodeBoolAndArray));
        tests.Add(new TestCase("eip/struct_encode_roundtrip_is_byte_exact", EncodeRoundtrip));
        tests.Add(new TestCase("eip/struct_encode_rejects_unknown_member", EncodeRejectsUnknownMember));
        tests.Add(new TestCase("eip/struct_handle_resolve_three_levels", HandleResolveThreeLevels));
        tests.Add(new TestCase("eip/struct_handle_resolve_fails_loudly", HandleResolveFails));
    }

    // ---- ValueStruct ----

    private static Task OrdinalLookup(TestContext t)
    {
        // Ordinal 口径：大小写不同就是不同成员；插入顺序原样保留。
        var vs = ValueStruct.Create(new[]
        {
            new KeyValuePair<string, DataValue>("Speed", DataValue.Number(DataType.Float, 1.5)),
            new KeyValuePair<string, DataValue>("speed", DataValue.Number(DataType.Float, 2.5)),
            new KeyValuePair<string, DataValue>("Run", DataValue.Boolean(true)),
        });

        t.Equal("Speed,speed,Run", string.Join(",", vs.Members.Keys), "member order and case are preserved");
        t.Equal(1.5, vs["Speed"].AsNumber(), "exact-case member resolves");
        t.Equal(2.5, vs["speed"].AsNumber(), "a case-different member is a distinct entry");
        t.Ok(!vs.TryGet("SPEED", out _), "no case-insensitive fallback");

        return Task.CompletedTask;
    }

    // ---- 模板解析 ----

    private static Task TemplateParsesMembers(TestContext t)
    {
        var template = CipStructCodec.ParseTemplate(BuildTemplate(), Handle);

        t.Equal(Handle, template.Handle, "handle comes from the caller, not the reply");
        t.Equal("MyUDT", template.TypeName, "leading name string is the UDT type name");
        t.Equal(5, template.MemberCount, "member count from the template header");
        t.Equal(StructureSize, template.StructureSize, "structure size from the template header");
        t.Equal(208, template.TemplateSize, "template size is copied in words");

        var names = template.Members.Select(m => m.Name).ToArray();
        t.Equal("Count,Speed,Flags,Values,Text", string.Join(",", names), "member names come after the entries");

        AssertMember(t, template.Members[0], "Count", 0xC4, bitOffset: 0, bitLength: 32, DataType.Int);
        AssertMember(t, template.Members[1], "Speed", 0xCA, bitOffset: 32, bitLength: 32, DataType.Float);
        AssertMember(t, template.Members[3], "Values", 0xC3, bitOffset: 80, bitLength: 48, DataType.Short);

        // 截断到成员项中间：必须报协议错，不能读越界。
        var ex = t.Throws<DriverException>(
            () => CipStructCodec.ParseTemplate(BuildTemplate().AsSpan(0, 20), Handle),
            "a reply truncated inside the member entries is rejected");
        t.Equal(ErrorKind.Protocol, ex.Kind, "truncated template is a protocol error");

        return Task.CompletedTask;
    }

    private static Task TemplateBoolAliasBit(TestContext t)
    {
        // 两个 BOOL 别名指向同一字节的 bit3（info 低 3 位是位号，11 & 0x07 = 3）。
        var template = CipStructCodec.ParseTemplate(
            BuildTemplate(
                structureSize: 16,
                ("Run", 3, 0xC1, 8u),
                ("Fault", 11, 0xC1, 8u),
                typeName: "Bools"),
            0x0304);

        t.Equal(2, template.MemberCount, "two bool members");
        AssertMember(t, template.Members[0], "Run", 0xC1, bitOffset: 8 * 8 + 3, bitLength: 1, DataType.Bool);
        AssertMember(t, template.Members[1], "Fault", 0xC1, bitOffset: 8 * 8 + 3, bitLength: 1, DataType.Bool);

        var bytes = new byte[16];
        bytes[8] = 0x08; // bit3
        var value = CipStructCodec.Decode(bytes, template);
        t.Ok(value["Run"].AsBool(), "bit3 sets Run");
        t.Ok(value["Fault"].AsBool(), "the same bit also reads as Fault");

        bytes[8] = 0x00;
        var cleared = CipStructCodec.Decode(bytes, template);
        t.Ok(!cleared["Run"].AsBool(), "clearing the bit clears Run");
        t.Ok(!cleared["Fault"].AsBool(), "clearing the bit clears Fault");

        return Task.CompletedTask;
    }

    private static Task TemplateString(TestContext t)
    {
        var template = CipStructCodec.ParseTemplate(
            BuildTemplate(
                structureSize: 88,
                ("Text", 0, 0x0FCE, 0u),
                typeName: "ASCIISTRING82"),
            0x0FCE);

        t.Equal("STRING", template.TypeName, "the built-in 0x0FCE template is named STRING");
        AssertMember(t, template.Members[0], "Text", 0x0FCE, bitOffset: 0, bitLength: 88 * 8, DataType.String);

        var bytes = new byte[88];
        BinaryPrimitives.WriteInt32LittleEndian(bytes.AsSpan(0, 4), 2);
        bytes[4] = (byte)'A';
        bytes[5] = (byte)'B';

        var value = CipStructCodec.Decode(bytes, template);
        t.Equal(DataType.String, value["Text"].Type, "STRING member keeps its type");
        t.Equal("AB", value["Text"].Text, "LEN decides how many DATA bytes are text");

        // LEN 超出 82 字节 DATA 区：报协议错，不用 0 填充掩盖。
        BinaryPrimitives.WriteInt32LittleEndian(bytes.AsSpan(0, 4), 83);
        var ex = t.Throws<DriverException>(
            () => CipStructCodec.Decode(bytes, template),
            "an impossible STRING LEN is rejected");
        t.Equal(ErrorKind.Protocol, ex.Kind, "LEN overflow is a protocol error");

        return Task.CompletedTask;
    }

    // ---- 解码 ----

    private static Task DecodeScalarsByOffset(TestContext t)
    {
        var template = CipStructCodec.ParseTemplate(BuildTemplate(), Handle);
        var value = CipStructCodec.Decode(BuildValueBytes(), template);

        t.Equal(DataType.Int, value["Count"].Type, "Count is DINT");
        t.Equal(42d, value["Count"].AsNumber(), "Count reads at byte offset 0");
        t.Equal(DataType.Float, value["Speed"].Type, "Speed is REAL");
        t.Equal(1.5d, value["Speed"].AsNumber(), "Speed reads at byte offset 4");
        t.Equal(DataType.Short, value["Values"].Type, "Values is INT[3]");
        t.Equal("1,2,3", string.Join(",", value["Values"].Array!), "array members keep element order");

        // 值字节短于 StructureSize：宁可报错也不读越界。
        var ex = t.Throws<DriverException>(
            () => CipStructCodec.Decode(new byte[StructureSize - 1], template),
            "a short struct value is rejected");
        t.Equal(ErrorKind.Protocol, ex.Kind, "short value is a protocol error");

        return Task.CompletedTask;
    }

    private static Task DecodeBoolAndArray(TestContext t)
    {
        var template = CipStructCodec.ParseTemplate(
            BuildTemplate(
                structureSize: 8,
                ("Ready", 0, 0xC1, 0u),
                ("Pair", 2, 0xC3, 2u),
                typeName: "Bits"),
            0x0506);

        var bytes = new byte[8];
        bytes[0] = 0x01; // Ready = bit0
        BinaryPrimitives.WriteInt16LittleEndian(bytes.AsSpan(2, 2), -1);
        BinaryPrimitives.WriteInt16LittleEndian(bytes.AsSpan(4, 2), 2);

        var value = CipStructCodec.Decode(bytes, template);
        t.Ok(value["Ready"].AsBool(), "BOOL bit0 is true");
        t.Equal("-1,2", string.Join(",", value["Pair"].Array!), "INT[2] decodes both elements");

        return Task.CompletedTask;
    }

    // ---- 编码 ----

    private static Task EncodeRoundtrip(TestContext t)
    {
        var template = CipStructCodec.ParseTemplate(BuildTemplate(), Handle);
        var original = BuildValueBytes();
        var value = CipStructCodec.Decode(original, template);

        var encoded = CipStructCodec.Encode(value, template);

        t.Equal(StructureSize, encoded.Length, "encoding always fills the official structure size");
        t.Equal(Convert.ToHexString(original), Convert.ToHexString(encoded),
            "re-encoding the decoded struct is byte-exact (padding included)");

        // 数组元素数与模板不符：报地址错，不静默补零或截断。
        var wrongArray = ValueStruct.Create(new[]
        {
            new KeyValuePair<string, DataValue>("Count", DataValue.Number(DataType.Int, 42)),
            new KeyValuePair<string, DataValue>("Speed", DataValue.Number(DataType.Float, 1.5)),
            new KeyValuePair<string, DataValue>("Flags", DataValue.Boolean(true)),
            new KeyValuePair<string, DataValue>("Values", DataValue.Numbers(DataType.Short, new double[] { 1, 2 })),
            new KeyValuePair<string, DataValue>("Text", DataValue.String("AB")),
        });
        var ex = t.Throws<DriverException>(
            () => CipStructCodec.Encode(wrongArray, template),
            "an array shorter than the template is rejected");
        t.Equal(ErrorKind.Address, ex.Kind, "array length mismatch is an address error");

        return Task.CompletedTask;
    }

    private static Task EncodeRejectsUnknownMember(TestContext t)
    {
        var template = CipStructCodec.ParseTemplate(BuildTemplate(), Handle);
        var missing = ValueStruct.Create(new[]
        {
            new KeyValuePair<string, DataValue>("Count", DataValue.Number(DataType.Int, 42)),
            new KeyValuePair<string, DataValue>("Speed", DataValue.Number(DataType.Float, 1.5)),
            new KeyValuePair<string, DataValue>("Flags", DataValue.Boolean(true)),
            new KeyValuePair<string, DataValue>("Values", DataValue.Numbers(DataType.Short, new double[] { 1, 2, 3 })),
        });

        var ex = t.Throws<DriverException>(
            () => CipStructCodec.Encode(missing, template),
            "a missing UDT member is rejected");
        t.Equal(ErrorKind.Address, ex.Kind, "missing member is an address error");
        t.Contains(ex.Message, "Text", "the error names the missing member");

        return Task.CompletedTask;
    }

    // ---- 句柄三级解析 ----

    private static Task HandleResolveThreeLevels(TestContext t)
    {
        var cache = new CipStructTemplateCache();
        var template = CipStructCodec.ParseTemplate(BuildTemplate(), Handle);

        try
        {
            // ① 缓存匹配：crc 本身就是已登记句柄（如预定义 STRING）。
            cache.Put(0x0FCE, template);
            t.Ok(cache.TryResolve(0, "anything", 0x0FCE, out var byCrc), "level 1 resolves by the crc itself");
            t.Equal((ushort)0x0FCE, byCrc, "level 1 returns the crc as the handle");

            // ② 实例号直取。
            cache.Put(0x0200, template);
            t.Ok(cache.TryResolve(0x0200, "anything", 0xFFFF, out var byInstance), "level 2 resolves by instance id");
            t.Equal((ushort)0x0200, byInstance, "level 2 returns the instance id as the handle");

            // ③ 符号树反查：0x55 登记的 FullName → 实例号。
            CipSymbolRegistry.Register(new CipSymbolNode(
                "Program:Main.MyUDT", "MyUDT", 0x0200, 0x0FFF,
                SymbolExternalAccess.ReadWrite, new List<CipSymbolNode>(), Loaded: true));
            t.Ok(cache.TryResolve(-1, "Program:Main.MyUDT", 0x0000, out var byName), "level 3 resolves by symbol name");
            t.Equal((ushort)0x0200, byName, "level 3 maps the name to the registered instance id");
        }
        finally
        {
            cache.Clear();
        }

        return Task.CompletedTask;
    }

    private static Task HandleResolveFails(TestContext t)
    {
        var cache = new CipStructTemplateCache();
        try
        {
            var ex = t.Throws<DriverException>(
                () => cache.TryResolve(7, "Program:Main.Unknown", 0x1234, out _),
                "an unresolvable handle is an error, not a silent false");
            t.Equal(ErrorKind.Address, ex.Kind, "unresolved handle is an address error");
            t.Contains(ex.Message, "Program:Main.Unknown", "the error names the tag");
            t.Contains(ex.Message, "0x1234", "the error carries the crc");
        }
        finally
        {
            cache.Clear();
        }

        return Task.CompletedTask;
    }

    // ---- 夹具 ----

    /// <summary>
    /// 模板数据头形态：u16 句柄 + u16 成员数 + u16 结构大小 + u16 模板大小(字)，
    /// 随后每个成员 8B（info u16 + rawType u16 + byteOffset u32），最后是 NUL 分隔的名字串。
    /// </summary>
    private static byte[] BuildTemplate(
        int structureSize = StructureSize,
        params (string Name, ushort Info, ushort RawType, uint Offset)[] members)
    {
        if (members.Length == 0)
        {
            members = new[]
            {
                ("Count", (ushort)0, (ushort)0xC4, 0u),
                ("Speed", (ushort)0, (ushort)0xCA, 4u),
                ("Flags", (ushort)3, (ushort)0xC1, 8u),
                ("Values", (ushort)3, (ushort)0xC3, 10u),
                ("Text", (ushort)0, (ushort)0x0FCE, 16u),
            };
        }

        return BuildTemplateCore(structureSize, members, typeName: "MyUDT");
    }

    private static byte[] BuildTemplate(
        int structureSize,
        (string Name, ushort Info, ushort RawType, uint Offset) member,
        string typeName)
        => BuildTemplateCore(structureSize, new[] { member }, typeName);

    private static byte[] BuildTemplate(
        int structureSize,
        (string Name, ushort Info, ushort RawType, uint Offset) first,
        (string Name, ushort Info, ushort RawType, uint Offset) second,
        string typeName)
        => BuildTemplateCore(structureSize, new[] { first, second }, typeName);

    private static byte[] BuildTemplateCore(
        int structureSize,
        (string Name, ushort Info, ushort RawType, uint Offset)[] members,
        string typeName)
    {
        var names = new List<string> { typeName };
        names.AddRange(members.Select(m => m.Name));
        var nameBytes = Encoding.Latin1.GetBytes(string.Join("\0", names) + '\0');

        var buffer = new byte[8 + members.Length * 8 + nameBytes.Length];
        BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(0, 2), Handle);
        BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(2, 2), (ushort)members.Length);
        BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(4, 2), (ushort)structureSize);
        BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(6, 2), (ushort)(structureSize * 2)); // 模板大小（字）

        var o = 8;
        foreach (var member in members)
        {
            BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(o, 2), member.Info);
            BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(o + 2, 2), member.RawType);
            BinaryPrimitives.WriteUInt32LittleEndian(buffer.AsSpan(o + 4, 4), member.Offset);
            o += 8;
        }

        nameBytes.CopyTo(buffer, o);
        return buffer;
    }

    /// <summary>与 <see cref="BuildTemplate"/> 对应的值字节：DINT 42 / REAL 1.5 / bit3 / INT[3] / "AB"。</summary>
    private static byte[] BuildValueBytes()
    {
        var bytes = new byte[StructureSize];
        BinaryPrimitives.WriteInt32LittleEndian(bytes.AsSpan(0, 4), 42);
        BinaryPrimitives.WriteSingleLittleEndian(bytes.AsSpan(4, 4), 1.5f);
        bytes[8] = 0x08; // Flags bit3
        BinaryPrimitives.WriteInt16LittleEndian(bytes.AsSpan(10, 2), 1);
        BinaryPrimitives.WriteInt16LittleEndian(bytes.AsSpan(12, 2), 2);
        BinaryPrimitives.WriteInt16LittleEndian(bytes.AsSpan(14, 2), 3);
        BinaryPrimitives.WriteInt32LittleEndian(bytes.AsSpan(16, 4), 2);
        bytes[20] = (byte)'A';
        bytes[21] = (byte)'B';
        return bytes;
    }

    private static void AssertMember(
        TestContext t, CipStructMember member,
        string name, ushort rawType, int bitOffset, int bitLength, DataType dataType)
    {
        t.Equal(name, member.Name, $"{name}: member name");
        t.Equal(rawType, member.RawType, $"{name}: raw type word");
        t.Equal(bitOffset, member.BitOffset, $"{name}: absolute bit offset");
        t.Equal(bitLength, member.BitLength, $"{name}: bit length");
        t.Equal(dataType, member.DataType, $"{name}: mapped data type");
    }
}
