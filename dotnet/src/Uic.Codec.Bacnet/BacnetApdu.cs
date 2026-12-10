using System.Buffers.Binary;
using Uic.Driver;

namespace Uic.Codec.Bacnet;

/// <summary>
/// 应用层服务（APDU）编解码：Who-Is、I-Am、ReadProperty、WriteProperty 及其响应。
///
/// 只实现采集主路径的最小闭环，且都限制在不分段、单帧：
/// - 发现：Who-Is（广播）→ I-Am；
/// - 读：ReadProperty（确认请求）→ ComplexAck（带值）或 Error；
/// - 写：WriteProperty（确认请求）→ SimpleAck 或 Error。
///
/// 帧格式按 ASHRAE 135 来，不做「自定义但两端一致」的简化：
/// 确认请求必须带 invoke-id（对面按它配对响应），服务参数必须带上下文标签
/// （对象标识符是 [0]、属性标识符是 [1]、数组索引是 [2]、属性值是 [3] 的构造类型）。
/// 省掉这些的项目在现场表现为「能发出去，但设备不认」——是最难查的一类问题。
///
/// 明确不支持：分段（segmented）、ReadPropertyMultiple、COV、写优先级。
/// </summary>
public static class BacnetApdu
{
    /// <summary>确认请求头：<c>[0]</c> PDU 类型、<c>[1]</c> 分段/最大长度、<c>[2]</c> invoke-id、<c>[3]</c> 服务选择码。</summary>
    private const int ConfirmedRequestHeaderLength = 4;

    /// <summary>上下文标签：对象标识符 [0]、属性标识符 [1]。</summary>
    private const int ContextObjectId = 0;
    private const int ContextPropertyId = 1;
    private const int ContextArrayIndex = 2;

    /// <summary>
    /// 属性值 [3]（ReadProperty-ACK 与 WriteProperty-Request 共用；ReadProperty-ACK 的
    /// [2] 是可选 array index）、写优先级 [4]。
    /// </summary>
    private const int ContextReadValue = 3;
    private const int ContextWriteValue = 3;
    private const int ContextWritePriority = 4;

    // ReadPropertyMultiple 的上下文标签：请求里的属性引用是 [0]/[1]；
    // 响应里的结果列表每项是 [2] 属性、[3] 索引、[4] 值、[5] 错误。
    private const int ContextRpmRefProperty = 0;
    private const int ContextRpmRefIndex = 1;
    private const int ContextRpmResultProperty = 2;
    private const int ContextRpmResultIndex = 3;
    private const int ContextRpmValue = 4;
    private const int ContextRpmError = 5;

    // ------------------------------------------------------------------
    // 请求（主站侧）
    // ------------------------------------------------------------------

    /// <summary>Who-Is：未确认请求，2 字节，无参数（不按设备实例区间过滤）。</summary>
    public static byte[] BuildWhoIs()
        => new[] { BacnetConstants.ApduUnconfirmedRequest, BacnetConstants.ServiceWhoIs };

    /// <summary>ReadProperty 确认请求：对象标识符 + 属性标识符（无数组索引）。</summary>
    public static byte[] BuildReadProperty(BacnetObjectId id, int property, byte invokeId)
        => BuildReadProperty(id, property, arrayIndex: -1, invokeId);

    /// <summary>
    /// ReadProperty 确认请求：对象标识符 + 属性标识符 + 可选数组索引。
    /// <paramref name="arrayIndex"/> 为 <c>-1</c> 表示不带索引；<c>0</c> 是合法索引。
    /// </summary>
    public static byte[] BuildReadProperty(BacnetObjectId id, int property, int arrayIndex, byte invokeId)
    {
        var propertyField = PropertyField(property);
        var indexField = IndexField(arrayIndex);
        var apdu = new byte[ConfirmedRequestHeaderLength + 5 + propertyField.Length + indexField.Length];

        WriteConfirmedHeader(apdu, BacnetConstants.ServiceReadProperty, invokeId);

        // [0] ObjectIdentifier：上下文标签 0，定长 4 字节。
        apdu[4] = BacnetConstants.ContextTagHeader(ContextObjectId, 4);
        BinaryPrimitives.WriteUInt32BigEndian(apdu.AsSpan(5, 4), id.ToWire());

        var offset = 9;
        propertyField.CopyTo(apdu.AsSpan(offset));
        offset += propertyField.Length;
        indexField.CopyTo(apdu.AsSpan(offset));
        return apdu;
    }

    /// <summary>
    /// WriteProperty 确认请求（无数组索引、无优先级）：对象标识符 + 属性标识符 + 属性值。
    /// </summary>
    public static byte[] BuildWriteProperty(
        BacnetObjectId id, int property, ReadOnlySpan<byte> valueWithTag, byte invokeId)
        => BuildWriteProperty(id, property, arrayIndex: -1, priority: 0, valueWithTag, invokeId);

    /// <summary>
    /// WriteProperty 确认请求：对象标识符 + 属性标识符 + 可选数组索引 + 属性值 + 可选优先级。
    ///
    /// 值由调用方用 <see cref="BacnetTags.EncodeValue"/> 编成应用标签后传入——
    /// 「标签怎么选」属类型层，「字节怎么排」属编码层，这条界线与 ValueCodec 一致。
    ///
    /// <paramref name="arrayIndex"/> 为 <c>-1</c> 表示不带索引；<paramref name="priority"/>
    /// 为 <c>0</c> 表示不带优先级，1..16 表示写优先级。顺序固定为 [2] 索引、[3] 值、[4] 优先级：
    /// 把优先级编进值里会让设备把 8 当成 REAL 的载荷。
    /// </summary>
    public static byte[] BuildWriteProperty(
        BacnetObjectId id, int property, int arrayIndex, int priority,
        ReadOnlySpan<byte> valueWithTag, byte invokeId)
    {
        var propertyField = PropertyField(property);
        var indexField = IndexField(arrayIndex);
        var priorityField = PriorityField(priority);

        var apdu = new byte[ConfirmedRequestHeaderLength + 5 + propertyField.Length +
                            indexField.Length + 1 + valueWithTag.Length + 1 + priorityField.Length];

        WriteConfirmedHeader(apdu, BacnetConstants.ServiceWriteProperty, invokeId);

        apdu[4] = BacnetConstants.ContextTagHeader(ContextObjectId, 4);
        BinaryPrimitives.WriteUInt32BigEndian(apdu.AsSpan(5, 4), id.ToWire());

        var offset = 9;
        propertyField.CopyTo(apdu.AsSpan(offset));
        offset += propertyField.Length;
        indexField.CopyTo(apdu.AsSpan(offset));
        offset += indexField.Length;

        // [3] 属性值是「打开标签 + 应用标签值 + 关闭标签」。
        apdu[offset++] = BacnetConstants.ContextTagOpening(ContextWriteValue);
        valueWithTag.CopyTo(apdu.AsSpan(offset));
        offset += valueWithTag.Length;
        apdu[offset++] = BacnetConstants.ContextTagClosing(ContextWriteValue);

        priorityField.CopyTo(apdu.AsSpan(offset));

        return apdu;
    }

