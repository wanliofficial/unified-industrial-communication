using System.Text;
using Uic.Codec.Ads;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// ADS 各命令请求体/响应体的字节口径（多字节小端）。
/// 请求体 = IndexGroup(4)+IndexOffset(4)+Length(4)[+Data]，响应体 = Result(4)+...
/// </summary>
internal static class AdsCommandsTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("ads/read_request_golden", ReadRequestGolden));
        tests.Add(new TestCase("ads/write_request_golden", WriteRequestGolden));
        tests.Add(new TestCase("ads/readwrite_request_golden", ReadWriteRequestGolden));
        tests.Add(new TestCase("ads/read_response_parses_data", ReadResponseParsesData));
        tests.Add(new TestCase("ads/read_response_error_throws", ReadResponseErrorThrows));
        tests.Add(new TestCase("ads/read_state_response_golden", ReadStateResponseGolden));
        tests.Add(new TestCase("ads/device_info_response_golden", DeviceInfoResponseGolden));
    }

    private static Task ReadRequestGolden(TestContext t)
    {
        // IndexGroup=0xF005 → 05 F0 00 00；IndexOffset=0x1000 → 00 10 00 00；Length=4 → 04 00 00 00
        var body = AdsCommands.BuildRead(indexGroup: 0xF005, indexOffset: 0x1000, length: 4);
        t.Equal(12, body.Length, "read body 12B");
        t.Equal((byte)0x05, body[0], "grp b0");
        t.Equal((byte)0xF0, body[1], "grp b1");
        t.Equal((byte)0x00, body[2], "grp b2");
        t.Equal((byte)0x00, body[3], "grp b3");
        t.Equal((byte)0x00, body[4], "off b0");
        t.Equal((byte)0x10, body[5], "off b1");
        t.Equal((byte)0x00, body[6], "off b2");
        t.Equal((byte)0x00, body[7], "off b3");
        t.Equal((byte)0x04, body[8], "len b0");
        t.Equal((byte)0x00, body[11], "len b3");
        return Task.CompletedTask;
    }

    private static Task WriteRequestGolden(TestContext t)
    {
        var body = AdsCommands.BuildWrite(indexGroup: 0xF005, indexOffset: 0x1000, new byte[] { 9, 9, 9 });
        t.Equal(15, body.Length, "write body 12+3");
        t.Equal((byte)0xF0, body[1], "grp b1");
        t.Equal((byte)0x10, body[5], "off b1");
        t.Equal((byte)0x03, body[8], "len=3 b0");
        t.Equal((byte)0x09, body[12], "data b0");
        t.Equal((byte)0x09, body[14], "data b2");
        return Task.CompletedTask;
    }

    private static Task ReadWriteRequestGolden(TestContext t)
    {
        // ReadLength=4, WriteLength=3, WriteData=09 09 09
        var body = AdsCommands.BuildReadWrite(0xF005, 0x1000, readLength: 4, new byte[] { 9, 9, 9 });
        t.Equal(19, body.Length, "readwrite body 16+3");
        t.Equal((byte)0x05, body[0], "grp b0");
        t.Equal((byte)0xF0, body[1], "grp b1");
        t.Equal((byte)0x10, body[5], "off b1");
        t.Equal((byte)0x04, body[8], "readlen b0");
        t.Equal((byte)0x03, body[12], "writelen b0");
        t.Equal((byte)0x09, body[16], "writedata b0");
        return Task.CompletedTask;
    }

    private static Task ReadResponseParsesData(TestContext t)
    {
        // Result=0, Length=4, Data=01 00 00 00
        var resp = new byte[] { 0, 0, 0, 0, 4, 0, 0, 0, 1, 0, 0, 0 };
        var parsed = AdsCommands.ParseRead(resp);
        t.Equal(0u, parsed.Result, "result");
        t.Ok(parsed.Data.AsSpan().SequenceEqual(new byte[] { 1, 0, 0, 0 }), "read data");
        return Task.CompletedTask;
    }

    private static Task ReadResponseErrorThrows(TestContext t)
    {
        // Result=0x710（symbol not found）→ Protocol
        var resp = new byte[] { 0x10, 0x07, 0x00, 0x00, 0, 0, 0, 0 };
        var ex = t.Throws<DriverException>(() => AdsCommands.ParseRead(resp), "0x710 throws");
        t.Equal(ErrorKind.Protocol, ex.Kind, "0x710 protocol");
        return Task.CompletedTask;
    }

    private static Task ReadStateResponseGolden(TestContext t)
    {
        // Result=0, AdsState=5 → 05 00, DeviceState=2 → 02 00
        var resp = new byte[] { 0, 0, 0, 0, 5, 0, 2, 0 };
        var parsed = AdsCommands.ParseReadState(resp);
        t.Equal((ushort)5, parsed.AdsState, "adsstate");
        t.Equal((ushort)2, parsed.DeviceState, "devicestate");
        return Task.CompletedTask;
    }

    private static Task DeviceInfoResponseGolden(TestContext t)
    {
        // Result=0, Major=10, Minor=2, Build=0x1234 → 34 12, Name=16B 定长 "CU1234\0..."
        var name = new byte[16];
        Encoding.ASCII.GetBytes("CU1234").CopyTo(name, 0);
        var resp = new byte[24];
        resp[4] = 10;
        resp[5] = 2;
        resp[6] = 0x34;
        resp[7] = 0x12;
        name.CopyTo(resp, 8);

        var parsed = AdsCommands.ParseDeviceInfo(resp);
        t.Equal((byte)10, parsed.Major, "major");
        t.Equal((byte)2, parsed.Minor, "minor");
        t.Equal((ushort)0x1234, parsed.Build, "build");
        t.Equal("CU1234", parsed.DeviceName, "device name trim null");
        return Task.CompletedTask;
    }
}