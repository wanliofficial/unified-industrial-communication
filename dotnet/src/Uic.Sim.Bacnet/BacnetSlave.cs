using System.Collections.Concurrent;
using System.Net;
using System.Net.Sockets;
using Uic.Codec.Bacnet;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Sim.Bacnet;

/// <summary>
/// BACnet 从站内存模型：对象标识（类型 + 实例）→ 属性 → 值。
///
/// 用「属性 → 已编码的应用标签值」而不是强类型的对象类：本轮只需要
/// ReadProperty/WriteProperty 两件事，值在从站内部保持「线上形态」最省事，
/// 也让「从站回了一个什么字节」在用例里能逐字节断言。
/// </summary>
public sealed class BacnetSlaveModel
{
    private readonly ConcurrentDictionary<(int Type, int Instance, int Property, int ArrayIndex), byte[]> _values = new();
    private readonly ConcurrentDictionary<(BacnetObjectId Object, ushort SubscriberProcessId), byte> _covSubscriptions = new();

    /// <summary>设备实例号（I-Am 里声明的 device 对象实例）。</summary>
    public int DeviceInstance { get; set; } = 1001;

    /// <summary>
    /// 让从站对 ReadPropertyMultiple 回 Reject。用于验证主站 <c>labels.rpm=auto</c>
    /// 的「设备不支持就逐点回退」路径；默认 false（支持）。
    /// </summary>
    public bool RejectReadPropertyMultiple { get; set; }

    /// <summary>强制把 ComplexAck 拆成分段响应，用于端到端重组测试。</summary>
    public bool ForceSegmentation { get; set; }

    /// <summary>分段服务数据每段字节数。默认 480，留出 BVLC/NPDU/分段头空间。</summary>
    public int SegmentPayloadBytes { get; set; } = 480;

    /// <summary>只发送首段后停止，用于验证主站等待后续段时有界超时。</summary>
    public bool StopAfterFirstSegment { get; set; }

    /// <summary>若指定此对象，SubscribeCOV 对它回 Reject；用于测量部分订阅失败的回滚。</summary>
    public BacnetObjectId? RejectSubscribeCovFor { get; set; }

    private int _segmentAckCount;

    /// <summary>已收到的 SegmentACK 数。</summary>
    public int SegmentAckCount => Volatile.Read(ref _segmentAckCount);

    /// <summary>当前模型中登记的对象订阅数。</summary>
    public int CovSubscriptionCount => _covSubscriptions.Count;

    internal void RegisterSegmentAck() => Interlocked.Increment(ref _segmentAckCount);

    public void AddCov(BacnetObjectId objectId, ushort subscriberProcessId)
        => _covSubscriptions.TryAdd((objectId, subscriberProcessId), 0);

    public void RemoveCov(BacnetObjectId objectId, ushort subscriberProcessId)
        => _covSubscriptions.TryRemove((objectId, subscriberProcessId), out _);

    public bool HasCov(BacnetObjectId objectId, ushort subscriberProcessId)
        => _covSubscriptions.ContainsKey((objectId, subscriberProcessId));

    public IReadOnlyList<ushort> CovSubscribers(BacnetObjectId objectId)
        => _covSubscriptions.Keys
            .Where(k => k.Object == objectId)
            .Select(k => k.SubscriberProcessId)
            .ToArray();

    /// <summary>当前对象已种的全部属性值快照，用于初始通知和主动 PublishCov。</summary>
    public IReadOnlyList<BacnetApdu.CovValue> CovValues(BacnetObjectId objectId)
        => _values
            .Where(k => k.Key.Type == objectId.Type && k.Key.Instance == objectId.Instance)
            .OrderBy(k => k.Key.Property)
            .ThenBy(k => k.Key.ArrayIndex)
            .Select(k => new BacnetApdu.CovValue(k.Key.Property, k.Key.ArrayIndex, k.Value.ToArray()))
            .ToArray();

    /// <summary>已处理的请求数。用例用它断言「确实走到从站了」。</summary>
    public int RequestCount;

    /// <summary>最近一次写入的数组索引（<c>-1</c> = 整段）。用例据此断言「写到了哪个元素」。</summary>
    public int LastWriteArrayIndex { get; set; } = -1;

    /// <summary>最近一次写入的写优先级（<c>0</c> = 未指定）。</summary>
    public int LastWritePriority { get; set; }

    public void Set(int objectType, int instance, int property, DataValue value, DataType dataType)
        => SetElement(objectType, instance, property, -1, value, dataType);