    /// <summary>
    /// ReadPropertyMultiple 确认请求：对象标识符 [0] + 属性引用列表 [1]。
    ///
    /// 每个引用是「属性标识符 [0] + 可选数组索引 [1]」，整体包在 [1] 打开/关闭标签里。
    /// 同一对象多个属性合并成一条请求，是 RPM 减少请求数的全部意义。
    /// </summary>
    public static byte[] BuildReadPropertyMultiple(
        BacnetObjectId id, IReadOnlyList<(int Property, int ArrayIndex)> refs, byte invokeId)
    {
        if (refs.Count == 0)
            throw DriverException.Address("bacnet", "encode",
                "ReadPropertyMultiple needs at least one property reference");

        var fields = new byte[refs.Count][];
        var fieldsLength = 0;
        for (var r = 0; r < refs.Count; r++)
        {
            var (property, arrayIndex) = refs[r];
            var propertyField = PropertyField(property, ContextRpmRefProperty);
            var indexField = IndexField(arrayIndex, ContextRpmRefIndex);
            var field = new byte[propertyField.Length + indexField.Length];
            propertyField.CopyTo(field, 0);
            indexField.CopyTo(field, propertyField.Length);
            fields[r] = field;
            fieldsLength += field.Length;
        }

        var apdu = new byte[ConfirmedRequestHeaderLength + 5 + 1 + fieldsLength + 1];
        WriteConfirmedHeader(apdu, BacnetConstants.ServiceReadPropertyMultiple, invokeId);

        apdu[4] = BacnetConstants.ContextTagHeader(ContextObjectId, 4);
        BinaryPrimitives.WriteUInt32BigEndian(apdu.AsSpan(5, 4), id.ToWire());

        var offset = 9;
        apdu[offset++] = BacnetConstants.ContextTagOpening(1);
        foreach (var field in fields)
        {
            field.CopyTo(apdu.AsSpan(offset));
            offset += field.Length;
        }
        apdu[offset] = BacnetConstants.ContextTagClosing(1);

        return apdu;
    }

    /// <summary>
    /// SubscribeCOV 确认请求：订阅者进程号 [0] + 被监视对象 [1] + 是否要确认通知 [2]
    /// + 可选生命周期 [3]。
    ///
    /// 本版固定 <paramref name="issueConfirmedNotifications"/> = false（只要 Unconfirmed 通知），
    /// 且默认不带 lifetime（永久直到退订）。
    /// </summary>
    public static byte[] BuildSubscribeCov(
        byte invokeId, ushort subscriberProcessId, BacnetObjectId objectId,
        bool issueConfirmedNotifications = false, uint? lifetime = null)
    {
        var pidField = ContextUnsignedField(0, subscriberProcessId);
        var objectField = ObjectIdField(1, objectId);
        var issueField = new[] { BacnetConstants.ContextTagHeader(2, issueConfirmedNotifications ? 1 : 0) };
        var lifeField = lifetime.HasValue
            ? ContextUnsignedField(3, lifetime.Value)
            : Array.Empty<byte>();

        var apdu = new byte[ConfirmedRequestHeaderLength + pidField.Length + objectField.Length +
                            issueField.Length + lifeField.Length];
        WriteConfirmedHeader(apdu, BacnetConstants.ServiceSubscribeCov, invokeId);

        var offset = ConfirmedRequestHeaderLength;
        pidField.CopyTo(apdu.AsSpan(offset));
        offset += pidField.Length;
        objectField.CopyTo(apdu.AsSpan(offset));
        offset += objectField.Length;
        issueField.CopyTo(apdu.AsSpan(offset));
        offset += issueField.Length;
        lifeField.CopyTo(apdu.AsSpan(offset));

        return apdu;
    }

    /// <summary>
    /// UnsubscribeCOV 确认请求：订阅者进程号 [0] + 被监视对象 [1] + cancelCOV [2]=TRUE。
    ///
    /// cancelCOV 是上下文标签 boolean，值就写在标签头的 LVT 里（TRUE = 0x29，没有载荷），
    /// 不是「标签 + 一个 0x01 字节」。
    /// </summary>
    public static byte[] BuildUnsubscribeCov(
        byte invokeId, ushort subscriberProcessId, BacnetObjectId objectId)
    {
        var pidField = ContextUnsignedField(0, subscriberProcessId);
        var objectField = ObjectIdField(1, objectId);

        var apdu = new byte[ConfirmedRequestHeaderLength + pidField.Length + objectField.Length + 1];
        WriteConfirmedHeader(apdu, BacnetConstants.ServiceSubscribeCov, invokeId);

        var offset = ConfirmedRequestHeaderLength;
        pidField.CopyTo(apdu.AsSpan(offset));
        offset += pidField.Length;
        objectField.CopyTo(apdu.AsSpan(offset));
        offset += objectField.Length;
        apdu[offset] = BacnetConstants.ContextTagHeader(2, 1); // cancelCOV = TRUE, value in LVT

        return apdu;
    }

    /// <summary>
    /// UnconfirmedCOVNotification：订阅者进程号 [0] + 发起设备 [1] + 被监视对象 [2] +
    /// time-remaining [3] + 值列表 [4]。
    ///
    /// 注意值列表里每个值的上下文标签是 [2]（与 ReadProperty-ACK 的 [3]、RPM 的 [4] 都不同）。
    /// </summary>
    public static byte[] BuildUnconfirmedCovNotification(CovNotification notification)
    {
        var pidField = ContextUnsignedField(0, notification.SubscriberProcessId);
        var initiatingField = ObjectIdField(1, notification.InitiatingDevice);
        var monitoredField = ObjectIdField(2, notification.MonitoredObject);
        var timeField = ContextUnsignedField(3, notification.TimeRemaining);

        var valueFields = new byte[notification.Values.Count][];
        var valuesLength = 0;
        for (var v = 0; v < notification.Values.Count; v++)
        {
            var value = notification.Values[v];
            var propertyField = PropertyField(value.Property, ContextRpmRefProperty);
            var indexField = IndexField(value.ArrayIndex, ContextRpmRefIndex);
            var field = new byte[propertyField.Length + indexField.Length + 1 + value.ValueWithTag.Length + 1];
            propertyField.CopyTo(field, 0);
            indexField.CopyTo(field, propertyField.Length);
            var offset = propertyField.Length + indexField.Length;
            field[offset++] = BacnetConstants.ContextTagOpening(2);
            value.ValueWithTag.CopyTo(field, offset);
            offset += value.ValueWithTag.Length;
            field[offset] = BacnetConstants.ContextTagClosing(2);
            valueFields[v] = field;
            valuesLength += field.Length;
        }

        var apdu = new byte[2 + pidField.Length + initiatingField.Length + monitoredField.Length +
                            timeField.Length + 1 + valuesLength + 1];
        apdu[0] = BacnetConstants.ApduUnconfirmedRequest;
        apdu[1] = BacnetConstants.ServiceUnconfirmedCovNotification;

        var cursor = 2;
        pidField.CopyTo(apdu.AsSpan(cursor));
        cursor += pidField.Length;
        initiatingField.CopyTo(apdu.AsSpan(cursor));
        cursor += initiatingField.Length;
        monitoredField.CopyTo(apdu.AsSpan(cursor));
        cursor += monitoredField.Length;
        timeField.CopyTo(apdu.AsSpan(cursor));
        cursor += timeField.Length;
        apdu[cursor++] = BacnetConstants.ContextTagOpening(4);
        foreach (var field in valueFields)
        {
            field.CopyTo(apdu.AsSpan(cursor));
            cursor += field.Length;
        }
        apdu[cursor] = BacnetConstants.ContextTagClosing(4);

        return apdu;
    }

