using System.Text.Json;
using Snet.Model.@enum;
using ProtoBuf;

namespace Snet.Model.data;

/// <summary>
/// 带采集数据的点位：继承 <see cref="AddressDetails"/>，增加逐点 Quality/值/时间。
///
/// 为什么质量挂在点上而不是结果信封上：一次批量读可能「部分成功」，
/// 只有逐点 Quality 才能表达「这 3 个点好、那 2 个点坏了」。
/// </summary>
public class AddressValue : AddressDetails
{
    public QualityType Quality { get; set; } = QualityType.None;
    public string? Message { get; set; }
    public object? ResultValue { get; set; }
    public object? OriginalValue { get; set; }
    public DateTime Time { get; set; } = DateTime.Now;

    public AddressValue() { }

    public AddressValue(QualityType quality, object? resultValue, object? originalValue, string? message)
    {
        Quality = quality;
        ResultValue = resultValue;
        OriginalValue = originalValue;
        Message = message;
    }

    public AddressValue(QualityType quality, object? resultValue, object? originalValue, string? message, DateTime time)
        : this(quality, resultValue, originalValue, message)
    {
        Time = time;
    }

    public AddressValue(QualityType quality, object? resultValue, object? originalValue, string? message, AddressDetails addressDetails)
        : this(quality, resultValue, originalValue, message)
    {
        CopyDetailsFrom(addressDetails);
    }

    public AddressValue(QualityType quality, object? resultValue, object? originalValue, string? message, DateTime time, AddressDetails addressDetails)
        : this(quality, resultValue, originalValue, message, time)
    {
        CopyDetailsFrom(addressDetails);
    }

    /// <summary>解构：返回质量码，值/原始值/消息/时间通过 out 输出。</summary>
    public QualityType GetDetails(out object? resultValue, out object? originalValue, out string? message, out DateTime? time)
    {
        resultValue = ResultValue;
        originalValue = OriginalValue;
        message = Message;
        time = Time;
        return Quality;
    }

    /// <summary>从父类 AddressDetails 复制全部基础属性，返回自身以支持链式调用。</summary>
    public AddressValue SET(AddressDetails details)
    {
        CopyDetailsFrom(details);
        return this;
    }

    /// <summary>
    /// 用「已解析的值 + 原始字节 + 时间 + 字节映射」设置本点，返回自身。
    /// BytesModel 存在时把地址名/类型/长度/编码一并带上，保证线格式与配置一致。
    /// </summary>
    public AddressValue SET(object? value, byte[] source, DateTime time, BytesModel param, string? msg, QualityType quality)
    {
        ResultValue = value;
        OriginalValue = source;
        Time = time;
        Message = msg;
        Quality = quality;
        if (param is not null)
        {
            if (!string.IsNullOrEmpty(param.Address)) AddressName = param.Address;
            AddressDataType = param.DataType;
            Length = param.Length;
            EncodingType = param.EncodingType;
        }
        return this;
    }

    /// <summary>转为轻量传输模型。VAL 用 JSON 字符串保存任意类型；Ts 保留本地 Time ticks。</summary>
    public AddressValueSimplify GetSimplify()
    {
        return new AddressValueSimplify
        {
            SN = SN,
            Add = AddressName,
            L = Length,
            ENC = EncodingType,
            Q = Quality,
            Msg = Message,
            VAL = ResultValue is null ? null : JsonSerializer.Serialize(ResultValue),
            Ts = Time.Ticks,
            DT = AddressDataType,
        };
    }
}

/// <summary>
/// 轻量传输模型：短属性名 + protobuf 紧凑编码。字段顺序/默认值照 Snet 原样，
/// 尤其 L/Q/DT 的显式默认值与 Ts 必写，避免 0/None/Exception 在网络往返中丢真值。
/// </summary>
[ProtoContract]
public class AddressValueSimplify
{
    [ProtoMember(1)] public string? SN { get; set; }
    [ProtoMember(2)] public string? Add { get; set; }
    [ProtoMember(3)] public ushort L { get; set; } = 1;
    [ProtoMember(4)] public EncodingType ENC { get; set; } = EncodingType.ANSI;
    [ProtoMember(5)] public QualityType Q { get; set; } = QualityType.None;
    [ProtoMember(6)] public string? Msg { get; set; }
    [ProtoMember(7)] public string? VAL { get; set; }
    [ProtoMember(8)] public long Ts { get; set; } = DateTime.UtcNow.Ticks;
    [ProtoMember(9)] public DataType DT { get; set; } = DataType.String;

    public AddressValueSimplify() { }

    public AddressValueSimplify(string? sn, string? add, ushort l, EncodingType enc, QualityType q,
        string? val, string? msg, long ts, DataType dt)
    {
        SN = sn;
        Add = add;
        L = l;
        ENC = enc;
        Q = q;
        VAL = val;
        Msg = msg;
        Ts = ts;
        DT = dt;
    }
}

/// <summary>批量 Protobuf 容器：批次时间戳 + 数据项集合。</summary>
[ProtoContract]
public class AddressValueSimplifyProtobuf
{
    [ProtoMember(1)] public long Ts { get; set; } = DateTime.UtcNow.Ticks;
    [ProtoMember(2)] public IEnumerable<AddressValueSimplify> ITM { get; set; } = Array.Empty<AddressValueSimplify>();

    public AddressValueSimplifyProtobuf() { }

    public AddressValueSimplifyProtobuf(IEnumerable<AddressValueSimplify> items) => ITM = items;
}