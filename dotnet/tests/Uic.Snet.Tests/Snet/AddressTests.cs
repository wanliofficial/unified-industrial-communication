using Uic.Tests;
using Snet.Model.data;
using Snet.Model.@enum;

namespace Snet;

/// <summary>
/// 地址模型契约（Address / AddressDetails / AddressValue）。
///
/// 地址是 Snet 里「网关 ↔ 驱动」之间的通用语言：驱动拿到的是同一份
/// AddressDetails，返回的是同一份 AddressValue（逐点 Quality）。这里钉住
/// 默认值、拷贝语义与 GetSimplify 的 9 字段保真——它们是子项目 1 引擎
/// 从「6 态质量」映射健康状态的唯一信息来源。
/// </summary>
internal static class AddressTests
{
    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/address/checkaddress", V(CheckAddress)));
        tests.Add(new TestCase("snet/address/remove_virtual_and_count", V(RemoveVirtualAndCount)));
        tests.Add(new TestCase("snet/address/get_address_info", V(GetAddressInfo)));
        tests.Add(new TestCase("snet/address/details_defaults", V(DetailsDefaults)));
        tests.Add(new TestCase("snet/address/value_set_copies_base", V(ValueSetCopiesBase)));
        tests.Add(new TestCase("snet/address/value_getdetails", V(ValueGetDetails)));
        tests.Add(new TestCase("snet/address/value_simplify_roundtrip", V(ValueSimplifyRoundtrip)));
        tests.Add(new TestCase("snet/address/sn_is_upper_n", V(SnIsUpperN)));
    }

    private static void CheckAddress(TestContext t)
    {
        var ok = new Address { AddressArray = new() { new("D100", DataType.Int16) } };
        t.Ok(ok.CheckAddress(), "全部有地址名 → true");

        var missing = new Address { AddressArray = new() { new("", DataType.Int16) } };
        t.Ok(!missing.CheckAddress(), "空地址名 → false");

        var nul = new Address { AddressArray = new() { new AddressDetails() } };
        t.Ok(!nul.CheckAddress(), "未设置地址名 → false");

        var empty = new Address { AddressArray = new() };
        t.Ok(empty.CheckAddress(), "空列表 → true（无空地址名）");
    }

    private static void RemoveVirtualAndCount(TestContext t)
    {
        var addr = new Address
        {
            AddressArray = new()
            {
                new("D1", DataType.Int16) { AddressType = AddressType.Reality },
                new("V1", DataType.Int16) { AddressType = AddressType.VirtualStatic },
                new("D2", DataType.Int16) { AddressType = AddressType.Reality },
                new("V2", DataType.Int16) { AddressType = AddressType.VirtualDynamic_Random },
            }
        };

        t.Equal(2, addr.GetRealityAddressCount(), "只数 Reality");
        var real = addr.RemoveVirtualAddress();
        t.Equal(2, real.Count, "筛选后仅 Reality");
        t.Ok(real.All(d => d.AddressType == AddressType.Reality), "结果全为 Reality");
        t.Equal(4, addr.AddressArray.Count, "原列表不被改动");
    }

    private static void GetAddressInfo(TestContext t)
    {
        var addr = new Address
        {
            AddressArray = new()
            {
                new("D100", DataType.Int16) { AddressAnotherName = "温度" },
            }
        };

        t.Ok(addr.GetAddressInfo("D100", null) is not null, "按地址名查到");
        t.Ok(addr.GetAddressInfo(null, "温度") is not null, "按别名查到");
        t.Ok(addr.GetAddressInfo(null, null) is null, "两者皆 null → null");
        t.Ok(addr.GetAddressInfo("nope", "nope") is null, "查不到 → null");
    }

    private static void DetailsDefaults(TestContext t)
    {
        var d = new AddressDetails("D1", DataType.Int16);
        t.Equal(DataType.Int16, d.AddressDataType, "数据类型透传");
        t.Equal((ushort)1, d.Length, "Length 默认 1");
        t.Equal(EncodingType.UTF8, d.EncodingType, "编码默认 UTF8");
        t.Equal(AddressType.Reality, d.AddressType, "类型默认 Reality");
        t.Ok(d.IsEnable, "默认启用");

        var withEnc = new AddressDetails("D2", DataType.String, encodingType: EncodingType.ANSI);
        t.Equal(EncodingType.ANSI, withEnc.EncodingType, "显式编码");
        t.Equal((ushort)10, new AddressDetails("D3", DataType.IntArray, length: 10).Length, "显式长度");
    }

    private static void ValueSetCopiesBase(TestContext t)
    {
        var details = new AddressDetails("D100", DataType.Float, length: 2, encodingType: EncodingType.GB2312)
        {
            AddressAnotherName = "温度",
            AddressDescribe = "炉温",
            IsEnable = false,
            AddressType = AddressType.Reality,
        };
        var v = new AddressValue().SET(details);
        t.Equal("D100", v.AddressName, "AddressName 复制");
        t.Equal(DataType.Float, v.AddressDataType, "DataType 复制");
        t.Equal((ushort)2, v.Length, "Length 复制");
        t.Equal(EncodingType.GB2312, v.EncodingType, "Encoding 复制");
        t.Equal("温度", v.AddressAnotherName, "别名复制");
        t.Equal("炉温", v.AddressDescribe, "描述复制");
        t.Ok(!v.IsEnable, "启用位复制");
    }

    private static void ValueGetDetails(TestContext t)
    {
        var now = DateTime.Now;
        var v = new AddressValue(QualityType.Normal, 42.5f, new byte[] { 0x42, 0x2A }, "正常", now);
        var q = v.GetDetails(out object? rv, out object? ov, out string? msg, out DateTime? time);
        t.Equal(QualityType.Normal, q, "返回 Quality");
        t.Equal(42.5f, rv, "ResultValue");
        t.Ok(ov is byte[], "OriginalValue 原样");
        t.Equal("正常", msg, "Message");
        t.Equal(now, time, "Time");

        var d = new AddressValue();
        t.Equal(QualityType.None, d.Quality, "默认 Quality None");
    }

    private static void ValueSimplifyRoundtrip(TestContext t)
    {
        var when = new DateTime(2026, 12, 6, 1, 2, 3, DateTimeKind.Local);
        var v = new AddressValue(QualityType.Normal, 42.5f, new byte[] { 0x42, 0x2A }, "正常", when)
            .SET(new AddressDetails("D100", DataType.Float, length: 2, encodingType: EncodingType.ANSI));

        var s = v.GetSimplify();
        t.Equal(v.SN, s.SN, "SN");
        t.Equal("D100", s.Add, "Add=AddressName");
        t.Equal((ushort)2, s.L, "L");
        t.Equal(EncodingType.ANSI, s.ENC, "ENC");
        t.Equal(QualityType.Normal, s.Q, "Q");
        t.Equal("正常", s.Msg, "Msg");
        t.Equal("42.5", s.VAL, "VAL 为数值的 JSON 字符串");
        t.Equal(when.Ticks, s.Ts, "Ts 保真为本地 ticks");
        t.Equal(DataType.Float, s.DT, "DT");
    }

    private static void SnIsUpperN(TestContext t)
    {
        var sn = new AddressDetails().SN;
        t.Equal(32, sn.Length, "SN 为 32 位 N 格式");
        t.Ok(sn.All(c => (c >= '0' && c <= '9') || (c >= 'A' && c <= 'F')), "SN 为全大十六进制");
    }
}