    /// <summary>对象标识符上下文标签字段：[tag] + 4 字节线上对象标识符。</summary>
    private static byte[] ObjectIdField(int contextTag, BacnetObjectId id)
    {
        var field = new byte[5];
        field[0] = BacnetConstants.ContextTagHeader(contextTag, 4);
        BinaryPrimitives.WriteUInt32BigEndian(field.AsSpan(1, 4), id.ToWire());
        return field;
    }

    private static void WriteConfirmedHeader(byte[] apdu, byte service, byte invokeId)
    {
        apdu[0] = BacnetConstants.ApduConfirmedRequest;
        apdu[1] = BacnetConstants.ConfirmedRequestMaxSegMaxApdu;
        apdu[2] = invokeId;
        apdu[3] = service;
    }

    /// <summary>属性标识符字段：上下文标签（默认 1）+ 极小编码的无符号整数（1..4 字节）。</summary>
    private static byte[] PropertyField(int property, int contextTag = ContextPropertyId)
    {
        if (property is < 0 or > 0x3FFFFF)
            throw DriverException.Address("bacnet", "encode",
                $"property identifier {property} out of range (0..4194303)");

        var bytes = property switch
        {
            <= 0xFF => new[] { (byte)property },
            <= 0xFFFF => new[] { (byte)(property >> 8), (byte)property },
            _ => new[] { (byte)(property >> 24), (byte)(property >> 16), (byte)(property >> 8), (byte)property },
        };

        var field = new byte[1 + bytes.Length];
        field[0] = BacnetConstants.ContextTagHeader(contextTag, bytes.Length);
        bytes.CopyTo(field, 1);
        return field;
    }

    /// <summary>
    /// 可选数组索引字段：上下文标签 2 + 极小编码无符号整数；<c>-1</c> 返回空数组。
    /// 索引 0 是合法值（数组长度），不能被当成「没有索引」。
    /// </summary>
    private static byte[] IndexField(int arrayIndex, int contextTag = ContextArrayIndex)
    {
        if (arrayIndex == -1) return Array.Empty<byte>();
        if (arrayIndex < 0)
            throw DriverException.Address("bacnet", "encode",
                $"array index {arrayIndex} is invalid; use -1 for the whole value");
        return ContextUnsignedField(contextTag, (ulong)arrayIndex);
    }

    /// <summary>可选写优先级字段：上下文标签 4 + 无符号整数；<c>0</c> 返回空数组。</summary>
    private static byte[] PriorityField(int priority)
    {
        if (priority == 0) return Array.Empty<byte>();
        if (priority is < 1 or > 16)
            throw DriverException.Address("bacnet", "encode",
                $"write priority {priority} out of range (1..16, or 0 for no priority)");
        return ContextUnsignedField(ContextWritePriority, (ulong)priority);
    }

    /// <summary>上下文标签 + 极小编码的无符号整数（1..4 字节）。</summary>
    private static byte[] ContextUnsignedField(int contextTag, ulong value)
    {
        Span<byte> buffer = stackalloc byte[8];
        BinaryPrimitives.WriteUInt64BigEndian(buffer, value);

        var start = 0;
        while (start < buffer.Length - 1 && buffer[start] == 0) start++;
        var payloadLength = buffer.Length - start;

        var field = new byte[1 + payloadLength];
        field[0] = BacnetConstants.ContextTagHeader(contextTag, payloadLength);
        buffer[start..].CopyTo(field.AsSpan(1));
        return field;
    }

    // ------------------------------------------------------------------
    // 响应（从站侧构造，测试与内置从站用）
    // ------------------------------------------------------------------

    /// <summary>I-Am：未确认请求，声明设备对象标识符。</summary>
    /// <param name="maxApduCode">
    /// max-APDU-length-accepted 的**枚举值**，不是字节数：0=50 … 4=1024 … 10=65535。
    /// 传字节数（1024）会写出 0x00 0x04，对面按枚举读成「50 字节」。
    /// </param>
    public static byte[] BuildIAm(int deviceInstance, int maxApduCode = 4, uint vendorId = 0)
    {
        if (deviceInstance is < 0 or > BacnetObjectId.MaxInstance)
            throw DriverException.Address("bacnet", "encode",
                $"device instance {deviceInstance} out of range (0..{BacnetObjectId.MaxInstance})");

        var deviceId = new BacnetObjectId(BacnetConstants.ObjectTypeDevice, deviceInstance);

        var maxApduBytes = Unsigned((ulong)CheckedMaxApduCode(maxApduCode));
        var vendorBytes = Unsigned(vendorId);

        var apdu = new byte[2 + 5 + (1 + maxApduBytes.Length) + (1 + vendorBytes.Length)];
        apdu[0] = BacnetConstants.ApduUnconfirmedRequest;
        apdu[1] = BacnetConstants.ServiceIAm;

        // [0] 设备对象标识符：上下文标签 0，4 字节。
        apdu[2] = BacnetConstants.ContextTagHeader(ContextObjectId, 4);
        BinaryPrimitives.WriteUInt32BigEndian(apdu.AsSpan(3, 4), deviceId.ToWire());

        // [1] Max APDU：应用标签 unsigned，载荷是枚举值。
        apdu[7] = (byte)((BacnetConstants.TagUnsigned << 4) | maxApduBytes.Length);
        maxApduBytes.CopyTo(apdu, 8);

        // [2] Vendor ID：应用标签 unsigned。
        var vendorOffset = 8 + maxApduBytes.Length;
        apdu[vendorOffset] = (byte)((BacnetConstants.TagUnsigned << 4) | vendorBytes.Length);
        vendorBytes.CopyTo(apdu, vendorOffset + 1);

        return apdu;
    }

    private static int CheckedMaxApduCode(int code)
    {
        // 0..10 是标准枚举（50/128/206/480/1024/1476/…/65535）。别的值对面无法解释。
        if (code is < 0 or > 10)
            throw DriverException.Address("bacnet", "encode",
                $"max-APDU enum code {code} out of range (0..10; 4 = 1024 bytes)");
        return code;
    }

    private static byte[] Unsigned(ulong value)
    {
        var bytes = new byte[8];
        BinaryPrimitives.WriteUInt64BigEndian(bytes, value);

        var start = 0;
        while (start < bytes.Length - 1 && bytes[start] == 0) start++;
        return bytes[start..];
    }

    /// <summary>ReadProperty-ACK（无数组索引）：ComplexAck，带回对象标识符、属性标识符与属性值。</summary>
    public static byte[] BuildReadPropertyAck(
        byte invokeId, BacnetObjectId id, int property, ReadOnlySpan<byte> valueWithTag)
        => BuildReadPropertyAck(invokeId, id, property, arrayIndex: -1, valueWithTag);