    /// <summary>种一个数组元素。<c>-1</c> 等价于 <see cref="Set"/>（整段）。</summary>
    public void SetElement(
        int objectType, int instance, int property, int arrayIndex, DataValue value, DataType dataType)
        => _values[(objectType, instance, property, arrayIndex)] = BacnetTags.EncodeValue(value, dataType);

    /// <summary>直接放一个已编码的值（用例里断言字节级行为时用）。</summary>
    public void SetRaw(int objectType, int instance, int property, ReadOnlySpan<byte> valueWithTag)
        => SetRawElement(objectType, instance, property, -1, valueWithTag);

    public void SetRawElement(
        int objectType, int instance, int property, int arrayIndex, ReadOnlySpan<byte> valueWithTag)
        => _values[(objectType, instance, property, arrayIndex)] = valueWithTag.ToArray();

    public bool TryGet(int objectType, int instance, int property, out byte[] valueWithTag)
        => TryGet(objectType, instance, property, -1, out valueWithTag);

    public bool TryGet(int objectType, int instance, int property, int arrayIndex, out byte[] valueWithTag)
        => _values.TryGetValue((objectType, instance, property, arrayIndex), out valueWithTag!);

    public void Remove(int objectType, int instance, int property)
        => _values.TryRemove((objectType, instance, property, -1), out _);

    /// <summary>对象是否存在（任取一个属性/索引）。用于区分「对象不存在」与「属性不存在」。</summary>
    public bool ObjectExists(int objectType, int instance)
        => _values.Keys.Any(k => k.Type == objectType && k.Instance == instance);

    /// <summary>属性是否存在（整段或任一元素）。</summary>
    public bool PropertyExists(int objectType, int instance, int property)
        => _values.Keys.Any(k => k.Type == objectType && k.Instance == instance && k.Property == property);

    /// <summary>属性是否落成数组（存在索引 &gt;= 0 的元素）。用于区分「不是数组」与「索引越界」。</summary>
    public bool HasArrayElements(int objectType, int instance, int property)
        => _values.Keys.Any(k => k.Type == objectType && k.Instance == instance &&
                                 k.Property == property && k.ArrayIndex >= 0);
}

/// <summary>
/// 从站报文处理：输入一条完整报文，输出零条、一条或多条响应。
///
/// <see cref="Handle"/> 保留单响应兼容入口；分段回包与 SegmentACK 等多帧/无响应路径
/// 由 <see cref="HandleAll"/> 表达。套接字收发见 <see cref="BacnetUdpSlaveServer"/>。
/// </summary>
public static class BacnetSlaveHandler
{
    /// <summary>
    /// 兼容单响应调用点：处理请求并返回第一条响应；需要分段响应的服务使用
    /// <see cref="HandleAll"/> 取得完整响应列表。
    /// </summary>
    public static byte[]? Handle(BacnetSlaveModel model, ReadOnlySpan<byte> frame, out string? trace)
        => HandleAll(model, frame, out trace).FirstOrDefault();

    /// <summary>
    /// 处理一条报文并返回全部响应。未确认 COV/SegmentACK 等不需要同步响应的报文返回空列表。
    /// 强制分段只作用于 ComplexAck；正常响应仍是一条完整数据报。
    /// </summary>
    public static IReadOnlyList<byte[]> HandleAll(
        BacnetSlaveModel model, ReadOnlySpan<byte> frame, out string? trace)
    {
        trace = null;

        var apdu = BacnetFrame.Payload(frame);
        if (apdu.IsEmpty) return Array.Empty<byte[]>();

        Interlocked.Increment(ref model.RequestCount);

        var pduType = (byte)(apdu[0] & 0xF0);

        if (pduType == BacnetConstants.ApduSegmentAck)
        {
            if (apdu.Length >= 5)
            {
                model.RegisterSegmentAck();
                trace = $"segment-ack invoke={apdu[1]} sequence={apdu[2]}";
            }
            else
            {
                trace = "short segment-ack ignored";
            }
            return Array.Empty<byte[]>();
        }

        // 未确认请求：Who-Is 是唯一需要响应的。
        if (pduType == BacnetConstants.ApduUnconfirmedRequest)
        {
            if (apdu.Length < 2)
            {
                trace = "unconfirmed request shorter than 2 bytes";
                return Array.Empty<byte[]>();
            }

            if (apdu[1] != BacnetConstants.ServiceWhoIs)
            {
                trace = $"unconfirmed service 0x{apdu[1]:x2} ignored";
                return Array.Empty<byte[]>();
            }

            trace = "who-is -> i-am";
            return new[] { BacnetFrame.Build(BacnetApdu.BuildIAm(model.DeviceInstance), broadcast: false) };
        }

        if (pduType != BacnetConstants.ApduConfirmedRequest) return Array.Empty<byte[]>();

        if (apdu.Length < 4)
        {
            trace = "confirmed request shorter than its header";
            return Array.Empty<byte[]>();
        }

        var invokeId = apdu[2];
        var service = apdu[3];

        if (service == BacnetConstants.ServiceSubscribeCov)
            return HandleSubscribeCov(model, apdu, invokeId, ref trace);

        // 确认请求的响应（成功/错误/拒绝）一律是裸 APDU，在这里统一封帧。
        // 分开放在各自分支会出现「成功封了帧、错误忘了封帧」的不一致——
        // 驱动会把裸 APDU 当成非 BACnet 流量丢掉，现象是「对象写错却超时」而不是 address_error。
        var response = service switch
        {
            BacnetConstants.ServiceReadProperty => HandleReadProperty(model, apdu, invokeId, ref trace),
            BacnetConstants.ServiceWriteProperty => HandleWriteProperty(model, apdu, invokeId, ref trace),
            BacnetConstants.ServiceReadPropertyMultiple => HandleReadPropertyMultiple(model, apdu, invokeId, ref trace),
            _ => Reject(invokeId, service, reason: 0, ref trace),
        };

        if (model.ForceSegmentation && (response[0] & 0xF0) == BacnetConstants.ApduComplexAck)
            return BuildSegmentedResponse(model, response);

        return new[] { BacnetFrame.Build(response, broadcast: false) };
    }

