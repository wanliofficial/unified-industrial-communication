using Uic.Tests;
using Snet.Model.data;
using Snet.Model.@enum;
using Snet.Core.subscribe;

namespace Snet;

/// <summary>
/// 配置模型默认值契约。
///
/// 默认值不是随手填的数字：它们决定「省略配置时网关怎么行为」。例如 BytesModel
/// 默认 DCBA、SCData 默认 ChangeOut=true，任何一处改动都会悄悄改变采集口径。
/// </summary>
internal static class ConfigTests
{
    public static void Register(List<TestCase> tests)
    {
        Func<TestContext, Task> V(Action<TestContext> a) => t => { a(t); return Task.CompletedTask; };
        tests.Add(new TestCase("snet/config/wamodel_defaults", V(WaModelDefaults)));
        tests.Add(new TestCase("snet/config/bytesmodel_defaults", V(BytesModelDefaults)));
        tests.Add(new TestCase("snet/config/writemodel_defaults", V(WriteModelDefaults)));
        tests.Add(new TestCase("snet/config/scdata_defaults", V(ScDataDefaults)));
        tests.Add(new TestCase("snet/config/paramodel_datacate", V(ParamModelDataCate)));
        tests.Add(new TestCase("snet/config/plugin_and_language", V(PluginAndLanguage)));
    }

    private static void WaModelDefaults(TestContext t)
    {
        var wa = new WAModel();
        t.Equal("127.0.0.1", wa.IpAddress, "IP 默认本机");
        t.Equal(6688, wa.Port, "端口默认 6688");
        t.Ok(!wa.CrossDomain, "默认不开 CORS");
    }

    private static void BytesModelDefaults(TestContext t)
    {
        var b = new BytesModel();
        t.Equal((ushort)1, b.Length, "Length 默认 1");
        t.Equal(0, b.BoolIndex, "BoolIndex 默认 0");
        t.Equal(0, b.StartBit, "StartBit 默认 0");
        t.Equal(DataType.Bool, b.DataType, "DataType 默认 Bool");
        t.Equal(EncodingType.UTF8, b.EncodingType, "Encoding 默认 UTF8");
        t.Equal(DataFormat.DCBA, b.DataFormat, "DataFormat 默认 DCBA（与 Packer 默认 ABCD 不对称，属既定行为）");
    }

    private static void WriteModelDefaults(TestContext t)
    {
        var w = new WriteModel(42.5f);
        t.Equal(DataType.String, w.AddressDataType, "默认 String");
        t.Equal(EncodingType.ANSI, w.EncodingType, "默认 ANSI");
        t.Equal(42.5f, w.Value, "值透传");
    }

    private static void ScDataDefaults(TestContext t)
    {
        var s = new SubscribeData.SCData();
        t.Equal(1000, s.HandleInterval, "轮询 1000ms");
        t.Ok(s.ChangeOut, "默认只推变化");
        t.Ok(!s.AllOut, "默认不全量");
        t.Equal(5, s.TaskNumber, "默认 5 并发");
    }

    private static void ParamModelDataCate(TestContext t)
    {
        t.Equal(0, (int)ParamModel.dataCate.text, "text=0");
        t.Equal(1, (int)ParamModel.dataCate.select, "select=1");
        t.Equal(2, (int)ParamModel.dataCate.radio, "radio=2");
        t.Equal(3, (int)ParamModel.dataCate.unmber, "unmber=3");
        t.Equal(4, (int)ParamModel.dataCate.upload, "upload=4");

        var p = new ParamModel { Name = "Cfg" };
        t.Equal("Cfg", p.Code, "Code 是 Name 的只读别名");
    }

    private static void PluginAndLanguage(TestContext t)
    {
        var plugin = new PluginModel("S7", "Snet.Plugin.Daq.Siemens", "{}", "./p/", "1.0.0", PluginType.Daq);
        t.Equal(PluginType.Daq, plugin.Type, "插件类型");
        t.Equal("S7", plugin.Name, "插件名");

        var lang = new LanguageModel("Snet.Resources", "Strings.xaml", "Snet.Resources.dll");
        t.Equal("Strings.xaml", lang.Dictionary, "语言字典");
    }
}