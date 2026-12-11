using System.Buffers.Binary;
using System.IO.Compression;
using System.Text;
using System.Xml.Linq;
using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>
/// Rockwell .acd 工程归档离线解析。ACD 不是 ZIP：文本头 / 文件数据区（单文件可 gzip，魔数 1F8B）/
/// 尾部文件表（每条目 528B = 520B UTF-16 文件名 + u32 长度 + u32 偏移）。
/// 树取 TagInfo.XML（UTF-16，根 LogixTagInfo）递归展开；权限取 Comps.Dat 的 RxTag 记录
/// （现代 u16@48、v20 遗留 u16@0x21E）。数组维度只信 XML，不伪造过程值。
/// 纯函数式：只依赖传入流，不做连接、不发包。
/// </summary>
public static class AcdArchiveReader
{
    private const int FileTableEntryBytes = 528;
    private const int FileNameBytes = 520;
    private const int LengthFieldOffset = 520;
    private const int OffsetFieldOffset = 524;
    private const string TagInfoFileName = "TagInfo.XML";
    private const string CompsFileName = "Comps.Dat";
    private static readonly byte[] RxTagMarker = Encoding.ASCII.GetBytes("RxTag");

    public static AcdSymbolTree Read(string path)
    {
        ArgumentException.ThrowIfNullOrEmpty(path);
        using var stream = File.OpenRead(path);
        return Read(stream);
    }

    public static AcdSymbolTree Read(Stream archive)
    {
        ArgumentNullException.ThrowIfNull(archive);
        if (!archive.CanRead)
            throw DriverException.Address(EipConstants.ProtocolName, "acd.read", "archive stream is not readable");

        byte[] bytes;
        using (var buffer = new MemoryStream())
        {
            archive.CopyTo(buffer);
            bytes = buffer.ToArray();
        }
        if (bytes.Length < FileTableEntryBytes)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "acd.read",
                $"archive is {bytes.Length} bytes, shorter than one {FileTableEntryBytes}-byte file-table entry");