    private static IReadOnlyList<byte[]> BuildSegmentedResponse(BacnetSlaveModel model, byte[] response)
    {
        if (response.Length < 3)
            return new[] { BacnetFrame.Build(response, broadcast: false) };
        if (model.SegmentPayloadBytes <= 0)
            throw DriverException.Address("bacnet-sim", "segment",
                $"segment payload size must be positive, got {model.SegmentPayloadBytes}");

        var serviceData = response.AsSpan(3);
        var segmentCount = (serviceData.Length + model.SegmentPayloadBytes - 1) / model.SegmentPayloadBytes;
        if (segmentCount == 0) segmentCount = 1;

        var frames = new List<byte[]>(model.StopAfterFirstSegment ? 1 : segmentCount);
        for (var sequence = 0; sequence < segmentCount; sequence++)
        {
            var start = sequence * model.SegmentPayloadBytes;
            var length = Math.Min(model.SegmentPayloadBytes, serviceData.Length - start);
            var moreFollows = sequence < segmentCount - 1;
            var flags = (byte)(BacnetConstants.ApduComplexAck | BacnetConstants.ApduSegmented |
                               (moreFollows ? BacnetConstants.ApduMoreFollows : 0));
            var segment = new byte[5 + length];
            segment[0] = flags;
            segment[1] = response[1]; // invoke-id
            segment[2] = response[2]; // service
            segment[3] = checked((byte)sequence);
            segment[4] = 1; // window size
            serviceData.Slice(start, length).CopyTo(segment.AsSpan(5));
            frames.Add(BacnetFrame.Build(segment, broadcast: false));

            if (model.StopAfterFirstSegment) break;
        }

        return frames;
    }

    internal static bool TryParseCovControlApdu(
        ReadOnlySpan<byte> apdu,
        out ushort subscriberProcessId,
        out BacnetObjectId objectId,
        out bool unsubscribe)
    {
        subscriberProcessId = 0;
        objectId = default;
        unsubscribe = false;

        if (apdu.Length < 4 ||
            (apdu[0] & 0xF0) != BacnetConstants.ApduConfirmedRequest ||
            apdu[3] != BacnetConstants.ServiceSubscribeCov)
            return false;

        var i = 4;
        if (!HasContextTag(apdu, i, 0) || (apdu[i] & 0x07) is 0 or > 2 ||
            !TryReadContextUnsigned(apdu, ref i, 0, out var processId) ||
            processId is < 0 or > ushort.MaxValue)
            return false;

        if (!TryReadObjectId(apdu, ref i, out objectId, contextTag: 1) || i >= apdu.Length)
            return false;

        var command = apdu[i++];
        if (command == BacnetConstants.ContextTagHeader(2, 0))
            unsubscribe = false;
        else if (command == BacnetConstants.ContextTagHeader(2, 1))
            unsubscribe = true;
        else
            return false;

        if (i != apdu.Length) return false;
        subscriberProcessId = (ushort)processId;
        return true;
    }

