using Uic.Codec.Bacnet;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// BACnet/IP 报文级验收：每一串 hex 都按 ASHRAE 135 的字段布局手算出来，
/// 不是「编码一次再解码一次、两边相等」的自洽断言。
///
/// 这样写的原因：编解码器自己前后一致，可以完全错在同一处（例如 NPDU 少一个版本字节、
/// 服务参数漏掉上下文标签），真实设备却一个字节都不认。手算的黄金帧会把这些错当场暴露。
/// </summary>
internal static class BacnetCodecTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("bacnet/who_is_frame", WhoIsFrame));
        tests.Add(new TestCase("bacnet/bvlc_npdu_wrapping", BvlcNpduWrapping));
        tests.Add(new TestCase("bacnet/read_property_frame", ReadPropertyFrame));
        tests.Add(new TestCase("bacnet/read_property_ack_parses_value", ReadPropertyAckParsesValue));
        tests.Add(new TestCase("bacnet/read_property_ack_value_tag_is_three", ReadPropertyValueTagIsThree));
        tests.Add(new TestCase("bacnet/read_property_ack_rejects_wrong_invoke_id", AckRejectsWrongInvokeId));
        tests.Add(new TestCase("bacnet/error_class_maps_to_kind", ErrorClassMapsToKind));
        tests.Add(new TestCase("bacnet/segmented_ack_is_unsupported", SegmentedAckIsUnsupported));
        tests.Add(new TestCase("bacnet/write_property_frame", WritePropertyFrame));
        tests.Add(new TestCase("bacnet/ack_value_contains_closing_lookalike", AckValueContainingClosingLookalike));
        tests.Add(new TestCase("bacnet/simple_ack_round_trip", SimpleAckRoundTrip));
        tests.Add(new TestCase("bacnet/i_am_parses_device_instance", IAmParsesDeviceInstance));
        tests.Add(new TestCase("bacnet/object_id_wire_encoding", ObjectIdWireEncoding));
        tests.Add(new TestCase("bacnet/address_validation", AddressValidation));
        tests.Add(new TestCase("bacnet/object_address_parses_index_and_priority", ObjectAddressIndexAndPriority));
        tests.Add(new TestCase("bacnet/object_address_rejects_bad_priority", ObjectAddressRejectsBadPriority));
        tests.Add(new TestCase("bacnet/object_address_round_trips", ObjectAddressRoundTrips));
        tests.Add(new TestCase("bacnet/read_property_with_array_index_frame", ReadPropertyWithArrayIndexFrame));
        tests.Add(new TestCase("bacnet/read_property_ack_checks_array_index", ReadPropertyAckChecksArrayIndex));
        tests.Add(new TestCase("bacnet/write_property_index_and_priority_frame", WritePropertyIndexAndPriorityFrame));
        tests.Add(new TestCase("bacnet/write_property_rejects_priority_out_of_range", WritePropertyRejectsPriorityOutOfRange));
        tests.Add(new TestCase("bacnet/rpm_request_frame", RpmRequestFrame));
        tests.Add(new TestCase("bacnet/rpm_ack_parses_values_and_errors", RpmAckParsesValuesAndErrors));
        tests.Add(new TestCase("bacnet/rpm_ack_rejects_object_mismatch", RpmAckRejectsObjectMismatch));
        tests.Add(new TestCase("bacnet/rpm_ack_rejects_trailing_bytes", RpmAckRejectsTrailingBytes));
        tests.Add(new TestCase("bacnet/rpm_group_error_fields", RpmGroupErrorFields));
        tests.Add(new TestCase("bacnet/segment_ack_frame", SegmentAckFrame));
        tests.Add(new TestCase("bacnet/segmented_ack_reassembles", SegmentedAckReassembles));
        tests.Add(new TestCase("bacnet/segmented_ack_rejects_gap", SegmentedAckRejectsGap));
        tests.Add(new TestCase("bacnet/segmented_ack_rejects_oversize", SegmentedAckRejectsOversize));
        tests.Add(new TestCase("bacnet/segmented_ack_rejects_wrong_invoke", SegmentedAckRejectsWrongInvoke));
        tests.Add(new TestCase("bacnet/subscribe_cov_frame", SubscribeCovFrame));
        tests.Add(new TestCase("bacnet/unsubscribe_cov_frame", UnsubscribeCovFrame));
        tests.Add(new TestCase("bacnet/cov_notification_parses_values", CovNotificationParsesValues));
        tests.Add(new TestCase("bacnet/cov_notification_rejects_bad_frames", CovNotificationRejectsBadFrames));
        tests.Add(new TestCase("bacnet/tags_round_trip", TagsRoundTrip));
        tests.Add(new TestCase("bacnet/tags_reject_invalid", TagsRejectInvalid));
        tests.Add(new TestCase("bacnet/npdu_version_must_be_one", NpduVersionMustBeOne));
    }

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);

    private static Task WhoIsFrame(TestContext t)
    {
        // Who-Is：APDU = 未确认请求(0x10) + 服务码 0x08，两字节，无参数。
        var apdu = BacnetApdu.BuildWhoIs();
        t.Equal("1008", Hex(apdu), "who-is apdu is the unconfirmed service choice only");

        // 广播封帧：BVLC(81 0A) + 长度(0008) + NPDU(版本 01 + 控制 00) + APDU(1008)。
        var frame = BacnetFrame.Build(apdu, broadcast: true);
        t.Equal("810A000801001008", Hex(frame), "broadcast who-is frame");
        t.Equal(BacnetConstants.BvllFunctionOriginalBroadcast, BacnetFrame.BvllFunction(frame),
            "the frame is a broadcast");

        var unicast = BacnetFrame.Build(apdu, broadcast: false);
        t.Equal("810B000801001008", Hex(unicast), "unicast uses function 0x0B");
        t.Equal("1008", Hex(BacnetFrame.Payload(unicast)), "payload survives the round trip");

        return Task.CompletedTask;
    }

    private static Task BvlcNpduWrapping(TestContext t)
    {
        var apdu = Convert.FromHexString("AABBCC");
        var frame = BacnetFrame.Build(apdu, broadcast: false);

        // BVLC 的 2 字节长度字段包含 BVLC 自己（4 字节）+ NPDU（2）+ APDU（3）= 9。
        t.Equal(9, frame.Length, "frame length");
        t.Equal(9, (frame[2] << 8) | frame[3], "BVLC length counts the whole frame including itself");
        t.Equal(BacnetConstants.BvllTypeBacnetIp, frame[0], "BVLC type is always 0x81");
        t.Equal(BacnetConstants.NpduVersion, frame[4], "NPDU version must be 1");
        t.Equal(0, (int)frame[5], "NPDU control byte 0 means no routing");

        t.Throws<DriverException>(() => BacnetFrame.Payload(frame[..5]).ToArray(),
            "a truncated frame is rejected");
        t.Throws<DriverException>(() =>
            {
                var bad = frame.ToArray();
                bad[0] = 0x82;
                BacnetFrame.Payload(bad).ToArray();
            }, "a non-BACnet/IP BVLC type is rejected");

        return Task.CompletedTask;
    }

    private static Task ReadPropertyFrame(TestContext t)
    {
        // 手算 ReadProperty(analog-input:1, present-value=85)，invoke-id = 7：
        //   APDU 00 04 07 0C                        确认请求/不分段+1024/invoke-id/服务码
        //       0C 00000001                        [0] 对象标识符 = 类型0<<22 | 1
        //       19 55                              [1] 属性标识符 = 85
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var apdu = BacnetApdu.BuildReadProperty(id, BacnetConstants.PropertyPresentValue, invokeId: 7);

        t.Equal("0004070C0C000000011955", Hex(apdu), "read-property apdu matches the wire format");

        // 封成帧之后 BVLC 长度 = 4 + 2 + 11 = 17 = 0x11。
        var frame = BacnetFrame.Build(apdu, broadcast: false);
        t.Equal("810B001101000004070C0C000000011955", Hex(frame), "read-property frame");

        // 属性标识符 > 255 时必须用两字节（present-value 是 85，走一字节分支；
        // 111 status-flags 也一字节；这里挑一个两字节的值验证分支没写反）。
        var wide = BacnetApdu.BuildReadProperty(id, 0x0123, 1);
        t.Contains(Hex(wide), "1A0123", "a 16-bit property id is encoded as two bytes");

        return Task.CompletedTask;
    }

    private static Task ReadPropertyAckParsesValue(TestContext t)
    {
        // 从站回 ComplexAck：real 42.5 → 标签 0x44 + IEEE754 42.5 = 42A80000。
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 42.5), DataType.Float);
        t.Equal("44422A0000", Hex(value), "real 42.5 with its application tag");

        var ackApdu = BacnetApdu.BuildReadPropertyAck(7, id, BacnetConstants.PropertyPresentValue, value);
        var frame = BacnetFrame.Build(ackApdu, broadcast: false);

        var parsed = BacnetApdu.ParseReadProperty(BacnetFrame.Payload(frame), expectedInvokeId: 7);
        t.Ok(parsed.Ok, $"the ack parses ({parsed.Describe})");

        var (tag, body, consumed) = BacnetTags.DecodeTag(parsed.ValueWithTag!);
        t.Equal((int)BacnetConstants.TagReal, (int)tag, "the value is tagged real");
        t.Equal(value.Length, consumed, "the tag declares exactly the bytes it carries");

        var decoded = BacnetTags.DecodeValue(tag, body, DataType.Float);
        t.Equal(42.5d, decoded.AsNumber(), "the value round-trips");

        return Task.CompletedTask;
    }

    /// <summary>
    /// ReadProperty-ACK 的属性值必须是上下文标签 [3]（真实设备与 ASHRAE 135 的样例一致）。
    ///
    /// 回归点：把值标签写回 [2] 时，本实现与自家从站一起错、回环全绿，只有这条黄金帧会当场红。
    /// 黄金帧按规范字段手算：30 07 (ComplexAck/invoke 7) 0C (服务 ReadProperty)
    /// 0C 00000001 ([0] analog-input:1) 19 55 ([1] present-value) 3E ([3] 打开标签)
    /// 44 422A0000 (real 42.5) 3F ([3] 关闭标签)。
    /// </summary>
    private static Task ReadPropertyValueTagIsThree(TestContext t)
    {
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 42.5), DataType.Float);
        var ackApdu = BacnetApdu.BuildReadPropertyAck(7, id, BacnetConstants.PropertyPresentValue, value);

        t.Equal("30070C0C0000000119553E44422A00003F", Hex(ackApdu),
            "read-property-ack closes the value with context tag 3, not 2");
        t.Equal(BacnetConstants.ContextTagOpening(3), ackApdu[^7], "the opening tag is [3]");

        var parsed = BacnetApdu.ParseReadProperty(ackApdu, expectedInvokeId: 7);
        t.Ok(parsed.Ok, $"the ack parses ({parsed.Describe})");
        t.Equal("44422A0000", Hex(parsed.ValueWithTag!), "the value is intact");

        return Task.CompletedTask;
    }

    private static Task AckRejectsWrongInvokeId(TestContext t)
    {
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 1), DataType.Float);
        var ack = BacnetApdu.BuildReadPropertyAck(9, id, BacnetConstants.PropertyPresentValue, value);

        var parsed = BacnetApdu.ParseReadProperty(ack, expectedInvokeId: 7);
        t.Ok(!parsed.Ok, "an ack for another request is not accepted");
        t.Contains(parsed.Describe, "invoke-id", "the error names the mismatch");

        return Task.CompletedTask;
    }

    /// <summary>
    /// BACnet 错误类 → ErrorKind 的整张映射，逐类钉住。
    ///
    /// protocol-status.md §2.4「错误映射」行明写：object/unknown-object、property/unknown-property、
    /// resources → address_error（点表写错）；security → 权限类；其余 → bad。
    /// 这处分野决定质量码怎么落：把 resources 误判成 bad，看板会把「该改配置」和「链路故障」混为一谈；
    /// 把「其余」误判成 address_error，真正的链路/设备故障就和点表错误分不开。
    /// 此前只有 error-class 1（object）与 4（security）被断言过（后者还只断言到 ErrorKind.Permission，
    /// 靠另一条 pipeline 用例间接证明 Permission→Disabled）；class 3（resources）与兜底（其余→Protocol）
    /// 两个分支零断言，把它们塌掉也无人红。
    /// </summary>
    private static Task ErrorClassMapsToKind(TestContext t)
    {
        // 对象不存在：error-class 1 是 object，error-code 31 是 unknown-object。
        // 这种错重试一万次也一样，必须落成 address_error 让人去改点表，而不是 bad。
        var error = BacnetApdu.BuildError(
            invokeId: 3, BacnetConstants.ServiceReadProperty, errorClass: 1, errorCode: 31);

        var parsed = BacnetApdu.ParseReadProperty(error, expectedInvokeId: 3);
        t.Ok(!parsed.Ok, "an error response is not a value");
        t.Equal((int)ErrorKind.Address, (int)parsed.Kind, "unknown-object is an address problem");
        t.Contains(parsed.Describe, "unknown-object", "the reason is preserved for the operator");

        // resources（越界分配）同样属于点表口径，必须落 address_error；此前零断言。
        // 把它改成 bad 会让「点表里对象号越界」被当成链路故障，上层白等一次重连才肯改配置。
        var resources = BacnetApdu.BuildError(
            invokeId: 5, BacnetConstants.ServiceReadProperty, errorClass: 3, errorCode: 39);
        var resourcesParsed = BacnetApdu.ParseReadProperty(resources, expectedInvokeId: 5);
        t.Equal((int)ErrorKind.Address, (int)resourcesParsed.Kind,
            "resources (out-of-range allocation) is an address problem, not a comm fault");

        // 越权（security/写拒绝）不是配置错，是权限问题。
        var denied = BacnetApdu.BuildError(4, BacnetConstants.ServiceWriteProperty, errorClass: 4, errorCode: 40);
        var deniedParsed = BacnetApdu.ParseReadProperty(denied, expectedInvokeId: 4);
        t.Equal((int)ErrorKind.Permission, (int)deniedParsed.Kind, "access denied is a permission problem");

        // 兜底：没单独列出的错误类（如 services）落 Protocol → bad，参与熔断判断；此前零断言。
        var other = BacnetApdu.BuildError(
            invokeId: 6, BacnetConstants.ServiceReadProperty, errorClass: 5, errorCode: 1);
        var otherParsed = BacnetApdu.ParseReadProperty(other, expectedInvokeId: 6);
        t.Equal((int)ErrorKind.Protocol, (int)otherParsed.Kind,
            "an unlisted error class is a protocol problem (a link/device fault, subject to circuit breaking)");

        return Task.CompletedTask;
    }

    private static Task SegmentedAckIsUnsupported(TestContext t)
    {
        // 分段位（首字节 bit3）置上：本实现不重组，必须明确拒绝而不是把第一段当全值。
        var ack = BacnetApdu.BuildReadPropertyAck(
            invokeId: 1,
            new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1),
            BacnetConstants.PropertyPresentValue,
            BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 1), DataType.Float));

        ack[0] |= 0x08;

        var parsed = BacnetApdu.ParseReadProperty(ack, expectedInvokeId: 1);
        t.Ok(!parsed.Ok, "a segmented ack is not silently accepted");
        t.Equal((int)ErrorKind.Unsupported, (int)parsed.Kind, "it is reported as unsupported");
        t.Contains(parsed.Describe, "segmented", "the message says why");

        return Task.CompletedTask;
    }

    private static Task WritePropertyFrame(TestContext t)
    {
        // 手算 WriteProperty(analog-output:7, present-value, real 100.0)：
        //   00 04 02 0F           确认请求 / invoke-id 2 / 服务码 0F
        //   0C 00000007           [0] 对象标识符（类型 1 << 22 | 7 = 0x00400007）
        //   19 55                 [1] 属性标识符 85
        //   3E 44 42C80000 3F     [3] 打开标签 + real 100.0 的应用标签 + 关闭标签
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogOutput, 7);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 100), DataType.Float);
        t.Equal("4442C80000", Hex(value), "real 100.0");

        var apdu = BacnetApdu.BuildWriteProperty(id, BacnetConstants.PropertyPresentValue, value, invokeId: 2);

        t.Equal("0004020F0C0040000719553E4442C800003F", Hex(apdu),
            "write-property apdu matches the wire format");
        t.Ok(BacnetConstants.IsContextClosing(apdu[^1]), "the value is closed by a context closing tag");

        return Task.CompletedTask;
    }

    private static Task AckValueContainingClosingLookalike(TestContext t)
    {
        // 回归：属性值中间的字节可能长得像上下文关闭标签。real 1.25 = 3F A0 00 00，
        // 头一个字节 0x3F 低 4 位是 F。解析 ACK 时若只按「低 4 位 = F」判断关闭，
        // 会把 0x3F 误当关闭标签、把值从中间截断（声明 4 字节却只剩 0 字节）。
        // 关闭标签必须落在上下文 class（bit3=1）里。
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 0);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 1.25), DataType.Float);
        t.Equal("443FA00000", Hex(value), "real 1.25 carries a 0x3F byte in its payload");

        var ack = BacnetApdu.BuildReadPropertyAck(0, id, BacnetConstants.PropertyPresentValue, value);
        var parsed = BacnetApdu.ParseReadProperty(ack, expectedInvokeId: 0);
        t.Ok(parsed.Ok, $"the ack parses ({parsed.Describe})");

        var (tag, body, consumed) = BacnetTags.DecodeTag(parsed.ValueWithTag!);
        t.Equal((int)BacnetConstants.TagReal, (int)tag, "the tag is intact");
        // ValueWithTag 是「标签头 + 载荷」整段；DecodeTag 的 consumed 必须覆盖整段，
        // 否则说明在 0x3F 字节处提前收尾、把值截断了。
        t.Equal(parsed.ValueWithTag!.Length, consumed, "the value is not truncated at the 0x3F byte");
        t.Equal(4, body.Length, "real payload is the full 4 bytes");
        t.Close(1.25, BacnetTags.DecodeValue(tag, body, DataType.Float).AsNumber(), 1e-6, "the value round-trips");

        return Task.CompletedTask;
    }

    private static Task SimpleAckRoundTrip(TestContext t)
    {
        var ack = BacnetApdu.BuildSimpleAck(invokeId: 5, BacnetConstants.ServiceWriteProperty);
        t.Equal("20050F", Hex(ack), "simple-ack is three bytes");

        var ok = BacnetApdu.ParseSimpleAck(ack, expectedInvokeId: 5,
            BacnetConstants.ServiceWriteProperty);
        t.Ok(ok.Ok, "the ack matches the request");

        var wrongId = BacnetApdu.ParseSimpleAck(ack, 6, BacnetConstants.ServiceWriteProperty);
        t.Ok(!wrongId.Ok, "a different invoke-id is not accepted");

        var wrongService = BacnetApdu.ParseSimpleAck(ack, 5, BacnetConstants.ServiceReadProperty);
        t.Ok(!wrongService.Ok, "a different service is not accepted");

        return Task.CompletedTask;
    }

    private static Task IAmParsesDeviceInstance(TestContext t)
    {
        // I-Am：10 00 (未确认/服务码 I-Am=0) + 0C 000003E9 (设备对象标识符，实例 1001)
        //       + 21 04 (max-apdu 枚举码 4 = 1024 字节) + 21 00 (vendor 0)。
        var iAm = BacnetApdu.BuildIAm(deviceInstance: 1001);
        t.Equal("10000C020003E921042100", Hex(iAm), "i-am frame matches the wire format");
        t.Ok(BacnetApdu.IsIAm(iAm), "recognised as an I-Am");
        t.Equal(1001, BacnetApdu.ParseIAmDeviceInstance(iAm), "device instance comes from the object id");

        // Reject I-Am 以外的未确认服务，不能靠「长度够」猜。
        t.Ok(!BacnetApdu.IsIAm(Convert.FromHexString("1008")), "who-is is not an i-am");

        return Task.CompletedTask;
    }

    private static Task ObjectIdWireEncoding(TestContext t)
    {
        // 类型 10 位、实例 22 位，拼成一个 32 位无符号整数。
        var analogInput = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        t.Equal(1u, analogInput.ToWire(), "analog-input:1");
        t.Equal("00000001", Hex(Convert.FromHexString("00000001")), "sanity");

        var binaryValue = new BacnetObjectId(BacnetConstants.ObjectTypeBinaryValue, 0x3FFFFF);
        t.Equal(0x017FFFFFu, binaryValue.ToWire(), "type 5 with the maximum instance");

        var parsed = BacnetObjectId.FromWire(binaryValue.ToWire());
        t.Equal(5, parsed.Type, "type survives the round trip");
        t.Equal(0x3FFFFF, parsed.Instance, "instance survives the round trip");

        t.Equal("binary-value:4194303", parsed.Describe(), "the label is human readable");

        return Task.CompletedTask;
    }

    private static Task AddressValidation(TestContext t)
    {
        // 寄存器/符号/文件寻址不能被 BACnet 驱动吞掉：静默当成某个对象会读错点位。
        t.Throws<DriverException>(
            () => BacnetObjectId.From(PointAddress.Register("holding", 0)),
            "register addressing is rejected");

        // objectType 必须是整数：别名（"analog-input"）留给配置层，编解码层不猜。
        t.Throws<DriverException>(
            () => BacnetObjectId.From(PointAddress.Object("analog-input", 1, "85")),
            "a non-numeric object type is rejected");

        // 10 位类型字段与 22 位实例字段都有上限。
        t.Throws<DriverException>(
            () => BacnetObjectId.From(PointAddress.Object("1024", 1, "85")),
            "object type beyond 10 bits is rejected");
        t.Throws<DriverException>(
            () => BacnetObjectId.From(PointAddress.Object("0", 0x400000, "85")),
            "instance beyond 22 bits is rejected");

        // property 缺省是 present-value：采集点位默认读当前值。
        var noProperty = PointAddress.Object("0", 1, "");
        t.Equal(BacnetConstants.PropertyPresentValue, BacnetObjectId.PropertyOf(noProperty),
            "an empty property defaults to present-value");

        t.Throws<DriverException>(
            () => BacnetObjectId.PropertyOf(PointAddress.Object("0", 1, "present-value")),
            "a named property is rejected rather than guessed");

        return Task.CompletedTask;
    }

    private static Task ObjectAddressIndexAndPriority(TestContext t)
    {
        var plain = AddressText.Parse("object:0:1:85");
        t.Equal(-1, plain.PropIndex, "no index segment means the whole value");
        t.Equal(0, plain.WritePriority, "no priority segment");

        var element = AddressText.Parse("object:0:1:85:2");
        t.Equal(2, element.PropIndex, "array index 2");
        t.Equal(0, element.WritePriority, "index alone does not imply a priority");

        var zero = AddressText.Parse("object:0:1:85:0");
        t.Equal(0, zero.PropIndex, "index 0 is a real array index, not 'no index'");

        var withPriority = AddressText.Parse("object:0:1:85:2:8");
        t.Equal(2, withPriority.PropIndex, "index and priority coexist");
        t.Equal(8, withPriority.WritePriority, "write priority 8");

        var wholeWithPriority = AddressText.Parse("object:0:1:85::8");
        t.Equal(-1, wholeWithPriority.PropIndex, "an empty index segment means the whole value");
        t.Equal(8, wholeWithPriority.WritePriority, "priority still applies to the whole value");

        return Task.CompletedTask;
    }

    private static Task ObjectAddressRejectsBadPriority(TestContext t)
    {
        foreach (var text in new[]
                 {
                     "object:0:1:85:2:0",
                     "object:0:1:85:2:17",
                     "object:0:1:85:2:x",
                     "object:0:1:85:",
                     "object:0:1:85:2:8:9",
                 })
        {
            t.Throws<DriverException>(() => AddressText.Parse(text), $"'{text}' is rejected");
        }

        return Task.CompletedTask;
    }

    private static Task ObjectAddressRoundTrips(TestContext t)
    {
        foreach (var text in new[]
                 {
                     "object:0:1:85",
                     "object:0:1:85:0",
                     "object:0:1:85:2",
                     "object:0:1:85:2:8",
                     "object:0:1:85::8",
                 })
        {
            var once = AddressText.Format(AddressText.Parse(text));
            t.Equal(text, once, $"'{text}' formats back identically");
            t.Equal(once, AddressText.Format(AddressText.Parse(once)), $"'{text}' is stable on reparse");
        }

        return Task.CompletedTask;
    }

    private static Task ReadPropertyWithArrayIndexFrame(TestContext t)
    {
        // 00 04 07 0C           确认请求 / invoke-id 7 / 服务码 0C
        // 0C 00000001           [0] analog-input:1
        // 19 55                 [1] present-value 85
        // 29 02                 [2] 数组索引 2（上下文标签 2 + 1 字节）
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var apdu = BacnetApdu.BuildReadProperty(id, BacnetConstants.PropertyPresentValue,
            arrayIndex: 2, invokeId: 7);
        t.Equal("0004070C0C0000000119552902", Hex(apdu), "read-property carries the array index");

        var whole = BacnetApdu.BuildReadProperty(id, BacnetConstants.PropertyPresentValue, invokeId: 7);
        t.Equal("0004070C0C000000011955", Hex(whole), "no index segment when reading the whole value");

        return Task.CompletedTask;
    }

    private static Task ReadPropertyAckChecksArrayIndex(TestContext t)
    {
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 1), DataType.Float);

        var indexedAck = BacnetApdu.BuildReadPropertyAck(
            invokeId: 7, id, BacnetConstants.PropertyPresentValue, arrayIndex: 1, value);
        var parsed = BacnetApdu.ParseReadProperty(indexedAck, expectedInvokeId: 7, expectedArrayIndex: 2);
        t.Ok(!parsed.Ok, "an ack for a different array index is not accepted");
        t.Contains(parsed.Describe, "array index", "the error names the index mismatch");

        var matching = BacnetApdu.ParseReadProperty(indexedAck, expectedInvokeId: 7, expectedArrayIndex: 1);
        t.Ok(matching.Ok, $"the matching index parses ({matching.Describe})");
        t.Equal(1, matching.ArrayIndex, "the parsed result carries the index");

        var wholeRequest = BacnetApdu.ParseReadProperty(indexedAck, expectedInvokeId: 7);
        t.Ok(!wholeRequest.Ok, "a whole-value request does not accept an indexed ack");

        // 反向：请求某个元素，设备忽略索引回整段——不能拿第一个元素冒充。
        var plainAck = BacnetApdu.BuildReadPropertyAck(
            invokeId: 7, id, BacnetConstants.PropertyPresentValue, value);
        var missing = BacnetApdu.ParseReadProperty(plainAck, expectedInvokeId: 7, expectedArrayIndex: 2);
        t.Ok(!missing.Ok, "an ack that drops the requested index is rejected");

        return Task.CompletedTask;
    }

    private static Task WritePropertyIndexAndPriorityFrame(TestContext t)
    {
        // 00 04 09 0F           确认请求 / invoke-id 9 / 服务码 0F
        // 0C 00000001           [0] analog-input:1
        // 19 55                 [1] present-value 85
        // 29 02                 [2] 数组索引 2
        // 3E 44 3FC00000 3F     [3] 打开标签 + real 1.5 + 关闭标签
        // 49 08                 [4] 写优先级 8
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 1.5), DataType.Float);
        t.Equal("443FC00000", Hex(value), "real 1.5");

        var apdu = BacnetApdu.BuildWriteProperty(id, BacnetConstants.PropertyPresentValue,
            arrayIndex: 2, priority: 8, value, invokeId: 9);

        t.Equal("0004090F0C00000001195529023E443FC000003F4908", Hex(apdu),
            "index sits before the value and priority after it");

        return Task.CompletedTask;
    }

    private static Task WritePropertyRejectsPriorityOutOfRange(TestContext t)
    {
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 1), DataType.Float);

        t.Throws<DriverException>(
            () => BacnetApdu.BuildWriteProperty(id, BacnetConstants.PropertyPresentValue, -1, 17, value, 1),
            "priority 17 is rejected");
        t.Throws<DriverException>(
            () => BacnetApdu.BuildWriteProperty(id, BacnetConstants.PropertyPresentValue, -1, -1, value, 1),
            "a negative priority is rejected");
        t.Throws<DriverException>(
            () => BacnetApdu.BuildWriteProperty(id, BacnetConstants.PropertyPresentValue, -2, 0, value, 1),
            "an array index below -1 is rejected");

        return Task.CompletedTask;
    }

    private static Task RpmRequestFrame(TestContext t)
    {
        // 00 04 03 0E           确认请求 / invoke-id 3 / 服务码 0E
        // 0C 00000001           [0] analog-input:1
        // 1E                    [1] 属性引用列表打开
        // 09 55                 [0] present-value 85
        // 09 6F                 [0] status-flags 111
        // 1F                    [1] 关闭
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var apdu = BacnetApdu.BuildReadPropertyMultiple(
            id, new[] { (85, -1), (111, -1) }, invokeId: 3);
        t.Equal("0004030E0C000000011E0955096F1F", Hex(apdu), "two properties share one RPM request");

        // 带索引的属性引用：09 55 19 02（[0] 属性 85、[1] 索引 2）。
        var indexed = BacnetApdu.BuildReadPropertyMultiple(
            id, new[] { (85, 2) }, invokeId: 3);
        t.Equal("0004030E0C000000011E095519021F", Hex(indexed), "an indexed property reference");

        t.Throws<DriverException>(
            () => BacnetApdu.BuildReadPropertyMultiple(id, Array.Empty<(int, int)>(), 1),
            "an empty RPM request is rejected");

        return Task.CompletedTask;
    }

    private static Task RpmAckParsesValuesAndErrors(TestContext t)
    {
        // 30 05 0E                ComplexAck / invoke 5 / 服务码 0E
        // 0C 00000001             [0] analog-input:1
        // 1E                      [1] 结果列表打开
        // 29 55                   [2] present-value 85
        // 4E 44 3F800000 4F       [4] real 1.0
        // 29 6F                   [2] status-flags 111
        // 5E 91 02 91 20 5F       [5] error class 2 / code 32 (unknown-property)
        // 1F                      [1] 关闭
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var frame = Convert.FromHexString("30050E0C000000011E29554E443F8000004F296F5E910291205F1F");

        var parsed = BacnetApdu.ParseReadPropertyMultiple(frame, expectedInvokeId: 5, id);
        t.Ok(parsed.Ok, $"the RPM ack parses ({parsed.Describe})");
        t.Equal(2, parsed.Results.Count, "both property results are present");

        var value = parsed.Results[0];
        t.Equal(85, value.Property, "the first result is present-value");
        t.Equal(-1, value.ArrayIndex, "no array index on the value");
        t.Ok(value.Ok, "the first result is a value");
        var (tag, body, _) = BacnetTags.DecodeTag(value.ValueWithTag!);
        t.Equal((int)BacnetConstants.TagReal, (int)tag, "the value is tagged real");
        t.Close(1.0, BacnetTags.DecodeValue(tag, body, DataType.Float).AsNumber(), 1e-6, "the value round-trips");

        var error = parsed.Results[1];
        t.Equal(111, error.Property, "the second result is status-flags");
        t.Ok(!error.Ok, "the second result is an error");
        t.Equal(2, error.ErrorClass, "error class property");
        t.Equal(32, error.ErrorCode, "error code unknown-property");
        t.Equal((int)ErrorKind.Address, (int)error.Kind, "unknown-property is an address problem");
        t.Contains(error.Describe, "unknown-property", "the reason is preserved");

        return Task.CompletedTask;
    }

    private static Task RpmAckRejectsObjectMismatch(TestContext t)
    {
        var frame = Convert.FromHexString("30050E0C000000011E29554E443F8000004F1F");
        var other = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 2);

        var parsed = BacnetApdu.ParseReadPropertyMultiple(frame, expectedInvokeId: 5, other);
        t.Ok(!parsed.Ok, "an ack for another object is rejected");
        t.Contains(parsed.Describe, "request was for", "the error names the object mismatch");

        return Task.CompletedTask;
    }

    private static Task RpmAckRejectsTrailingBytes(TestContext t)
    {
        var bytes = new List<byte>(
            Convert.FromHexString("30050E0C000000011E29554E443F8000004F1F"));
        bytes.Add(0x00);

        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var parsed = BacnetApdu.ParseReadPropertyMultiple(bytes.ToArray(), 5, id);
        t.Ok(!parsed.Ok, "trailing bytes after the result list are rejected");
        t.Contains(parsed.Describe, "trailing", "the error names the trailing bytes");

        return Task.CompletedTask;
    }

    private static Task RpmGroupErrorFields(TestContext t)
    {
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);

        // 整条 Error PDU：error class 5 (services) → auto 回退判断依据。
        var error = BacnetApdu.BuildError(
            invokeId: 5, BacnetConstants.ServiceReadPropertyMultiple, errorClass: 5, errorCode: 1);
        var parsedError = BacnetApdu.ParseReadPropertyMultiple(error, 5, id);
        t.Ok(!parsedError.Ok, "a group error is not a value list");
        t.Equal(5, parsedError.ErrorClass, "the group error class is preserved");
        t.Equal(1, parsedError.ErrorCode, "the group error code is preserved");
        t.Ok(!parsedError.Rejected, "an Error PDU is not a Reject");

        var reject = new[] { BacnetConstants.ApduReject, (byte)5, (byte)9 };
        var parsedReject = BacnetApdu.ParseReadPropertyMultiple(reject, 5, id);
        t.Ok(!parsedReject.Ok, "a reject is not a value list");
        t.Ok(parsedReject.Rejected, "the reject flag is set for fallback");

        return Task.CompletedTask;
    }

    private static Task SegmentAckFrame(TestContext t)
    {
        t.Equal("4007000100", Hex(BacnetSegments.BuildSegmentAck(invokeId: 7, sequenceNumber: 0)),
            "SegmentACK is type 0x40 + invoke + seq + window + flags");
        t.Equal("4007000101", Hex(BacnetSegments.BuildSegmentAck(7, 0, negative: true)),
            "the negative flag occupies bit0");

        t.Throws<DriverException>(
            () => BacnetSegments.BuildSegmentAck(7, sequenceNumber: 256),
            "a sequence number beyond one byte is rejected");
        t.Throws<DriverException>(
            () => BacnetSegments.BuildSegmentAck(7, 0, windowSize: 0),
            "a zero window size is rejected");

        return Task.CompletedTask;
    }

    private static Task SegmentedAckReassembles(TestContext t)
    {
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 42.5), DataType.Float);
        var original = BacnetApdu.BuildReadPropertyAck(7, id, BacnetConstants.PropertyPresentValue, value);

        // 把「服务数据」按 4 字节切段；首段/末段的类型位分别是 0x3C / 0x38。
        var data = original.AsSpan(3);
        var chunks = new List<byte[]>();
        for (var offset = 0; offset < data.Length; offset += 4)
            chunks.Add(data.Slice(offset, Math.Min(4, data.Length - offset)).ToArray());

        var assembler = new BacnetSegmentAssembler(7, BacnetConstants.ServiceReadProperty);
        byte[]? rebuilt = null;
        var ackCount = 0;

        for (var s = 0; s < chunks.Count; s++)
        {
            var more = s < chunks.Count - 1;
            var segment = MakeSegment(7, BacnetConstants.ServiceReadProperty, s, more, chunks[s]);
            var accepted = assembler.TryAccept(segment, out var step);
            t.Ok(accepted, $"segment {s} is accepted ({step.Error})");

            if (more)
            {
                t.Ok(!step.Complete, $"segment {s} is not complete");
                t.Equal(Hex(BacnetSegments.BuildSegmentAck(7, s)), Hex(step.AckToSend!),
                    $"segment {s} is acknowledged with its own sequence");
                ackCount++;
            }
            else
            {
                t.Ok(step.Complete, "the last segment completes the response");
                rebuilt = step.Reassembled;
            }
        }

        t.Ok(ackCount > 0, "at least one SegmentACK was requested");
        t.Equal(Hex(original), Hex(rebuilt!), "reassembly restores the original complex-ack byte for byte");

        var parsed = BacnetApdu.ParseReadProperty(rebuilt!, expectedInvokeId: 7);
        t.Ok(parsed.Ok, $"the reassembled ack parses ({parsed.Describe})");

        return Task.CompletedTask;
    }

    private static Task SegmentedAckRejectsGap(TestContext t)
    {
        var assembler = new BacnetSegmentAssembler(7, BacnetConstants.ServiceReadProperty);
        t.Ok(assembler.TryAccept(MakeSegment(7, BacnetConstants.ServiceReadProperty, 0, true, new byte[] { 0x01 }),
            out _), "the first segment is accepted");

        var accepted = assembler.TryAccept(
            MakeSegment(7, BacnetConstants.ServiceReadProperty, 2, false, new byte[] { 0x02 }), out var step);
        t.Ok(!accepted, "a sequence gap is rejected");
        t.Contains(step.Error!, "out of order", "the error names the sequence problem");

        return Task.CompletedTask;
    }

    private static Task SegmentedAckRejectsOversize(TestContext t)
    {
        var assembler = new BacnetSegmentAssembler(7, BacnetConstants.ServiceReadProperty, maxBytes: 4);
        var accepted = assembler.TryAccept(
            MakeSegment(7, BacnetConstants.ServiceReadProperty, 0, true, new byte[] { 1, 2, 3, 4, 5 }), out var step);

        t.Ok(!accepted, "a segment beyond the reassembly limit is rejected");
        t.Contains(step.Error!, "limit", "the error names the byte limit");

        return Task.CompletedTask;
    }

    private static Task SegmentedAckRejectsWrongInvoke(TestContext t)
    {
        var assembler = new BacnetSegmentAssembler(7, BacnetConstants.ServiceReadProperty);
        var accepted = assembler.TryAccept(
            MakeSegment(8, BacnetConstants.ServiceReadProperty, 0, false, new byte[] { 0x01 }), out var step);

        t.Ok(!accepted, "a segment for another request is rejected");
        t.Contains(step.Error!, "invoke-id", "the error names the invoke-id");

        return Task.CompletedTask;
    }

    private static byte[] MakeSegment(
        byte invokeId, byte service, int sequence, bool moreFollows, ReadOnlySpan<byte> payload)
    {
        var segment = new byte[5 + payload.Length];
        segment[0] = (byte)(BacnetConstants.ApduComplexAck | BacnetConstants.ApduSegmented |
                            (moreFollows ? BacnetConstants.ApduMoreFollows : 0));
        segment[1] = invokeId;
        segment[2] = service;
        segment[3] = (byte)sequence;
        segment[4] = 1; // proposed window size
        payload.CopyTo(segment.AsSpan(5));
        return segment;
    }

    private static Task SubscribeCovFrame(TestContext t)
    {
        // 00 04 05 05           确认请求 / invoke 5 / 服务码 5
        // 09 01                 [0] subscriber process id 1
        // 1C 00000001           [1] analog-input:1
        // 28                    [2] issueConfirmedNotifications = FALSE（值在 LVT，无载荷）
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var apdu = BacnetApdu.BuildSubscribeCov(invokeId: 5, subscriberProcessId: 1, id);

        t.Equal("0004050509011C0000000128", Hex(apdu), "SubscribeCOV frame");

        var confirmed = BacnetApdu.BuildSubscribeCov(
            invokeId: 5, subscriberProcessId: 1, id, issueConfirmedNotifications: true);
        t.Equal("0004050509011C0000000129", Hex(confirmed),
            "issueConfirmedNotifications=TRUE is 0x29 with no payload");

        return Task.CompletedTask;
    }

    private static Task UnsubscribeCovFrame(TestContext t)
    {
        // 00 04 06 05           确认请求 / invoke 6 / 服务码 5
        // 09 01                 [0] subscriber process id 1
        // 1C 00000001           [1] analog-input:1
        // 29                    [2] cancelCOV = TRUE
        var id = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var apdu = BacnetApdu.BuildUnsubscribeCov(invokeId: 6, subscriberProcessId: 1, id);

        t.Equal("0004060509011C0000000129", Hex(apdu), "UnsubscribeCOV frame");

        return Task.CompletedTask;
    }

    private static Task CovNotificationParsesValues(TestContext t)
    {
        // 10 02                 未确认请求 / 服务码 2
        // 09 01                 [0] subscriber process id 1
        // 1C 020003E9           [1] initiating device 1001
        // 1C 00000001           [2] monitored analog-input:1
        // 39 3C                 [3] time remaining 60
        // 4E                    [4] 值列表打开
        // 09 55                 [0] present-value 85
        // 2E 44 422A0000 2F     [2] real 42.5
        // 4F                    [4] 关闭
        var initiating = new BacnetObjectId(BacnetConstants.ObjectTypeDevice, 1001);
        var monitored = new BacnetObjectId(BacnetConstants.ObjectTypeAnalogInput, 1);
        var value = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 42.5), DataType.Float);

        var notification = new BacnetApdu.CovNotification(
            SubscriberProcessId: 1,
            InitiatingDevice: initiating,
            MonitoredObject: monitored,
            TimeRemaining: 60,
            Values: new[] { new BacnetApdu.CovValue(85, -1, value) });

        var apdu = BacnetApdu.BuildUnconfirmedCovNotification(notification);
        t.Equal("100209011C020003E92C00000001393C4E09552E44422A00002F4F", Hex(apdu),
            "UnconfirmedCOVNotification frame");

        t.Ok(BacnetApdu.TryParseUnconfirmedCovNotification(apdu, out var parsed, out var error),
            $"the notification parses ({error})");
        t.Equal((int)1, (int)parsed.SubscriberProcessId, "subscriber process id");
        t.Equal(initiating, parsed.InitiatingDevice, "initiating device");
        t.Equal(monitored, parsed.MonitoredObject, "monitored object");
        t.Equal(60u, parsed.TimeRemaining, "time remaining");
        t.Equal(1, parsed.Values.Count, "one value");
        t.Equal(85, parsed.Values[0].Property, "property present-value");
        t.Equal(-1, parsed.Values[0].ArrayIndex, "no array index");

        var (tag, body, _) = BacnetTags.DecodeTag(parsed.Values[0].ValueWithTag);
        t.Close(42.5, BacnetTags.DecodeValue(tag, body, DataType.Float).AsNumber(), 1e-6, "the value round-trips");

        return Task.CompletedTask;
    }

    private static Task CovNotificationRejectsBadFrames(TestContext t)
    {
        var good = Convert.FromHexString("100209011C020003E92C00000001393C4E09552E44422A00002F4F");

        t.Ok(!BacnetApdu.TryParseUnconfirmedCovNotification(good[..10], out _, out var truncated),
            "a truncated notification is rejected");
        t.Ok(truncated!.Length > 0, "the truncation error is reported");

        var trailing = new byte[good.Length + 1];
        good.CopyTo(trailing, 0);
        t.Ok(!BacnetApdu.TryParseUnconfirmedCovNotification(trailing, out _, out var trailingError),
            "trailing bytes are rejected");
        t.Contains(trailingError!, "trailing", "the error names the trailing bytes");

        // 把值的关闭标签从 [2] 改成 [3] → 解析必须拒绝。
        var wrongClose = (byte[])good.Clone();
        wrongClose[^2] = 0x3F;
        t.Ok(!BacnetApdu.TryParseUnconfirmedCovNotification(wrongClose, out _, out var closeError),
            "a value closed by [3] instead of [2] is rejected");
        t.Contains(closeError!, "[2]", "the error names the expected closing tag");

        return Task.CompletedTask;
    }

    private static Task TagsRoundTrip(TestContext t)
    {
        AssertTag(t, DataValue.Number(DataType.UInt16, 300), DataType.UInt16,
            "22012C", "unsigned 300 is two bytes, minimal");
        AssertTag(t, DataValue.Number(DataType.UInt32, 0), DataType.UInt32,
            "2100", "zero is a single zero byte");
        AssertTag(t, DataValue.Number(DataType.Int32, -2), DataType.Int32,
            "31FE", "signed -2 is one byte 0xFE with its sign bit");
        AssertTag(t, DataValue.Boolean(true), DataType.Bool,
            "11", "true is the tag header itself");
        AssertTag(t, DataValue.Boolean(false), DataType.Bool,
            "10", "false is the tag header itself");
        AssertTag(t, DataValue.Number(DataType.Float, 0.5), DataType.Float,
            "443F000000", "real 0.5");

        // character-string：载荷 = 1 字节字符集 + 正文。4 个字符 → 5 字节载荷，
        // 已超过短格式上限（4），必须用扩展长度：75 05 03 "test"。
        AssertTag(t, DataValue.String("test"), DataType.String,
            "75050374657374", "character string carries its charset byte");

        // 更长的正文同样走扩展长度：12 字节正文 + 1 字节字符集 = 13 = 0x0D 字节载荷。
        AssertTag(t, DataValue.String("123456789012"), DataType.String,
            "750D03313233343536373839303132", "a 13-byte payload uses the extended length form");

        // 3 个字符 → 4 字节载荷，正好落在短格式上限内（LVT=4，没有扩展长度字节）。
        AssertTag(t, DataValue.String("abc"), DataType.String,
            "7403616263", "a 4-byte payload stays in the short form");

        return Task.CompletedTask;
    }

    private static void AssertTag(TestContext t, DataValue value, DataType type, string expected, string what)
    {
        var encoded = BacnetTags.EncodeValue(value, type);
        t.Equal(expected, Hex(encoded), $"{what}: encoding");

        var (tag, body, consumed) = BacnetTags.DecodeTag(encoded);
        t.Equal(encoded.Length, consumed, $"{what}: the tag declares its own length");

        var decoded = BacnetTags.DecodeValue(tag, body, type);
        t.Equal(value.AsNumber(), decoded.AsNumber(), $"{what}: value round-trips");
    }

    private static Task TagsRejectInvalid(TestContext t)
    {
        // bool 点位读回 real：一定是读错了属性，不能硬转成 0/1。
        var real = BacnetTags.EncodeValue(DataValue.Number(DataType.Float, 1), DataType.Float);
        var (tag, body, _) = BacnetTags.DecodeTag(real);
        t.Throws<DriverException>(() => BacnetTags.DecodeValue(tag, body, DataType.Bool),
            "a real value cannot be decoded into bool");

        // 字符串点位读回 unsigned 同理。
        var unsigned = BacnetTags.EncodeValue(DataValue.Number(DataType.UInt16, 7), DataType.UInt16);
        var (utag, ubody, _) = BacnetTags.DecodeTag(unsigned);
        t.Throws<DriverException>(() => BacnetTags.DecodeValue(utag, ubody, DataType.String),
            "an integer value cannot be decoded into a string");

        // 整数装不进声明类型：必须报错，不能截断。
        var big = BacnetTags.EncodeValue(DataValue.Number(DataType.UInt32, 70_000), DataType.UInt32);
        var (btag, bbody, _) = BacnetTags.DecodeTag(big);
        t.Throws<DriverException>(() => BacnetTags.DecodeValue(btag, bbody, DataType.UInt16),
            "70000 does not fit uint16");

        // NaN / Infinity：BACnet 用它们表示无效值，映射成 0 会把「无效」变成「零度」。
        var nan = new byte[] { 0x44, 0x7F, 0xC0, 0x00, 0x00 };
        var (ntag, nbody, _) = BacnetTags.DecodeTag(nan);
        t.Throws<DriverException>(() => BacnetTags.DecodeValue(ntag, nbody, DataType.Float),
            "a NaN real is rejected");

        // 截断的标签：声明 4 字节但只剩 2 字节。
        t.Throws<DriverException>(() => BacnetTags.DecodeTag(new byte[] { 0x44, 0x00, 0x00 }),
            "a truncated tag is rejected");

        // 上下文标签出现在值的位置：说明报文结构不对，不是应用值。
        t.Throws<DriverException>(() => BacnetTags.DecodeTag(new byte[] { 0x2E, 0x00 }),
            "a context tag is not an application value");

        return Task.CompletedTask;
    }

    private static Task NpduVersionMustBeOne(TestContext t)
    {
        // NPDU 版本不是 1：真设备会把报文当坏帧丢掉。解析端也必须拒绝，
        // 否则「长度自洽但内容错位」的坏帧会被当成正常响应。
        var frame = BacnetFrame.Build(BacnetApdu.BuildWhoIs(), broadcast: true).ToArray();
        frame[BacnetConstants.BvllHeaderLength] = 0x00;

        t.Throws<DriverException>(() => BacnetFrame.Payload(frame).ToArray(),
            "NPDU version 0 is rejected");

        // 带路由信息的控制字节同样拒绝：本实现只处理一跳直连。
        var routed = BacnetFrame.Build(BacnetApdu.BuildWhoIs(), broadcast: true).ToArray();
        routed[BacnetConstants.BvllHeaderLength + 1] = 0x20;

        t.Throws<DriverException>(() => BacnetFrame.Payload(routed).ToArray(),
            "a routed NPDU is not silently mis-parsed");

        return Task.CompletedTask;
    }
}