        var table = ParseFileTable(bytes);
        if (table.Count == 0)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "acd.read",
                "no valid 528-byte file-table entries found at archive tail");

        var tagInfoBytes = ExtractFile(bytes, table, TagInfoFileName)
            ?? throw DriverException.ProtocolError(EipConstants.ProtocolName, "acd.read",
                $"{TagInfoFileName} not found in archive file table");

        var xml = DecodeXml(tagInfoBytes);
        var tags = ParseTagInfo(xml);

        var compsBytes = ExtractFile(bytes, table, CompsFileName);
        if (compsBytes is not null && compsBytes.Length > 0)
        {
            var rxNone = ParseRxTagNoneNames(compsBytes);
            if (rxNone.Count > 0)
            {
                for (var i = 0; i < tags.Count; i++)
                {
                    if (rxNone.Contains(tags[i].Name) && !tags[i].Hidden)
                        tags[i] = tags[i] with { Hidden = true };
                }
            }
        }

        return new AcdSymbolTree(tags);
    }

    /// <summary>从归档尾部往前扫描连续的 528B 文件表条目；遇到无效条目即停。</summary>
    private static List<(string Name, int Offset, int Length)> ParseFileTable(byte[] data)
    {
        var entries = new List<(string, int, int)>();
        var pos = data.Length - FileTableEntryBytes;
        while (pos >= 0)
        {
            var length = BinaryPrimitives.ReadInt32LittleEndian(data.AsSpan(pos + LengthFieldOffset, 4));
            var offset = BinaryPrimitives.ReadInt32LittleEndian(data.AsSpan(pos + OffsetFieldOffset, 4));
            if (length <= 0 || offset < 0 || offset > data.Length - FileTableEntryBytes || offset + length > pos)
                break;

            var name = DecodeUtf16FileName(data.AsSpan(pos, FileNameBytes));
            if (!LooksLikeFileName(name)) break;

            entries.Add((name, offset, length));
            pos -= FileTableEntryBytes;
        }

        entries.Reverse();
        return entries;
    }

    private static string DecodeUtf16FileName(ReadOnlySpan<byte> raw)
    {
        var encoding = Encoding.Unicode; // 默认 UTF-16LE
        var start = 0;
        if (raw.Length >= 2 && raw[0] == 0xFF && raw[1] == 0xFE) { encoding = Encoding.Unicode; start = 2; }
        else if (raw.Length >= 2 && raw[0] == 0xFE && raw[1] == 0xFF) { encoding = Encoding.BigEndianUnicode; start = 2; }

        var text = encoding.GetString(raw[start..]);
        var nul = text.IndexOf('\0');
        return (nul >= 0 ? text[..nul] : text).Trim();
    }

    private static bool LooksLikeFileName(string name)
        => name.Length is > 0 and <= 260
           && name.Contains('.')
           && name.All(c => !char.IsControl(c));

    private static byte[]? ExtractFile(
        byte[] data, IReadOnlyList<(string Name, int Offset, int Length)> table, string wanted)
    {
        foreach (var entry in table)
        {
            var basename = entry.Name.Replace('\\', '/').Split('/').Last();
            if (!string.Equals(basename, wanted, StringComparison.OrdinalIgnoreCase)) continue;
            if (entry.Offset < 0 || entry.Length < 0 || entry.Offset + entry.Length > data.Length)
                throw DriverException.ProtocolError(EipConstants.ProtocolName, "acd.read",
                    $"file-table entry '{entry.Name}' points outside archive");

            var raw = data.AsSpan(entry.Offset, entry.Length);
            if (raw.Length >= 2 && raw[0] == 0x1F && raw[1] == 0x8B)
            {
                try
                {
                    using var input = new MemoryStream(raw.ToArray(), writable: false);
                    using var gzip = new GZipStream(input, CompressionMode.Decompress);
                    using var output = new MemoryStream();
                    gzip.CopyTo(output);
                    return output.ToArray();
                }
                catch (InvalidDataException ex)
                {
                    throw new DriverException(ErrorKind.Protocol, EipConstants.ProtocolName, "acd.read",
                        $"gzip member '{entry.Name}' is corrupt", inner: ex);
                }
            }
            return raw.ToArray();
        }
        return null;
    }

    private static XDocument DecodeXml(byte[] bytes)
    {
        var encoding = Encoding.Unicode;
        var start = 0;
        if (bytes.Length >= 3 && bytes[0] == 0xEF && bytes[1] == 0xBB && bytes[2] == 0xBF) { encoding = Encoding.UTF8; start = 3; }
        else if (bytes.Length >= 2 && bytes[0] == 0xFF && bytes[1] == 0xFE) { encoding = Encoding.Unicode; start = 2; }
        else if (bytes.Length >= 2 && bytes[0] == 0xFE && bytes[1] == 0xFF) { encoding = Encoding.BigEndianUnicode; start = 2; }

        var text = encoding.GetString(bytes, start, bytes.Length - start);
        try { return XDocument.Parse(text, LoadOptions.None); }
        catch (System.Xml.XmlException ex)
        {
            throw new DriverException(ErrorKind.Protocol, EipConstants.ProtocolName, "acd.read",
                "TagInfo.XML is not well-formed", inner: ex);
        }
    }

    private static List<AcdTagInfo> ParseTagInfo(XDocument doc)
    {
        var result = new List<AcdTagInfo>();
        var seen = new HashSet<string>(StringComparer.Ordinal);

        void Add(string? name, string? dataType, string? rawType, IReadOnlyList<int> dims, bool hidden, bool explicitTag)
        {
            if (string.IsNullOrWhiteSpace(name)) return;
            if (!seen.Add(name))
            {
                // 显式 <Tag> 优先覆盖同名的 UDT 成员展开项。
                if (!explicitTag) return;
                result.RemoveAll(t => string.Equals(t.Name, name, StringComparison.Ordinal));
            }
            result.Add(new AcdTagInfo(name, string.IsNullOrWhiteSpace(dataType) ? "UNKNOWN" : dataType,
                dims, rawType, hidden));
        }

        // ① 显式标签：<Tag>/<TagName>/<Symbol>。维度只取 XML 属性或子 Dimension 元素。
        foreach (var element in doc.Descendants())
        {
            var local = element.Name.LocalName;
            if (!local.Equals("Tag", StringComparison.OrdinalIgnoreCase) &&
                !local.Equals("TagName", StringComparison.OrdinalIgnoreCase) &&
                !local.Equals("Symbol", StringComparison.OrdinalIgnoreCase)) continue;

            var name = Attr(element, "Name", "TagName", "SymbolName");
            var type = Attr(element, "DataType", "Type", "DataTypeName", "TypeName");
            var raw = Attr(element, "RawType", "TypeCode", "CipType");
            var dims = DimensionsOf(element);
            var hidden = IsHidden(element, name);
            Add(name, type, raw, dims, hidden, true);
        }

        // ② UDT/结构定义展开：<DataType>/<UDT>/<Structure> 下的 <Member>/<Element>，递归嵌套。
        foreach (var definition in doc.Descendants())
        {
            var local = definition.Name.LocalName;
            if (!local.Equals("DataType", StringComparison.OrdinalIgnoreCase) &&
                !local.Equals("UDT", StringComparison.OrdinalIgnoreCase) &&
                !local.Equals("Structure", StringComparison.OrdinalIgnoreCase)) continue;
            ExpandMembers(definition, Attr(definition, "Name", "DataTypeName") ?? string.Empty, Add);
        }

        return result;
    }

    private static void ExpandMembers(
        XElement parent, string prefix,
        Action<string?, string?, string?, IReadOnlyList<int>, bool, bool> add)
    {
        foreach (var child in parent.Elements())
        {
            var local = child.Name.LocalName;
            if (!local.Equals("Member", StringComparison.OrdinalIgnoreCase) &&
                !local.Equals("Element", StringComparison.OrdinalIgnoreCase) &&
                !local.Equals("Field", StringComparison.OrdinalIgnoreCase)) continue;

            var memberName = Attr(child, "Name", "MemberName");
            if (string.IsNullOrWhiteSpace(memberName)) continue;
            // TIMER 的 CTL 在 TagInfo.XML 记作 Control/DINT，与 CIP 模板名不一致，统一归一。
            if (string.Equals(memberName, "Control", StringComparison.Ordinal) &&
                prefix.Contains("TIMER", StringComparison.OrdinalIgnoreCase)) memberName = "CTL";

            var fullName = string.IsNullOrEmpty(prefix) ? memberName : $"{prefix}.{memberName}";
            var type = Attr(child, "DataType", "Type", "DataTypeName", "TypeName");
            var raw = Attr(child, "RawType", "TypeCode", "CipType");
            var dims = DimensionsOf(child);
            add(fullName, type, raw, dims, IsHidden(child, memberName), false);

            // 嵌套 UDT：成员自身带 <DataType>/<Members> 子节点时继续递归。
            ExpandMembers(child, fullName, add);
        }
    }

    private static IReadOnlyList<int> DimensionsOf(XElement element)
    {
        var text = Attr(element, "ArrayDimensions", "Dimensions", "Dim", "ArrayDim", "Dimension");
        var dims = new List<int>();
        if (!string.IsNullOrWhiteSpace(text))
        {
            foreach (var part in text.Split(new[] { ',', ' ', '[', ']', '(', ')' }, StringSplitOptions.RemoveEmptyEntries))
                if (int.TryParse(part, out var n) && n > 0) dims.Add(n);
        }

        foreach (var child in element.Elements())
        {
            if (!child.Name.LocalName.Equals("Dimension", StringComparison.OrdinalIgnoreCase) &&
                !child.Name.LocalName.Equals("ArrayDimension", StringComparison.OrdinalIgnoreCase)) continue;
            var raw = child.Value;
            var length = Attr(child, "Length", "Count", "Size", "Upper");
            if (int.TryParse(length ?? raw, out var n) && n > 0) dims.Add(n);
        }
        return dims;
    }

    private static bool IsHidden(XElement element, string? name)
    {
        var flag = Attr(element, "Hidden", "Hide", "IsHidden", "Private");
        if (bool.TryParse(flag, out var hidden) && hidden) return true;
        var access = Attr(element, "Access", "ExternalAccess");
        if (string.Equals(access, "None", StringComparison.OrdinalIgnoreCase)) return true;
        return name is not null &&
               (name.StartsWith("ZZZZ", StringComparison.Ordinal) || name.StartsWith("__", StringComparison.Ordinal));
    }

    private static string? Attr(XElement element, params string[] names)
    {
        foreach (var name in names)
        {
            foreach (var attribute in element.Attributes())
                if (string.Equals(attribute.Name.LocalName, name, StringComparison.OrdinalIgnoreCase))
                    return attribute.Value;
        }
        return null;
    }

    /// <summary>
    /// 在 Comps.Dat 里找 RxTag 记录，取出权限码为 None(3) 的标签名（供离线树标 Hidden）。
    /// 现代布局权限在标记后 u16@48；v20 遗留布局元数据在 u16@0x21E。只认解出的已知权限码。
    /// </summary>
    private static HashSet<string> ParseRxTagNoneNames(byte[] comps)
    {
        var result = new HashSet<string>(StringComparer.Ordinal);
        const string marker = "RxTag";
        var span = comps.AsSpan();
        var from = 0;
        while (from + marker.Length <= span.Length)
        {
            var index = span[from..].IndexOf(RxTagMarker);
            if (index < 0) break;
            var at = from + index;

            var modern = at + 48 + 2 <= span.Length
                ? BinaryPrimitives.ReadUInt16LittleEndian(span.Slice(at + 48, 2))
                : (ushort)0xFF;
            var legacy = at + 0x21E + 2 <= span.Length
                ? BinaryPrimitives.ReadUInt16LittleEndian(span.Slice(at + 0x21E, 2))
                : (ushort)0xFF;

            if (modern == 3 || legacy == 3)
            {
                var name = BackwardName(span, at);
                if (name.Length > 0) result.Add(name);
            }

            from = at + marker.Length;
        }
        return result;
    }

    /// <summary>从 RxTag 标记往前取紧邻的可打印 ASCII 串作为标签名。</summary>
    private static string BackwardName(ReadOnlySpan<byte> data, int markerAt)
    {
        var end = markerAt;
        var start = end;
        var floor = Math.Max(0, end - 64);
        while (start > floor && IsNameByte(data[start - 1])) start--;
        return Encoding.ASCII.GetString(data[start..end]);
    }

    private static bool IsNameByte(byte b)
        => (b >= (byte)'A' && b <= (byte)'Z') || (b >= (byte)'a' && b <= (byte)'z') ||
           (b >= (byte)'0' && b <= (byte)'9') || b is (byte)'_' or (byte)'.' or (byte)':';
}