    private static IReadOnlyList<byte[]> HandleSubscribeCov(
        BacnetSlaveModel model, ReadOnlySpan<byte> apdu, byte invokeId, ref string? trace)
    {
        if (!TryParseCovControlApdu(apdu, out var subscriberProcessId, out var objectId, out var unsubscribe))
        {
            trace = "subscribe-cov request is malformed";
            return new[]
            {
                BacnetFrame.Build(
                    BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceSubscribeCov, 2, 9),
                    broadcast: false),
            };
        }

        if (model.RejectSubscribeCovFor == objectId && !unsubscribe)
        {
            var rejected = Reject(invokeId, BacnetConstants.ServiceSubscribeCov, reason: 0, ref trace);
            return new[] { BacnetFrame.Build(rejected, broadcast: false) };
        }

        if (!model.ObjectExists(objectId.Type, objectId.Instance))
        {
            trace = $"subscribe-cov {objectId.Describe()}: unknown-object";
            return new[]
            {
                BacnetFrame.Build(
                    BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceSubscribeCov, 1, 31),
                    broadcast: false),
            };
        }

        if (unsubscribe)
        {
            model.RemoveCov(objectId, subscriberProcessId);
            trace = $"unsubscribe-cov {objectId.Describe()} pid={subscriberProcessId}";
            return new[]
            {
                BacnetFrame.Build(
                    BacnetApdu.BuildSimpleAck(invokeId, BacnetConstants.ServiceSubscribeCov),
                    broadcast: false),
            };
        }

        model.AddCov(objectId, subscriberProcessId);
        trace = $"subscribe-cov {objectId.Describe()} pid={subscriberProcessId}";

        var initial = new BacnetApdu.CovNotification(
            subscriberProcessId,
            new BacnetObjectId(BacnetConstants.ObjectTypeDevice, model.DeviceInstance),
            objectId,
            uint.MaxValue,
            model.CovValues(objectId));

        return new[]
        {
            BacnetFrame.Build(
                BacnetApdu.BuildSimpleAck(invokeId, BacnetConstants.ServiceSubscribeCov),
                broadcast: false),
            BacnetFrame.Build(BacnetApdu.BuildUnconfirmedCovNotification(initial), broadcast: false),
        };
    }

    private static byte[] HandleReadProperty(
        BacnetSlaveModel model, ReadOnlySpan<byte> apdu, byte invokeId, ref string? trace)
    {
        var i = 4;

        if (!TryReadObjectId(apdu, ref i, out var objectId))
        {
            trace = "read-property has no object identifier";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadProperty,
                errorClass: 2, errorCode: 9); // property/invalid-data-type
        }

        if (!TryReadPropertyId(apdu, ref i, out var property))
        {
            trace = "read-property has no property identifier";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadProperty,
                errorClass: 2, errorCode: 9);
        }

        // 可选 [2] 数组索引：请求某个元素时读元素，不带索引读整段。
        var arrayIndex = -1;
        if (HasContextTag(apdu, i, 2) &&
            !TryReadContextUnsigned(apdu, ref i, 2, out arrayIndex))
        {
            trace = "read-property has a malformed array index";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadProperty, 2, 9);
        }

        var label = $"{objectId.Describe()} {BacnetConstants.DescribeProperty(property)}";
        if (arrayIndex >= 0) label += $" [{arrayIndex}]";

        if (!model.ObjectExists(objectId.Type, objectId.Instance))
        {
            trace = $"read {label}: unknown-object";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadProperty,
                errorClass: 1, errorCode: 31); // object/unknown-object
        }

        if (model.TryGet(objectId.Type, objectId.Instance, property, arrayIndex, out var value))
        {
            trace = $"read {label} -> {value.Length} byte(s)";
            return BacnetApdu.BuildReadPropertyAck(invokeId, objectId, property, arrayIndex, value);
        }

        // 整段没种 → unknown-property；请求索引但属性根本不是数组 → property-is-not-an-array；
        // 属性是数组却缺这个元素 → invalid-array-index。三者对用户的意义不同，不能混成一个。
        if (arrayIndex < 0 || !model.PropertyExists(objectId.Type, objectId.Instance, property))
        {
            trace = $"read {label}: unknown-property";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadProperty,
                errorClass: 2, errorCode: 32); // property/unknown-property
        }

        if (!model.HasArrayElements(objectId.Type, objectId.Instance, property))
        {
            trace = $"read {label}: property-is-not-an-array";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadProperty,
                errorClass: 2, errorCode: 42); // property/property-is-not-an-array
        }

        trace = $"read {label}: invalid-array-index";
        return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadProperty,
            errorClass: 2, errorCode: 41); // property/invalid-array-index
    }

    private static byte[] HandleWriteProperty(
        BacnetSlaveModel model, ReadOnlySpan<byte> apdu, byte invokeId, ref string? trace)
    {
        var i = 4;

        if (!TryReadObjectId(apdu, ref i, out var objectId))
        {
            trace = "write-property has no object identifier";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceWriteProperty, 2, 9);
        }

        if (!TryReadPropertyId(apdu, ref i, out var property))
        {
            trace = "write-property has no property identifier";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceWriteProperty, 2, 9);
        }

        // 可选 [2] 数组索引：写某个元素 vs 写整段。
        var arrayIndex = -1;
        if (HasContextTag(apdu, i, 2) &&
            !TryReadContextUnsigned(apdu, ref i, 2, out arrayIndex))
        {
            trace = "write-property has a malformed array index";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceWriteProperty, 2, 9);
        }

        var label = $"{objectId.Describe()} {BacnetConstants.DescribeProperty(property)}";
        if (arrayIndex >= 0) label += $" [{arrayIndex}]";

        if (!model.ObjectExists(objectId.Type, objectId.Instance))
        {
            trace = $"write {label}: unknown-object";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceWriteProperty, 1, 31);
        }

        // [3] 属性值：打开标签 + 应用标签值 + 关闭标签。
        if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagOpening(3))
        {
            trace = "write-property has no open tag for the property value";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceWriteProperty, 2, 9);
        }
        i++;

        // 值是不透明的应用标签字节：按标签头给出的确切长度跳过，不逐字节找关闭标签。
        // 否则写进像 real 1.25（44 3F A0 00 00）这种载荷里带 0x3F 的值会被从中间截断。
        var start = i;
        if (!BacnetTags.TryMeasureApplicationValue(apdu, i, out _, out var valueLen, out var lengthError))
        {
            trace = $"write-property {lengthError}";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceWriteProperty, 2, 9);
        }
        i += valueLen;

        if (i >= apdu.Length || !BacnetConstants.IsContextClosing(apdu[i]))
        {
            trace = "write-property value is not closed";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceWriteProperty, 2, 9);
        }
        i++;

        if (valueLen == 0)
        {
            trace = "write-property carries an empty value";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceWriteProperty, 2, 9);
        }

        // 可选 [4] 写优先级：只记录，不影响存储的值。
        var priority = 0;
        if (HasContextTag(apdu, i, 4) &&
            !TryReadContextUnsigned(apdu, ref i, 4, out priority))
        {
            trace = "write-property has a malformed write priority";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceWriteProperty, 2, 9);
        }

        model.SetRawElement(objectId.Type, objectId.Instance, property, arrayIndex, apdu.Slice(start, valueLen));
        model.LastWriteArrayIndex = arrayIndex;
        model.LastWritePriority = priority;
        trace = $"write {label} <- {valueLen} byte(s), priority {priority}";

        return BacnetApdu.BuildSimpleAck(invokeId, BacnetConstants.ServiceWriteProperty);
    }

    private static byte[] HandleReadPropertyMultiple(
        BacnetSlaveModel model, ReadOnlySpan<byte> apdu, byte invokeId, ref string? trace)
    {
        if (model.RejectReadPropertyMultiple)
        {
            trace = "read-property-multiple: rejected by model";
            return Reject(invokeId, BacnetConstants.ServiceReadPropertyMultiple, reason: 0, ref trace);
        }

        var i = 4;

        if (!TryReadObjectId(apdu, ref i, out var objectId))
        {
            trace = "read-property-multiple has no object identifier";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadPropertyMultiple, 2, 9);
        }

        // [1] 引用列表打开标签。
        if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagOpening(1))
        {
            trace = "read-property-multiple has no opening tag for the reference list";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadPropertyMultiple, 2, 9);
        }
        i += 1;

        var results = new List<BacnetApdu.RpmPropertyResult>();

        while (i < apdu.Length)
        {
            if (apdu[i] == BacnetConstants.ContextTagClosing(1))
            {
                i += 1;
                break;
            }

            // 每项引用：[0] 属性，可选 [1] 索引。
            if ((apdu[i] & BacnetConstants.ContextTagClassBit) == 0 || (apdu[i] >> 4) != 0)
            {
                trace = $"read-property-multiple reference has no property identifier (byte 0x{apdu[i]:x2})";
                return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadPropertyMultiple, 2, 9);
            }

            var propertyLength = apdu[i] & 0x07;
            if (propertyLength is 0 or > 4 || i + 1 + propertyLength > apdu.Length)
            {
                trace = "read-property-multiple property identifier is malformed";
                return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadPropertyMultiple, 2, 9);
            }
            var property = 0;
            for (var n = 0; n < propertyLength; n++) property = (property << 8) | apdu[i + 1 + n];
            i += 1 + propertyLength;

            var arrayIndex = -1;
            if (HasContextTag(apdu, i, 1))
            {
                if (!TryReadContextUnsigned(apdu, ref i, 1, out arrayIndex))
                {
                    trace = "read-property-multiple array index is malformed";
                    return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadPropertyMultiple, 2, 9);
                }
            }

            results.Add(ResolveProperty(model, objectId, property, arrayIndex));
        }

        if (results.Count == 0)
        {
            trace = "read-property-multiple carries no property references";
            return BacnetApdu.BuildError(invokeId, BacnetConstants.ServiceReadPropertyMultiple, 2, 9);
        }

        trace = $"read-property-multiple {objectId.Describe()} -> {results.Count} result(s)";
        return BacnetApdu.BuildReadPropertyMultipleAck(invokeId, objectId, results);
    }

    /// <summary>
    /// 单个 RPM 引用的结果：命中的值走 [4]，错误走 [5]。错误分类与 ReadProperty 一致
    /// （unknown-object / unknown-property / property-is-not-an-array / invalid-array-index）。
    /// 一个属性缺失不能让整条 RPM 失败——否则「批量读」会把一个好的点和坏的点一起拖下水。
    /// </summary>
    private static BacnetApdu.RpmPropertyResult ResolveProperty(
        BacnetSlaveModel model, BacnetObjectId objectId, int property, int arrayIndex)
    {
        if (!model.ObjectExists(objectId.Type, objectId.Instance))
            return RpmError(property, arrayIndex, 1, 31); // object/unknown-object

        if (model.TryGet(objectId.Type, objectId.Instance, property, arrayIndex, out var value))
            return new BacnetApdu.RpmPropertyResult(
                property, arrayIndex, value, 0, 0, "ok", ErrorKind.Internal);

        if (arrayIndex < 0 || !model.PropertyExists(objectId.Type, objectId.Instance, property))
            return RpmError(property, arrayIndex, 2, 32); // property/unknown-property

        if (!model.HasArrayElements(objectId.Type, objectId.Instance, property))
            return RpmError(property, arrayIndex, 2, 42); // property/property-is-not-an-array

        return RpmError(property, arrayIndex, 2, 41); // property/invalid-array-index
    }

    private static BacnetApdu.RpmPropertyResult RpmError(
        int property, int arrayIndex, int errorClass, int errorCode)
        => new(property, arrayIndex, null, errorClass, errorCode,
            BacnetApdu.DescribeError(errorClass, errorCode),
            BacnetApdu.KindForError(errorClass, errorCode));

    private static byte[] Reject(byte invokeId, byte service, byte reason, ref string? trace)
    {
        trace = $"service 0x{service:x2} rejected";
        return new[] { BacnetConstants.ApduReject, invokeId, service, reason };
    }

    /// <summary>[0] 对象标识符：上下文标签 0、定长 4 字节。</summary>
    private static bool TryReadObjectId(
        ReadOnlySpan<byte> apdu, ref int i, out BacnetObjectId id, int contextTag = 0)
    {
        id = default;
        if (i + 5 > apdu.Length) return false;
        if (apdu[i] != BacnetConstants.ContextTagHeader(contextTag, 4)) return false;

        id = BacnetObjectId.FromWire(
            System.Buffers.Binary.BinaryPrimitives.ReadUInt32BigEndian(apdu.Slice(i + 1, 4)));
        i += 5;
        return true;
    }

    /// <summary>[1] 属性标识符：上下文标签 1、长度 1..4。</summary>
    private static bool TryReadPropertyId(ReadOnlySpan<byte> apdu, ref int i, out int property)
    {
        property = 0;
        if (i >= apdu.Length) return false;
        if ((apdu[i] & BacnetConstants.ContextTagClassBit) == 0) return false;
        if ((apdu[i] >> 4) != 1) return false;

        var length = apdu[i] & 0x07;
        if (length is 0 or > 4) return false;
        if (i + 1 + length > apdu.Length) return false;

        var value = 0;
        for (var n = 0; n < length; n++) value = (value << 8) | apdu[i + 1 + n];

        property = value;
        i += 1 + length;
        return true;
    }

    /// <summary>
    /// 下一个字段是否是上下文标签 <paramref name="tag"/>（只嗅探标签号与 class 位，不前进）。
    ///
    /// 必须排除 opening(0xE)/closing(0xF) 标记：它们在低半字节编码「打开/关闭」，
    /// 高半字节仍是标签号。RPM 引用列表的关闭标记是 <c>0x1F</c>（标签号 1），
    /// 若不排除，会被误当成「[1] 数组索引」然后因长度 7 解析失败。
    /// </summary>
    private static bool HasContextTag(ReadOnlySpan<byte> apdu, int i, int tag)
        => i < apdu.Length
           && (apdu[i] & BacnetConstants.ContextTagClassBit) != 0
           && (apdu[i] & 0x07) <= 4
           && (apdu[i] >> 4) == tag;

    /// <summary>[tag] 上下文标签的极小编码无符号整数（1..4 字节）。</summary>
    private static bool TryReadContextUnsigned(
        ReadOnlySpan<byte> apdu, ref int i, int tag, out int value)
    {
        value = 0;
        if (!HasContextTag(apdu, i, tag)) return false;

        var length = apdu[i] & 0x07;
        if (length is 0 or > 4) return false;
        if (i + 1 + length > apdu.Length) return false;

        var raw = 0u;
        for (var n = 0; n < length; n++) raw = (raw << 8) | apdu[i + 1 + n];

        value = checked((int)raw);
        i += 1 + length;
        return true;
    }

    /// <summary>
    /// 量出「应用标签 + 载荷」占用的总字节数，不解读值本身。
    ///
    /// 写请求里的属性值是一段不透明的应用标签字节：标签头给出长度，据此跳过恰好
    /// 这么多字节就是关闭标签的位置。绝不能在值里逐字节找关闭标签——载荷可能撞上
    /// 任意字节序列（例如 real 1.25 = 44 3F A0 00 00 里的 0x3F）。
    /// </summary>
    private static (int Tag, int Length) TaggedSpanLength(
        ReadOnlySpan<byte> apdu, int offset, out string? error)
    {
        error = null;
        if (offset >= apdu.Length)
        {
            error = "value is empty";
            return (0, 0);
        }

        var header = apdu[offset];
        if ((header & BacnetConstants.ContextTagClassBit) != 0)
        {
            error = "value is a context tag, not an application value";
            return (0, 0);
        }

        var tag = header >> 4;
        var lvt = header & 0x07;
        var cursor = offset + 1;

        // boolean 与 null 的值就在标签头里：没有载荷字节，不能按「1 + lvt」算。
        if (tag is BacnetConstants.TagNull or BacnetConstants.TagBoolean)
            return (tag, 1);

        if (lvt < 5)
            return (tag, 1 + lvt); // 头 1 字节 + 短载荷

        if (cursor >= apdu.Length)
        {
            error = "value declares an extended length but it is missing";
            return (0, 0);
        }

        var first = apdu[cursor++];
        int length;
        int consumed;

        if (first <= 253)
        {
            length = first;
            consumed = 0;
        }
        else if (first == 254)
        {
            if (cursor + 2 > apdu.Length)
            {
                error = "value declares a 2-byte extended length but it is truncated";
                return (0, 0);
            }
            length = System.Buffers.Binary.BinaryPrimitives.ReadUInt16BigEndian(apdu.Slice(cursor, 2));
            consumed = 2;
        }
        else
        {
            if (cursor + 4 > apdu.Length)
            {
                error = "value declares a 4-byte extended length but it is truncated";
                return (0, 0);
            }
            length = (int)System.Buffers.Binary.BinaryPrimitives.ReadUInt32BigEndian(apdu.Slice(cursor, 4));
            consumed = 4;
        }

        cursor += consumed;

        if (cursor + length > apdu.Length)
        {
            error = $"value declares {length} payload byte(s) but only {apdu.Length - cursor} remain";
            return (0, 0);
        }

        return (tag, cursor - offset + length);
    }
}