    /// <summary>
    /// ReadProperty-ACK：对象标识符 [0] + 属性标识符 [1] + 可选数组索引 [2] +
    /// 属性值 [3]（打开标签 + 应用标签值 + 关闭标签）。
    /// </summary>
    public static byte[] BuildReadPropertyAck(
        byte invokeId, BacnetObjectId id, int property, int arrayIndex, ReadOnlySpan<byte> valueWithTag)
    {
        var propertyField = PropertyField(property);
        var indexField = IndexField(arrayIndex);

        var apdu = new byte[3 + 5 + propertyField.Length + indexField.Length + 1 + valueWithTag.Length + 1];
        apdu[0] = BacnetConstants.ApduComplexAck;
        apdu[1] = invokeId;
        apdu[2] = BacnetConstants.ServiceReadProperty;

        apdu[3] = BacnetConstants.ContextTagHeader(ContextObjectId, 4);
        BinaryPrimitives.WriteUInt32BigEndian(apdu.AsSpan(4, 4), id.ToWire());

        var offset = 8;
        propertyField.CopyTo(apdu.AsSpan(offset));
        offset += propertyField.Length;
        indexField.CopyTo(apdu.AsSpan(offset));
        offset += indexField.Length;

        apdu[offset++] = BacnetConstants.ContextTagOpening(ContextReadValue);
        valueWithTag.CopyTo(apdu.AsSpan(offset));
        offset += valueWithTag.Length;
        apdu[offset] = BacnetConstants.ContextTagClosing(ContextReadValue);

        return apdu;
    }

    /// <summary>
    /// ReadPropertyMultiple-ACK：对象标识符 [0] + 结果列表 [1]，每项是
    /// 属性 [2] + 可选索引 [3] + 值 [4] 或错误 [5]。
    ///
    /// 从站与黄金帧用例共用。正常值走 [4]（打开标签 + 应用标签值 + 关闭标签），
    /// 逐属性错误走 [5]（打开标签 + 两个应用标签 enumerated + 关闭标签），
    /// 与 <see cref="ParseReadPropertyMultiple"/> 逐字节对齐。
    /// </summary>
    public static byte[] BuildReadPropertyMultipleAck(
        byte invokeId, BacnetObjectId id, IReadOnlyList<RpmPropertyResult> results)
    {
        if (results.Count == 0)
            throw DriverException.Address("bacnet", "encode",
                "ReadPropertyMultiple-ACK needs at least one property result");

        var segments = new List<byte[]>(results.Count * 3);
        var length = 3 + 5 + 1 + 1; // APDU 头 + [0] 对象 + [1] 打开 + [1] 关闭

        foreach (var result in results)
        {
            var propertyField = PropertyField(result.Property, ContextRpmResultProperty);
            var indexField = IndexField(result.ArrayIndex, ContextRpmResultIndex);

            byte[] body;
            if (result.Ok)
            {
                body = new byte[1 + result.ValueWithTag!.Length + 1];
                body[0] = BacnetConstants.ContextTagOpening(ContextRpmValue);
                result.ValueWithTag.CopyTo(body, 1);
                body[^1] = BacnetConstants.ContextTagClosing(ContextRpmValue);
            }
            else
            {
                var classField = EnumeratedField(result.ErrorClass);
                var codeField = EnumeratedField(result.ErrorCode);
                body = new byte[1 + classField.Length + codeField.Length + 1];
                body[0] = BacnetConstants.ContextTagOpening(ContextRpmError);
                classField.CopyTo(body, 1);
                codeField.CopyTo(body, 1 + classField.Length);
                body[^1] = BacnetConstants.ContextTagClosing(ContextRpmError);
            }

            segments.Add(propertyField);
            segments.Add(indexField);
            segments.Add(body);
            length += propertyField.Length + indexField.Length + body.Length;
        }

        var apdu = new byte[length];
        apdu[0] = BacnetConstants.ApduComplexAck;
        apdu[1] = invokeId;
        apdu[2] = BacnetConstants.ServiceReadPropertyMultiple;

        apdu[3] = BacnetConstants.ContextTagHeader(ContextObjectId, 4);
        BinaryPrimitives.WriteUInt32BigEndian(apdu.AsSpan(4, 4), id.ToWire());

        var offset = 8;
        apdu[offset++] = BacnetConstants.ContextTagOpening(1);
        foreach (var segment in segments)
        {
            segment.CopyTo(apdu.AsSpan(offset));
            offset += segment.Length;
        }

        apdu[offset] = BacnetConstants.ContextTagClosing(1);
        return apdu;
    }

    /// <summary>应用标签 enumerated（极小编码 1..2 字节），RPM 逐属性错误的 class/code 用。</summary>
    private static byte[] EnumeratedField(int value)
    {
        if (value is < 0 or > 0xFFFF)
            throw DriverException.Address("bacnet", "encode",
                $"enumerated value {value} out of range (0..65535)");

        var bytes = value <= 0xFF
            ? new[] { (byte)value }
            : new[] { (byte)(value >> 8), (byte)value };

        var field = new byte[1 + bytes.Length];
        field[0] = (byte)((BacnetConstants.TagEnumerated << 4) | bytes.Length);
        bytes.CopyTo(field, 1);
        return field;
    }

    /// <summary>SimpleAck：确认请求成功的响应，只带服务选择码。</summary>
    public static byte[] BuildSimpleAck(byte invokeId, byte service)
        => new[] { BacnetConstants.ApduSimpleAck, invokeId, service };

    /// <summary>Error：确认请求失败的响应，带错误类与错误码（均为应用标签 enumerated）。</summary>
    public static byte[] BuildError(byte invokeId, byte service, int errorClass, int errorCode)
    {
        var apdu = new byte[7];
        apdu[0] = BacnetConstants.ApduError;
        apdu[1] = invokeId;
        apdu[2] = service;
        apdu[3] = (byte)((BacnetConstants.TagEnumerated << 4) | 1);
        apdu[4] = (byte)errorClass;
        apdu[5] = (byte)((BacnetConstants.TagEnumerated << 4) | 1);
        apdu[6] = (byte)errorCode;
        return apdu;
    }

    // ------------------------------------------------------------------
    // 响应解析
    // ------------------------------------------------------------------

    /// <summary>确认请求解析结果：成功的属性值（仍带应用标签）或错误类/码。</summary>
    public readonly record struct AckResult(
        bool Ok,
        byte[]? ValueWithTag,
        int ErrorClass,
        int ErrorCode,
        string Describe,
        ErrorKind Kind,
        int ArrayIndex = -1)
    {
        public static AckResult Success(byte[] valueWithTag, int arrayIndex = -1)
            => new(true, valueWithTag, 0, 0, "ok", ErrorKind.Internal, arrayIndex);

        public static AckResult Failure(int errorClass, int errorCode)
            => new(false, null, errorClass, errorCode, DescribeError(errorClass, errorCode),
                KindFor(errorClass, errorCode));

        public static AckResult Failure(string describe, ErrorKind kind = ErrorKind.Protocol)
            => new(false, null, -1, -1, describe, kind);

        /// <summary>
        /// 把「设备说这个对象/属性不存在」与「链路协议坏了」分开。
        ///
        /// 这个分野决定上层要不要熔断：unknown-object / unknown-property / 越权是
        /// 「点表写错」，重试一万次也一样，应落成 address_error 让人去改配置；
        /// 其余（资源不足、服务不支持）才更像链路或设备问题。
        /// </summary>
        private static ErrorKind KindFor(int errorClass, int errorCode)
            => KindForError(errorClass, errorCode);
    }

