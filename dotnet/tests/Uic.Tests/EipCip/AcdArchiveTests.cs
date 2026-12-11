using System.Buffers.Binary;
using System.IO.Compression;
using System.Text;
using Uic.Codec.EipCip;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// Wave 5 `.acd` 离线解析：末尾 528B 文件表、TagInfo.XML 递归展开、Comps.Dat 的
/// RxTag 权限（现代 u16@48 / v20 遗留 u16@0x21E）、gzip 成员、截断与缺文件。
/// 夹具在测试内按归档布局手写，不落二进制也不依赖真实工程文件。
/// </summary>
internal static class AcdArchiveTests
{
    private const string TagInfoXml = """
        <?xml version="1.0" encoding="utf-16"?>
        <LogixTagInfo>
          <Tag Name="Program:Main.Counter" DataType="DINT" />
          <Tag Name="Program:Main.Array" DataType="INT" ArrayDimensions="3" />
          <Tag Name="Program:Main.Visible" DataType="REAL" />
          <Tag Name="Program:Main.HiddenByComps" DataType="DINT" />
          <Tag Name="__Internal" DataType="DINT" />
          <DataType Name="MyUDT">
            <Member Name="Speed" DataType="REAL" />
            <Member Name="Run" DataType="BOOL" />
          </DataType>
        </LogixTagInfo>
        """;

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("acd/reads_tag_xml_tree", ReadsTagXmlTree));
        tests.Add(new TestCase("acd/reads_external_access_comps", ReadsExternalAccessComps));
        tests.Add(new TestCase("acd/reads_legacy_v20_access", ReadsLegacyAccess));
        tests.Add(new TestCase("acd/reads_gzip_member", ReadsGzipMember));
        tests.Add(new TestCase("acd/rejects_truncated_archive", RejectsTruncatedArchive));
    }

    private static Task ReadsTagXmlTree(TestContext t)
    {
        var tree = AcdArchiveReader.Read(new MemoryStream(BuildArchive(TagXmlBytes())));

        t.Ok(tree.TryFind("Program:Main.Counter", out var counter), "explicit tag is indexed");
        t.Equal("DINT", counter.DataType, "explicit tag type comes from XML");
        t.Equal(0, counter.Dimensions.Count, "a scalar has no dimensions");
        t.Ok(!counter.Hidden, "a normal tag is visible");

        t.Ok(tree.TryFind("Program:Main.Array", out var array), "array tag is indexed");
        t.Equal("INT", array.DataType, "array element type");
        t.Equal("3", string.Join(",", array.Dimensions), "dimensions are read from ArrayDimensions");

        // UDT 定义展开出的成员：类型只信 XML，名字带定义前缀。
        t.Ok(tree.TryFind("MyUDT.Speed", out var speed), "UDT member is expanded");
        t.Equal("REAL", speed.DataType, "UDT member type comes from XML");

        t.Ok(tree.TryFind("__Internal", out var internalTag), "reserved-name tag still parses");
        t.Ok(internalTag.Hidden, "__ prefix marks a hidden tag");

        return Task.CompletedTask;
    }

    private static Task ReadsExternalAccessComps(TestContext t)
    {
        var comps = BuildComps("Program:Main.HiddenByComps", modernAccess: 3, legacyAccess: null);
        var tree = AcdArchiveReader.Read(new MemoryStream(BuildArchive(TagXmlBytes(), comps)));

        t.Ok(tree.TryFind("Program:Main.HiddenByComps", out var hidden), "tag is present in XML");
        t.Ok(hidden.Hidden, "RxTag external access = None hides the tag");
        t.Ok(tree.TryFind("Program:Main.Visible", out var visible), "another tag is present");
        t.Ok(!visible.Hidden, "a tag not listed by Comps.Dat stays visible");

        // 权限值 0（Read/Write）不能被误判成隐藏。
        var readable = BuildComps("Program:Main.Visible", modernAccess: 0, legacyAccess: null);
        var second = AcdArchiveReader.Read(new MemoryStream(BuildArchive(TagXmlBytes(), readable)));
        t.Ok(second.TryFind("Program:Main.Visible", out var rw), "tag is present");
        t.Ok(!rw.Hidden, "RxTag access 0 leaves the tag visible");

        return Task.CompletedTask;
    }

    private static Task ReadsLegacyAccess(TestContext t)
    {
        // v20 遗留布局：现代偏移是 0，权限只写在 0x21E。
        var comps = BuildComps("Program:Main.HiddenByComps", modernAccess: 0, legacyAccess: 3);
        var tree = AcdArchiveReader.Read(new MemoryStream(BuildArchive(TagXmlBytes(), comps)));

        t.Ok(tree.TryFind("Program:Main.HiddenByComps", out var hidden), "tag is present");
        t.Ok(hidden.Hidden, "legacy u16@0x21E still hides the tag");

        return Task.CompletedTask;
    }

    private static Task ReadsGzipMember(TestContext t)
    {
        var compressed = Gzip(TagXmlBytes());
        t.Equal((byte)0x1F, compressed[0], "fixture really is a gzip member");
        t.Equal((byte)0x8B, compressed[1], "gzip magic second byte");

        var tree = AcdArchiveReader.Read(new MemoryStream(BuildArchive(compressed)));

        t.Ok(tree.TryFind("Program:Main.Counter", out var counter), "gzip-compressed TagInfo.XML is decompressed");
        t.Equal("DINT", counter.DataType, "decompressed XML still carries the type");

        return Task.CompletedTask;
    }

    private static Task RejectsTruncatedArchive(TestContext t)
    {
        // 比一个文件表条目还短。
        var shortArchive = t.Throws<DriverException>(
            () => AcdArchiveReader.Read(new MemoryStream(new byte[100])),
            "an archive shorter than one file-table entry is rejected");
        t.Equal(ErrorKind.Protocol, shortArchive.Kind, "short archive is a protocol error");

        // 恰好 528B 但条目全 0：没有有效文件表。
        t.Throws<DriverException>(
            () => AcdArchiveReader.Read(new MemoryStream(new byte[528])),
            "an archive without a valid file table is rejected");

        // 有文件表但没有 TagInfo.XML。
        var ex = t.Throws<DriverException>(
            () => AcdArchiveReader.Read(new MemoryStream(BuildArchive(tagInfo: null,
                comps: BuildComps("X", modernAccess: 3, legacyAccess: null)))),
            "an archive without TagInfo.XML is rejected");
        t.Equal(ErrorKind.Protocol, ex.Kind, "missing TagInfo.XML is a protocol error");
        t.Contains(ex.Message, "TagInfo.XML", "the error names the missing member");

        // 文件表指向归档之外：不能读越界。
        var outside = BuildArchive(TagXmlBytes());
        var lastEntry = outside.Length - 528;
        BinaryPrimitives.WriteInt32LittleEndian(outside.AsSpan(lastEntry + 524, 4), outside.Length + 100);
        var outsideEx = t.Throws<DriverException>(
            () => AcdArchiveReader.Read(new MemoryStream(outside)),
            "a file-table entry pointing outside the archive is rejected");
        t.Equal(ErrorKind.Protocol, outsideEx.Kind, "out-of-range file entry is a protocol error");

        return Task.CompletedTask;
    }

    // ---- 夹具 ----

    private static byte[] TagXmlBytes() => Encoding.Unicode.GetBytes(TagInfoXml);

    private static byte[] Gzip(byte[] payload)
    {
        using var output = new MemoryStream();
        using (var gzip = new GZipStream(output, CompressionLevel.Optimal, leaveOpen: true))
            gzip.Write(payload, 0, payload.Length);
        return output.ToArray();
    }

    /// <summary>
    /// 归档 = 文件数据区 + 尾部 528B 条目表。每条目：520B UTF-16LE 文件名 + u32 长度 + u32 偏移。
    /// </summary>
    private static byte[] BuildArchive(byte[]? tagInfo, byte[]? comps = null)
    {
        var files = new List<(string Name, byte[] Bytes)>();
        if (tagInfo is not null) files.Add(("TagInfo.XML", tagInfo));
        if (comps is not null) files.Add(("Comps.Dat", comps));

        var dataLength = files.Sum(f => f.Bytes.Length);
        var archive = new byte[dataLength + files.Count * 528];

        var offset = 0;
        var entryAt = dataLength;
        foreach (var (name, bytes) in files)
        {
            bytes.CopyTo(archive, offset);

            var entry = archive.AsSpan(entryAt, 528);
            var nameBytes = Encoding.Unicode.GetBytes(name);
            nameBytes.CopyTo(entry);
            BinaryPrimitives.WriteInt32LittleEndian(entry[520..524], bytes.Length);
            BinaryPrimitives.WriteInt32LittleEndian(entry[524..528], offset);

            offset += bytes.Length;
            entryAt += 528;
        }

        return archive;
    }

    /// <summary>
    /// Comps.Dat 片段：ASCII 标签名 + "RxTag" 标记，权限码按现代 u16@48 / v20 遗留 u16@0x21E 放置。
    /// </summary>
    private static byte[] BuildComps(string name, ushort? modernAccess, ushort? legacyAccess)
    {
        var nameBytes = Encoding.ASCII.GetBytes(name);
        var markerAt = nameBytes.Length;

        var length = markerAt + 4;
        if (modernAccess.HasValue) length = Math.Max(length, markerAt + 48 + 2);
        if (legacyAccess.HasValue) length = Math.Max(length, markerAt + 0x21E + 2);

        var buffer = new byte[length];
        nameBytes.CopyTo(buffer, 0);
        Encoding.ASCII.GetBytes("RxTag").CopyTo(buffer, markerAt);

        if (modernAccess.HasValue)
            BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(markerAt + 48, 2), modernAccess.Value);
        if (legacyAccess.HasValue)
            BinaryPrimitives.WriteUInt16LittleEndian(buffer.AsSpan(markerAt + 0x21E, 2), legacyAccess.Value);

        return buffer;
    }
}