/// <summary>
/// 跑在真实 UDP 端口上的从站，供驱动回环测试与手工联调使用。
///
/// 端口取 0 表示由系统分配：并发跑用例时固定端口会互相抢，而「端口被占」
/// 的表现是连接超时——最容易被误判成「驱动有问题」。
/// </summary>
public sealed class BacnetUdpSlaveServer : IAsyncDisposable
{
    private readonly UdpClient _socket;
    private readonly BacnetSlaveModel _model;
    private readonly ConcurrentDictionary<(BacnetObjectId Object, ushort SubscriberProcessId), IPEndPoint> _covEndpoints = new();
    private readonly ConcurrentDictionary<(BacnetObjectId Object, ushort SubscriberProcessId), IPEndPoint> _lastCovEndpoints = new();
    private readonly CancellationTokenSource _cts = new();
    private readonly Task _loop;
    private int _closed;

    private BacnetUdpSlaveServer(UdpClient socket, BacnetSlaveModel model)
    {
        _socket = socket;
        _model = model;
        _loop = Task.Run(() => ServeAsync(_cts.Token));
    }

    /// <summary>本机监听的端口。配置驱动时把它填进 channel.port。</summary>
    public int Port { get; private set; }

    public BacnetSlaveModel Model => _model;

    /// <summary>最近一次处理的请求摘要。联调时比抓包快。</summary>
    public string? LastTrace { get; private set; }