    /// <summary>把 BACnet 错误类/码公开映射成驱动质量分类，RPM 逐属性错误也要用同一口径。</summary>
    public static ErrorKind KindForError(int errorClass, int errorCode)
    {
        return errorClass switch
        {
            1 => ErrorKind.Address, // object: unknown-object
            2 => ErrorKind.Address, // property: unknown-property / invalid-data-type
            3 => ErrorKind.Address, // resources: 越界分配，属于配置口径
            4 => ErrorKind.Permission, // security: 越权
            _ => ErrorKind.Protocol,
        };
    }

    /// <summary>ReadPropertyMultiple 单个属性的结果：正常值（带应用标签）或逐属性错误。</summary>
    public readonly record struct RpmPropertyResult(
        int Property,
        int ArrayIndex,
        byte[]? ValueWithTag,
        int ErrorClass,
        int ErrorCode,
        string Describe,
        ErrorKind Kind)
    {
        public bool Ok => ValueWithTag is not null;
    }

    /// <summary>
    /// ReadPropertyMultiple 的整条响应结果。
    ///
    /// 组级失败（整条 Error PDU / Reject PDU）带 <see cref="ErrorClass"/>、<see cref="ErrorCode"/>、
    /// <see cref="Kind"/> 与 <see cref="Rejected"/>：驱动靠 `Rejected || ErrorClass == 5` 判断
    /// 「设备不支持 RPM」并回退，超时/链路故障不算不支持。
    /// </summary>
    public readonly record struct RpmAckResult(
        bool Ok,
        string Describe,
        IReadOnlyList<RpmPropertyResult> Results,
        int ErrorClass,
        int ErrorCode,
        ErrorKind Kind,
        bool Rejected)
    {
        public static RpmAckResult Success(IReadOnlyList<RpmPropertyResult> results)
            => new(true, "ok", results, 0, 0, ErrorKind.Internal, false);

        public static RpmAckResult Failure(int errorClass, int errorCode)
            => new(false, DescribeError(errorClass, errorCode), Array.Empty<RpmPropertyResult>(),
                errorClass, errorCode, KindForError(errorClass, errorCode), false);

        public static RpmAckResult Failure(
            string describe, ErrorKind kind = ErrorKind.Protocol, bool rejected = false,
            int errorClass = -1, int errorCode = -1)
            => new(false, describe, Array.Empty<RpmPropertyResult>(),
                errorClass, errorCode, kind, rejected);
    }

    /// <summary>COV 通知里的一个属性值：属性标识符、可选数组索引、带应用标签的值。</summary>
    public readonly record struct CovValue(int Property, int ArrayIndex, byte[] ValueWithTag);

    /// <summary>UnconfirmedCOVNotification 的参数。</summary>
    public readonly record struct CovNotification(
        ushort SubscriberProcessId,
        BacnetObjectId InitiatingDevice,
        BacnetObjectId MonitoredObject,
        uint TimeRemaining,
        IReadOnlyList<CovValue> Values);

    /// <summary>
    /// 解析 ReadProperty 的响应。
    ///
    /// <paramref name="expectedInvokeId"/> 用于核对响应确实属于本请求：同一条 UDP 流上
    /// 晚到的上一个请求的响应如果被当成这个请求的值，点位质量仍会是 good——
    /// 这是 BACnet 采集里最隐蔽的一类错值。
    /// </summary>
    public static AckResult ParseReadProperty(ReadOnlySpan<byte> apdu, byte expectedInvokeId)
        => ParseReadProperty(apdu, expectedInvokeId, expectedArrayIndex: -1);

    /// <summary>
    /// 解析 ReadProperty 的响应。
    ///
    /// <paramref name="expectedInvokeId"/> 用于核对响应确实属于本请求：同一条 UDP 流上
    /// 晚到的上一个请求的响应如果被当成这个请求的值，点位质量仍会是 good——
    /// 这是 BACnet 采集里最隐蔽的一类错值。
    ///
    /// <paramref name="expectedArrayIndex"/> 用于核对回包里的可选数组索引：请求要的是
    /// 第 2 个元素、设备回整段（不带索引）时不能拿第一个元素冒充。
    /// </summary>
    public static AckResult ParseReadProperty(
        ReadOnlySpan<byte> apdu, byte expectedInvokeId, int expectedArrayIndex)
    {
        if (apdu.IsEmpty)
            return AckResult.Failure("empty response");

        var pduType = (byte)(apdu[0] & 0xF0);

        if (pduType == BacnetConstants.ApduError)
            return ParseError(apdu, expectedInvokeId);

        if (pduType == BacnetConstants.ApduReject)
            return AckResult.Failure(
                $"device rejected the request (reject reason 0x{(apdu.Length > 2 ? apdu[2] : 0):x2}); " +
                "the object or property is not addressable by this build's minimal subset");

        if (pduType != BacnetConstants.ApduComplexAck)
            return AckResult.Failure(
                $"unexpected APDU type 0x{apdu[0]:x2} for a ReadProperty response");

        if (apdu.Length < 3)
            return AckResult.Failure("complex-ack shorter than its header");

        // 分段响应（首字节 bit3 = segmented）不重组：假装读到了会把第一段的值当成全值。
        if ((apdu[0] & 0x08) != 0)
            return AckResult.Failure(
                "device returned a segmented complex-ack; this build does not reassemble segments",
                ErrorKind.Unsupported);

        if (apdu[1] != expectedInvokeId)
            return AckResult.Failure(
                $"response carries invoke-id {apdu[1]} but the request used {expectedInvokeId}");

        if (apdu[2] != BacnetConstants.ServiceReadProperty)
            return AckResult.Failure(
                $"complex-ack is for service 0x{apdu[2]:x2}, not ReadProperty");

        var i = 3;

        // [0] 对象标识符：上下文标签 0，定长 4 字节。
        if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagHeader(ContextObjectId, 4))
            return AckResult.Failure("complex-ack does not start with an object identifier");
        i += 5;

        // [1] 属性标识符：上下文标签 1，长度 1..4。
        if (i >= apdu.Length ||
            (apdu[i] & BacnetConstants.ContextTagClassBit) == 0 ||
            (apdu[i] >> 4) != ContextPropertyId)
            return AckResult.Failure("complex-ack has no property identifier");
        var propertyLength = apdu[i] & 0x07;
        if (propertyLength is 0 or > 4)
            return AckResult.Failure($"complex-ack property identifier has implausible length {propertyLength}");
        i += 1 + propertyLength;

