using Snet.Model.@enum;

// Snet 的 ParamModel 嵌套类型用小写名（subset/propertie/options），照抄以保配置兼容；
// 这会触发 CS8981「仅小写 ascii 类型名」，属有意为之，故在此文件抑制。
#pragma warning disable CS8981

namespace Snet.Model.data;

/// <summary>写一个点的参数。Value 不能为空——空值会在组包阶段变成「写了个寂寞」。</summary>
public class WriteModel
{
    public object Value { get; set; } = null!;
    public DataType AddressDataType { get; set; } = DataType.String;
    public EncodingType EncodingType { get; set; } = EncodingType.ANSI;

    public WriteModel() { }

    public WriteModel(object value, DataType addressDataType = DataType.String, EncodingType encodingType = EncodingType.ANSI)
    {
        Value = value ?? throw new ArgumentNullException(nameof(value), "写入值不能为空");
        AddressDataType = addressDataType;
        EncodingType = encodingType;
    }
}

/// <summary>内置 WebApi 服务配置。</summary>
public class WAModel
{
    public string IpAddress { get; set; } = "127.0.0.1";
    public int Port { get; set; } = 6688;
    public bool CrossDomain { get; set; } = false;

    public WAModel() { }

    public WAModel(string ipAddress, int port, bool crossDomain = false)
    {
        IpAddress = ipAddress;
        Port = port;
        CrossDomain = crossDomain;
    }
}

/// <summary>单点的 MQ 转发配置。ISns 为 null 表示发往所有打开的 MQ 实例。</summary>
public class AddressMq
{
    public string? Topic { get; set; }
    public string? ContentFormat { get; set; }
    public List<string>? ISns { get; set; }

    public AddressMq() { }

    public AddressMq(string? topic, string? contentFormat, List<string>? iSns = null)
    {
        Topic = topic;
        ContentFormat = contentFormat;
        ISns = iSns;
    }
}

/// <summary>反射解析配置：[0]=基础数据、[1]=方法 SN。</summary>
public class AddressParse
{
    public object[]? ReflectionParam { get; set; }

    public AddressParse() { }

    public AddressParse(object[]? reflectionParam) => ReflectionParam = reflectionParam;
}

/// <summary>MQ 响应（ResponseType.ContentWithTopic 时反序列化用）。</summary>
public class ResponseModel
{
    public string Topic { get; set; } = "";
    public object? Content { get; set; }

    public ResponseModel() { }

    public ResponseModel(string topic, object? content)
    {
        Topic = topic;
        Content = content;
    }
}

/// <summary>
/// 字节数组到结构化数据的映射。DataFormat 默认 DCBA 是 Snet 的既定约定
/// （Packer 侧默认 ABCD），二者不对称是历史行为，照抄以免组包/解包口径不一致。
/// </summary>
public class BytesModel
{
    public string? Address { get; set; }
    public string? Describe { get; set; }
    public int StartBit { get; set; } = 0;
    public ushort Length { get; set; } = 1;
    public int BoolIndex { get; set; } = 0;
    public DataType DataType { get; set; } = DataType.Bool;
    public EncodingType EncodingType { get; set; } = EncodingType.UTF8;
    public DataFormat DataFormat { get; set; } = DataFormat.DCBA;

    public BytesModel() { }

    public BytesModel(
        string? address = null,
        string? describe = null,
        int startBit = 0,
        ushort length = 1,
        int boolIndex = 0,
        DataType dataType = DataType.Bool,
        EncodingType encodingType = EncodingType.UTF8,
        DataFormat dataFormat = DataFormat.DCBA)
    {
        Address = address;
        Describe = describe;
        StartBit = startBit;
        Length = length;
        BoolIndex = boolIndex;
        DataType = dataType;
        EncodingType = encodingType;
        DataFormat = dataFormat;
    }
}

/// <summary>多语言资源加载配置。</summary>
public class LanguageModel
{
    public string Source { get; set; } = "";
    public string Dictionary { get; set; } = "";
    public string AssemblyFile { get; set; } = "";

    public LanguageModel() { }

    public LanguageModel(string source, string dictionary, string assemblyFile)
    {
        Source = source;
        Dictionary = dictionary;
        AssemblyFile = assemblyFile;
    }
}

/// <summary>插件元数据。</summary>
public class PluginModel
{
    public string Name { get; set; } = "";
    public string Namespace { get; set; } = "";
    public string ConfigFormat { get; set; } = "";
    public string Path { get; set; } = "";
    public PluginType Type { get; set; } = PluginType.Daq;
    public string Version { get; set; } = "";

    public PluginModel() { }

    public PluginModel(string name, string @namespace, string configFormat, string path, string version, PluginType type)
    {
        Name = name;
        Namespace = @namespace;
        ConfigFormat = configFormat;
        Path = path;
        Version = version;
        Type = type;
    }
}

/// <summary>
/// 基于反射的 UI 生成模型。属性名/嵌套类型照 Snet 原样（含历史拼写 unmber/propertie/subset）。
/// </summary>
public class ParamModel
{
    public string Code => Name;

    public string Name { get; set; } = "";
    public string Description { get; set; } = "";
    public List<subset> Subset { get; set; } = new();

    // 前端控件类型。unmber 是 Snet 的历史拼写，保留以免破坏既有配置。
    public enum dataCate
    {
        text = 0,
        select = 1,
        radio = 2,
        unmber = 3,
        upload = 4,
    }

    public class subset
    {
        public string Name { get; set; } = "";
        public string Description { get; set; } = "";
        public List<propertie> Propertie { get; set; } = new();
    }

    public class propertie
    {
        public dataCate DataCate { get; set; }
        public object? Default { get; set; }
        public object? Initial { get; set; }
        public string Description { get; set; } = "";
        public string PropertyName { get; set; } = "";
        public bool Show { get; set; } = true;
        public bool Use { get; set; } = true;
        public bool MustFillIn { get; set; }
        public string DetailsTips { get; set; } = "";
        public string Pattern { get; set; } = "";
        public string FailTips { get; set; } = "";
        public List<options> Options { get; set; } = new();
    }

    public class options
    {
        public string Key { get; set; } = "";
        public string Value { get; set; } = "";
    }

    public class subsetSimplify
    {
        public string Name { get; set; } = "";
        public string Description { get; set; } = "";
        public List<propertieSimplify> Propertie { get; set; } = new();
    }

    public class propertieSimplify
    {
        public string Description { get; set; } = "";
        public string PropertyName { get; set; } = "";
    }
}