    /// <summary>
    /// 主动发布指定对象的当前属性快照。可选覆写通知 pid，用于注入「发给别的订阅者」的报文。
    /// </summary>
    public async Task PublishCov(
        int objectType,
        int instance,
        ushort? subscriberProcessIdOverride = null,
        CancellationToken ct = default)
    {
        var objectId = new BacnetObjectId(objectType, instance);
        var values = _model.CovValues(objectId);

        foreach (var subscriberProcessId in _model.CovSubscribers(objectId))
        {
            if (!_covEndpoints.TryGetValue((objectId, subscriberProcessId), out var endpoint))
                continue;

            var notification = new BacnetApdu.CovNotification(
                subscriberProcessIdOverride ?? subscriberProcessId,
                new BacnetObjectId(BacnetConstants.ObjectTypeDevice, _model.DeviceInstance),
                objectId,
                uint.MaxValue,
                values);
            var frame = BacnetFrame.Build(
                BacnetApdu.BuildUnconfirmedCovNotification(notification), broadcast: false);
            await _socket.SendAsync(frame, endpoint, ct).ConfigureAwait(false);
        }
    }

    /// <summary>
    /// 注入一个可能在退订前已排队的通知到最近的订阅端点。只供测试退订后客户端忽略迟到报文。
    /// </summary>
    public async Task PublishCovToLastEndpoint(
        int objectType, int instance, CancellationToken ct = default)
    {
        var objectId = new BacnetObjectId(objectType, instance);
        var values = _model.CovValues(objectId);

        foreach (var (key, endpoint) in _lastCovEndpoints)
        {
            if (key.Object != objectId) continue;

            var notification = new BacnetApdu.CovNotification(
                key.SubscriberProcessId,
                new BacnetObjectId(BacnetConstants.ObjectTypeDevice, _model.DeviceInstance),
                objectId,
                uint.MaxValue,
                values);
            var frame = BacnetFrame.Build(
                BacnetApdu.BuildUnconfirmedCovNotification(notification), broadcast: false);
            await _socket.SendAsync(frame, endpoint, ct).ConfigureAwait(false);
        }
    }