        // [2] 可选数组索引：请求/回包的索引必须一致。请求整段（-1）时设备不应回索引；
        // 请求某个元素时设备必须回同一个索引，否则不能拿整段或别的元素冒充。
        var actualArrayIndex = -1;
        if (i < apdu.Length &&
            (apdu[i] & BacnetConstants.ContextTagClassBit) != 0 &&
            (apdu[i] >> 4) == ContextArrayIndex)
        {
            var indexLength = apdu[i] & 0x07;
            if (indexLength is 0 or > 4)
                return AckResult.Failure($"complex-ack array index has implausible length {indexLength}");
            if (!TryReadContextUnsigned(apdu, i, out var parsedIndex))
                return AckResult.Failure("complex-ack array index is malformed");
            actualArrayIndex = checked((int)parsedIndex);
            i += 1 + indexLength;
        }

        if (actualArrayIndex != expectedArrayIndex)
            return AckResult.Failure(
                $"complex-ack array index {actualArrayIndex} does not match the requested " +
                $"index {expectedArrayIndex}");

        // [3] 属性值：打开标签 + 应用标签值 + 关闭标签。
        if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagOpening(ContextReadValue))
            return AckResult.Failure("complex-ack has no open tag for the property value");
        i += 1;

        // 值是一段「应用标签 + 载荷」的不透明字节：不能逐字节扫描找关闭标签，
        // 因为载荷是任意字节，完全可能撞上一个合法的关闭标签（例如 real 1.25
        // = 44 3F A0 00 00，头一个载荷字节 0x3F 本身就是「上下文标签 3 的关闭」）。
        // 正确做法是先解出应用标签拿到确切长度，再往后跳过恰好这么多字节，
        // 关闭标签只出现在值之后——它只可能有一个。
        var valueStart = i;
        if (!BacnetTags.TryMeasureApplicationValue(apdu, i, out _, out var valueLen, out var lengthError))
            return AckResult.Failure(lengthError ?? "complex-ack property value is malformed");
        i += valueLen;

        if (i >= apdu.Length || !BacnetConstants.IsContextClosing(apdu[i]))
            return AckResult.Failure("complex-ack property value is not closed by a context tag");

        i += 1; // 消费关闭标签

        if (i != apdu.Length)
            return AckResult.Failure(
                $"complex-ack has {apdu.Length - i} unexpected trailing byte(s) after the value");

        if (valueLen == 0)
            return AckResult.Failure("complex-ack property value is empty");

        return AckResult.Success(apdu.Slice(valueStart, valueLen).ToArray(), actualArrayIndex);
    }

    /// <summary>读取上下文标签的无符号整数载荷（标签头已确认是目标 tag）。</summary>
    private static bool TryReadContextUnsigned(ReadOnlySpan<byte> apdu, int headerOffset, out ulong value)
    {
        value = 0;
        var length = apdu[headerOffset] & 0x07;
        if (length is 0 or > 4 || headerOffset + 1 + length > apdu.Length)
            return false;

        for (var i = 0; i < length; i++)
            value = (value << 8) | apdu[headerOffset + 1 + i];
        return true;
    }

    /// <summary>
    /// 解析 ReadPropertyMultiple 的响应。
    ///
    /// 与 ReadProperty 不同：每个属性值在 [4]、逐属性错误在 [5]（不是整条 Error PDU）。
    /// 一个属性 unknown-property 不能连带其它属性一起失败，所以结果是一个列表。
    /// </summary>
    public static RpmAckResult ParseReadPropertyMultiple(
        ReadOnlySpan<byte> apdu, byte expectedInvokeId, BacnetObjectId expectedObject)
    {
        if (apdu.IsEmpty)
            return RpmAckResult.Failure("empty response");

        var pduType = (byte)(apdu[0] & 0xF0);

        if (pduType == BacnetConstants.ApduError)
        {
            if (apdu.Length < 7)
                return RpmAckResult.Failure("error PDU is shorter than 7 bytes");
            if (apdu[1] != expectedInvokeId)
                return RpmAckResult.Failure(
                    $"error carries invoke-id {apdu[1]} but the request used {expectedInvokeId}");
            return RpmAckResult.Failure(apdu[4], apdu[6]);
        }

        if (pduType == BacnetConstants.ApduReject)
            return RpmAckResult.Failure(
                $"device rejected the ReadPropertyMultiple request (reject reason " +
                $"0x{(apdu.Length > 2 ? apdu[2] : 0):x2})",
                ErrorKind.Protocol, rejected: true);

        if (pduType != BacnetConstants.ApduComplexAck)
            return RpmAckResult.Failure(
                $"unexpected APDU type 0x{apdu[0]:x2} for a ReadPropertyMultiple response");

        if (apdu.Length < 3)
            return RpmAckResult.Failure("complex-ack shorter than its header");

        if ((apdu[0] & 0x08) != 0)
            return RpmAckResult.Failure(
                "device returned a segmented complex-ack; this build does not reassemble segments",
                ErrorKind.Unsupported);

        if (apdu[1] != expectedInvokeId)
            return RpmAckResult.Failure(
                $"response carries invoke-id {apdu[1]} but the request used {expectedInvokeId}");

        if (apdu[2] != BacnetConstants.ServiceReadPropertyMultiple)
            return RpmAckResult.Failure(
                $"complex-ack is for service 0x{apdu[2]:x2}, not ReadPropertyMultiple");

        var i = 3;

        // [0] 对象标识符：必须是本请求的对象，否则回包串了对象。
        if (i + 5 > apdu.Length || apdu[i] != BacnetConstants.ContextTagHeader(ContextObjectId, 4))
            return RpmAckResult.Failure("complex-ack does not start with an object identifier");
        var actualObject = BacnetObjectId.FromWire(BinaryPrimitives.ReadUInt32BigEndian(apdu.Slice(i + 1, 4)));
        i += 5;
        if (actualObject != expectedObject)
            return RpmAckResult.Failure(
                $"response is for {actualObject.Describe()}, but the request was for {expectedObject.Describe()}");

        // [1] 结果列表打开标签。
        if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagOpening(1))
            return RpmAckResult.Failure("complex-ack has no opening tag for the result list");
        i += 1;

        var results = new List<RpmPropertyResult>();
        var closed = false;

        while (i < apdu.Length)
        {
            if (apdu[i] == BacnetConstants.ContextTagClosing(1))
            {
                i++;
                closed = true;
                break;
            }

            // [2] 属性标识符。
            if ((apdu[i] & BacnetConstants.ContextTagClassBit) == 0 ||
                (apdu[i] >> 4) != ContextRpmResultProperty)
                return RpmAckResult.Failure(
                    $"RPM result has no property identifier (byte 0x{apdu[i]:x2})");
            var propertyLength = apdu[i] & 0x07;
            if (propertyLength is 0 or > 4 || i + 1 + propertyLength > apdu.Length)
                return RpmAckResult.Failure("RPM result property identifier is malformed");
            var property = ReadBigEndianInt(apdu.Slice(i + 1, propertyLength));
            i += 1 + propertyLength;

            // [3] 可选数组索引。
            var arrayIndex = -1;
            if (i < apdu.Length &&
                (apdu[i] & BacnetConstants.ContextTagClassBit) != 0 &&
                (apdu[i] >> 4) == ContextRpmResultIndex)
            {
                var indexLength = apdu[i] & 0x07;
                if (indexLength is 0 or > 4 || !TryReadContextUnsigned(apdu, i, out var parsedIndex))
                    return RpmAckResult.Failure("RPM result array index is malformed");
                arrayIndex = checked((int)parsedIndex);
                i += 1 + indexLength;
            }

            if (i >= apdu.Length)
                return RpmAckResult.Failure("RPM result ends before its value or error");

            if (apdu[i] == BacnetConstants.ContextTagOpening(ContextRpmValue))
            {
                i += 1;
                var valueStart = i;
                if (!BacnetTags.TryMeasureApplicationValue(apdu, i, out _, out var valueLength, out var lengthError))
                    return RpmAckResult.Failure(lengthError ?? "RPM property value is malformed");
                i += valueLength;

                if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagClosing(ContextRpmValue))
                    return RpmAckResult.Failure("RPM property value is not closed by context tag [4]");
                i += 1;

                if (valueLength == 0)
                    return RpmAckResult.Failure("RPM property value is empty");

                results.Add(new RpmPropertyResult(
                    property, arrayIndex, apdu.Slice(valueStart, valueLength).ToArray(),
                    0, 0, "ok", ErrorKind.Internal));
            }
            else if (apdu[i] == BacnetConstants.ContextTagOpening(ContextRpmError))
            {
                i += 1;
                if (!TryReadEnumerated(apdu, ref i, out var errorClass, out var classError))
                    return RpmAckResult.Failure(classError!);
                if (!TryReadEnumerated(apdu, ref i, out var errorCode, out var codeError))
                    return RpmAckResult.Failure(codeError!);

                if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagClosing(ContextRpmError))
                    return RpmAckResult.Failure("RPM property error is not closed by context tag [5]");
                i += 1;

                results.Add(new RpmPropertyResult(
                    property, arrayIndex, null,
                    errorClass, errorCode, DescribeError(errorClass, errorCode),
                    KindForError(errorClass, errorCode)));
            }
            else
            {
                return RpmAckResult.Failure(
                    $"RPM result has neither a [4] value nor a [5] error (byte 0x{apdu[i]:x2})");
            }
        }

        if (!closed)
            return RpmAckResult.Failure("RPM result list is not closed by context tag [1]");
        if (i != apdu.Length)
            return RpmAckResult.Failure(
                $"complex-ack has {apdu.Length - i} unexpected trailing byte(s) after the result list");
        if (results.Count == 0)
            return RpmAckResult.Failure("RPM ack carries no property results");

        return RpmAckResult.Success(results);
    }

    private static int ReadBigEndianInt(ReadOnlySpan<byte> bytes)
    {
        var value = 0u;
        foreach (var b in bytes) value = (value << 8) | b;
        return checked((int)value);
    }

    /// <summary>读一个应用标签 enumerated（RPM 逐属性错误的 error-class / error-code）。</summary>
    private static bool TryReadEnumerated(
        ReadOnlySpan<byte> apdu, ref int offset, out int value, out string? error)
    {
        value = 0;
        error = null;

        if (offset >= apdu.Length)
        {
            error = "missing enumerated value";
            return false;
        }

        byte tag;
        byte[] body;
        int consumed;
        try
        {
            (tag, body, consumed) = BacnetTags.DecodeTag(apdu[offset..]);
        }
        catch (DriverException ex)
        {
            error = ex.Message;
            return false;
        }

        if (tag != BacnetConstants.TagEnumerated)
        {
            error = $"expected an enumerated application tag, got tag {tag}";
            return false;
        }

        if (body.Length is 0 or > 4)
        {
            error = $"enumerated value has implausible length {body.Length}";
            return false;
        }

        value = ReadBigEndianInt(body);
        offset += consumed;
        return true;
    }

    /// <summary>
    /// 解析 UnconfirmedCOVNotification。
    ///
    /// 值列表里每个值用上下文标签 [2] 包住（不是 ReadProperty-ACK 的 [3]）：解析时必须
    /// 先按应用标签量出值的长度再跳，不能扫 0x2F 找关闭标签——REAL 的载荷完全可能撞上它。
    /// </summary>
    public static bool TryParseUnconfirmedCovNotification(
        ReadOnlySpan<byte> apdu, out CovNotification notification, out string? error)
    {
        notification = default;
        error = null;

        if (apdu.Length < 2)
        {
            error = "COV notification is shorter than its APDU header";
            return false;
        }

        if ((apdu[0] & 0xF0) != BacnetConstants.ApduUnconfirmedRequest)
        {
            error = $"unexpected APDU type 0x{apdu[0]:x2} for a COV notification";
            return false;
        }

        if (apdu[1] != BacnetConstants.ServiceUnconfirmedCovNotification)
        {
            error = $"APDU is service 0x{apdu[1]:x2}, not UnconfirmedCOVNotification";
            return false;
        }

        var i = 2;

        // [0] subscriberProcessIdentifier。
        if (!TryReadContextUnsignedAt(apdu, ref i, 0, out var pidValue, out error))
            return false;
        if (pidValue > ushort.MaxValue)
        {
            error = $"COV subscriber process id {pidValue} exceeds 16 bits";
            return false;
        }

        // [1] initiatingDeviceIdentifier。
        if (!TryReadContextObjectId(apdu, ref i, 1, out var initiatingDevice, out error))
            return false;

        // [2] monitoredObjectIdentifier。
        if (!TryReadContextObjectId(apdu, ref i, 2, out var monitoredObject, out error))
            return false;

        // [3] timeRemaining。
        if (!TryReadContextUnsignedAt(apdu, ref i, 3, out var timeRemaining, out error))
            return false;
        if (timeRemaining > uint.MaxValue)
        {
            error = $"COV time-remaining {timeRemaining} exceeds 32 bits";
            return false;
        }

        // [4] listOfValues 打开标签。
        if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagOpening(4))
        {
            error = "COV notification has no opening tag for the value list";
            return false;
        }
        i += 1;

        var values = new List<CovValue>();
        var closed = false;

        while (i < apdu.Length)
        {
            if (apdu[i] == BacnetConstants.ContextTagClosing(4))
            {
                i += 1;
                closed = true;
                break;
            }

            // [0] propertyIdentifier。
            if (!TryReadContextUnsignedAt(apdu, ref i, ContextRpmRefProperty, out var propertyValue, out error))
                return false;
            if (propertyValue > 0x3FFFFF)
            {
                error = $"COV property identifier {propertyValue} out of range";
                return false;
            }

            // [1] propertyArrayIndex（可选）。
            var arrayIndex = -1;
            if (i < apdu.Length &&
                (apdu[i] & BacnetConstants.ContextTagClassBit) != 0 &&
                (apdu[i] >> 4) == ContextRpmRefIndex)
            {
                if (!TryReadContextUnsignedAt(apdu, ref i, ContextRpmRefIndex, out var indexValue, out error))
                    return false;
                if (indexValue > int.MaxValue)
                {
                    error = $"COV array index {indexValue} exceeds 31 bits";
                    return false;
                }
                arrayIndex = (int)indexValue;
            }

            // [2] propertyValue 打开 + 应用值 + 关闭。
            if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagOpening(2))
            {
                error = "COV value has no opening tag [2]";
                return false;
            }
            i += 1;

            var valueStart = i;
            if (!BacnetTags.TryMeasureApplicationValue(apdu, i, out _, out var valueLength, out var lengthError))
            {
                error = lengthError ?? "COV property value is malformed";
                return false;
            }
            i += valueLength;

            if (i >= apdu.Length || apdu[i] != BacnetConstants.ContextTagClosing(2))
            {
                error = "COV property value is not closed by context tag [2]";
                return false;
            }
            i += 1;

            if (valueLength == 0)
            {
                error = "COV property value is empty";
                return false;
            }

            values.Add(new CovValue(
                (int)propertyValue, arrayIndex, apdu.Slice(valueStart, valueLength).ToArray()));
        }

        if (!closed)
        {
            error = "COV value list is not closed by context tag [4]";
            return false;
        }

        if (i != apdu.Length)
        {
            error = $"COV notification has {apdu.Length - i} unexpected trailing byte(s)";
            return false;
        }

        notification = new CovNotification(
            (ushort)pidValue, initiatingDevice, monitoredObject, (uint)timeRemaining, values);
        return true;
    }

    private static bool TryReadContextUnsignedAt(
        ReadOnlySpan<byte> apdu, ref int offset, int expectedTag, out ulong value, out string? error)
    {
        value = 0;
        error = null;

        if (offset >= apdu.Length)
        {
            error = $"missing context tag [{expectedTag}]";
            return false;
        }

        var header = apdu[offset];
        if ((header & BacnetConstants.ContextTagClassBit) == 0 || (header >> 4) != expectedTag)
        {
            error = $"expected context tag [{expectedTag}], got byte 0x{header:x2}";
            return false;
        }

        var length = header & 0x07;
        if (length is 0 or > 4)
        {
            error = $"context tag [{expectedTag}] has implausible length {length}";
            return false;
        }

        if (!TryReadContextUnsigned(apdu, offset, out value))
        {
            error = $"context tag [{expectedTag}] is truncated";
            return false;
        }

        offset += 1 + length;
        return true;
    }

    private static bool TryReadContextObjectId(
        ReadOnlySpan<byte> apdu, ref int offset, int expectedTag, out BacnetObjectId id, out string? error)
    {
        id = default;
        error = null;

        if (offset >= apdu.Length)
        {
            error = $"missing object identifier [{expectedTag}]";
            return false;
        }

        var header = apdu[offset];
        if ((header & BacnetConstants.ContextTagClassBit) == 0 || (header >> 4) != expectedTag)
        {
            error = $"expected object identifier [{expectedTag}], got byte 0x{header:x2}";
            return false;
        }

        if ((header & 0x07) != 4 || offset + 5 > apdu.Length)
        {
            error = $"object identifier [{expectedTag}] is not a 4-byte field";
            return false;
        }

        id = BacnetObjectId.FromWire(BinaryPrimitives.ReadUInt32BigEndian(apdu.Slice(offset + 1, 4)));
        offset += 5;
        return true;
    }

    private static AckResult ParseError(ReadOnlySpan<byte> apdu, byte expectedInvokeId)
    {
        if (apdu.Length < 7)
            return AckResult.Failure("error PDU is shorter than 7 bytes");

        if (apdu[1] != expectedInvokeId)
            return AckResult.Failure(
                $"error carries invoke-id {apdu[1]} but the request used {expectedInvokeId}");

        // [3]=error-class 标签、[4]=值、[5]=error-code 标签、[6]=值。
        var errorClass = apdu[4];
        var errorCode = apdu[6];
        return AckResult.Failure(errorClass, errorCode);
    }

    /// <summary>解析 SimpleAck：核对 invoke-id 与服务选择码。</summary>
    public static AckResult ParseSimpleAck(ReadOnlySpan<byte> apdu, byte expectedInvokeId, byte expectedService)
    {
        if (apdu.IsEmpty || (apdu[0] & 0xF0) == BacnetConstants.ApduError)
            return ParseReadProperty(apdu, expectedInvokeId);

        if ((apdu[0] & 0xF0) == BacnetConstants.ApduReject)
            return AckResult.Failure(
                $"device rejected the request (reject reason 0x{(apdu.Length > 2 ? apdu[2] : 0):x2})");

        if ((apdu[0] & 0xF0) != BacnetConstants.ApduSimpleAck)
            return AckResult.Failure($"unexpected APDU type 0x{apdu[0]:x2} for a SimpleAck");

        if (apdu.Length < 2 || apdu[1] != expectedInvokeId)
            return AckResult.Failure(
                $"ack carries invoke-id {(apdu.Length > 1 ? apdu[1] : 0)} but the request used {expectedInvokeId}");

        if (apdu.Length >= 3 && apdu[2] != expectedService)
            return AckResult.Failure(
                $"ack is for service 0x{apdu[2]:x2}, expected 0x{expectedService:x2}");

        return AckResult.Success(Array.Empty<byte>());
    }

    /// <summary>判断一条 APDU 是否为 I-Am。</summary>
    public static bool IsIAm(ReadOnlySpan<byte> apdu)
        => apdu.Length >= 2
           && (apdu[0] & 0xF0) == BacnetConstants.ApduUnconfirmedRequest
           && apdu[1] == BacnetConstants.ServiceIAm;

    /// <summary>从 I-Am 里取出设备实例号。只解析第一个参数（设备对象标识符）。</summary>
    public static int ParseIAmDeviceInstance(ReadOnlySpan<byte> apdu)
    {
        if (!IsIAm(apdu))
            throw DriverException.ProtocolError("bacnet", "decode", "response is not an I-Am");

        if (apdu.Length < 3 || apdu[2] != BacnetConstants.ContextTagHeader(ContextObjectId, 4))
            throw DriverException.ProtocolError("bacnet", "decode",
                "I-Am does not start with a context-tagged device object identifier");

        if (apdu.Length < 7)
            throw DriverException.ProtocolError("bacnet", "decode", "I-Am device object identifier is truncated");

        return BacnetObjectId.FromWire(BinaryPrimitives.ReadUInt32BigEndian(apdu.Slice(3, 4))).Instance;
    }

    // ------------------------------------------------------------------
    // 错误描述
    // ------------------------------------------------------------------

    /// <summary>
    /// 把错误类/码翻成运维看得懂的句子。未收录的给数字，不假装认识。
    /// 只列采集现场最常见的几个：对象/属性不存在、越权、类型不符。
    /// </summary>
    public static string DescribeError(int errorClass, int errorCode)
    {
        var classText = errorClass switch
        {
            0 => "device",
            1 => "object",
            2 => "property",
            3 => "resources",
            4 => "security",
            5 => "services",
            _ => $"class#{errorClass}",
        };

        var codeText = errorCode switch
        {
            0 => "other",
            9 => "invalid-data-type",
            27 => "read-access-denied",
            31 => "unknown-object",
            32 => "unknown-property",
            40 => "write-access-denied",
            41 => "invalid-array-index",
            42 => "property-is-not-an-array",
            _ => $"code#{errorCode}",
        };

        return $"bacnet error: {classText}/{codeText} (class {errorClass}, code {errorCode})";
    }
}