    public static BacnetUdpSlaveServer Start(BacnetSlaveModel model, int port = 0)
    {
        var socket = new UdpClient(new IPEndPoint(IPAddress.Loopback, port));
        // 收到超过 512 字节的报文时需要显式放宽，否则会被截断。
        socket.Client.ReceiveBufferSize = 1 << 16;

        return new BacnetUdpSlaveServer(socket, model)
        {
            Port = ((IPEndPoint)socket.Client.LocalEndPoint!).Port,
        };
    }

    private async Task ServeAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            UdpReceiveResult received;
            try
            {
                received = await _socket.ReceiveAsync(ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException)
            {
                return;
            }
            catch (ObjectDisposedException)
            {
                return;
            }
            catch (SocketException)
            {
                // 从站不因单条坏包退出：一次 ICMP 差错会让下一次 Receive 抛错。
                continue;
            }

            try
            {
                var requestApdu = BacnetFrame.Payload(received.Buffer);
                var isCovControl = BacnetSlaveHandler.TryParseCovControlApdu(
                    requestApdu, out var subscriberProcessId, out var objectId, out var unsubscribe);

                var replies = BacnetSlaveHandler.HandleAll(_model, received.Buffer, out var trace);
                LastTrace = trace;

                if (isCovControl)
                {
                    var key = (objectId, subscriberProcessId);
                    if (unsubscribe)
                    {
                        _covEndpoints.TryRemove(key, out _);
                    }
                    else if (_model.HasCov(objectId, subscriberProcessId))
                    {
                        _covEndpoints[key] = received.RemoteEndPoint;
                        _lastCovEndpoints[key] = received.RemoteEndPoint;
                    }
                }

                foreach (var reply in replies)
                    await _socket.SendAsync(reply, received.RemoteEndPoint, ct).ConfigureAwait(false);
            }
            catch (Exception)
            {
                // 从站是测试夹具：坏包丢弃，不改变协议状态。
            }
        }
    }

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _closed, 1) != 0) return;

        await _cts.CancelAsync().ConfigureAwait(false);
        _socket.Dispose();

        try { await _loop.ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
        _cts.Dispose();
    }
}
