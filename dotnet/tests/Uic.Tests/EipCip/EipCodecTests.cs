using Uic.Codec.EipCip;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// EtherNet/IP 封装层黄金帧：24 字节头与 Register Session 按 §2.1 手算字节，
/// 解析再按同一份字节验证。不写「编码一次、解码一次、两边相等」的自洽断言——
/// 那只能证明实现前后一致，证明不了它和真实 EtherNet/IP 设备说同一种语言。
/// </summary>
internal static class EipCodecTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("eip/encap_header_golden", EncapsulationHeaderGolden));
        tests.Add(new TestCase("eip/register_session_golden", RegisterSessionGolden));
        tests.Add(new TestCase("eip/register_session_parses_handle", RegisterSessionParsesHandle));
        tests.Add(new TestCase("eip/encap_rejects_length_mismatch", EncapRejectsLengthMismatch));
        tests.Add(new TestCase("eip/unregister_session_golden", UnregisterSessionGolden));
    }

    // ---- 黄金帧 ----

    private static Task EncapsulationHeaderGolden(TestContext t)
    {
        // RegisterSession 请求头（senderContext 全 0）：
        //   Command 0x0065 · Length 0x0004 · Handle 0 · Status 0 · Context 0 · Options 0
        var header = EipEncap.BuildHeader(
            EipConstants.CmdRegisterSession, EipConstants.RegisterDataSize,
            sessionHandle: 0, senderContext: 0);

        byte[] expected =
        {
            0x65, 0x00,       // Command = 0x0065
            0x04, 0x00,       // Length  = 0x0004
            0x00, 0x00, 0x00, 0x00, // Session Handle = 0
            0x00, 0x00, 0x00, 0x00, // Status = 0
            0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // Sender Context = 0
            0x00, 0x00, 0x00, 0x00,                          // Options = 0
        };

        t.Equal(expected.Length, header.Length, "header is 24 bytes");
        t.Equal(Hex(expected), Hex(header), "24-byte header bytes match the hand-computed frame");

        return Task.CompletedTask;
    }

    private static Task RegisterSessionGolden(TestContext t)
    {
        // 整帧 28 字节 = 24 头 + 4 数据（协议版本 0x0001 + 选项标志 0x0000）。
        var frame = EipSession.BuildRegisterRequest();

        byte[] expected =
        {
            0x65, 0x00,       // Command = RegisterSession
            0x04, 0x00,       // Length = 4
            0x00, 0x00, 0x00, 0x00, // Session Handle = 0
            0x00, 0x00, 0x00, 0x00, // Status = 0
            0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // Sender Context = 0
            0x00, 0x00, 0x00, 0x00, // Options = 0
            0x01, 0x00,       // Protocol Version = 1
            0x00, 0x00,       // Options Flags = 0
        };

        t.Equal(28, frame.Length, "RegisterSession request is 28 bytes");
        t.Equal(Hex(expected), Hex(frame), "RegisterSession request frame matches the hand-computed bytes");

        return Task.CompletedTask;
    }

    private static Task UnregisterSessionGolden(TestContext t)
    {
        // UnRegister 无数据：24 头 + 0 数据，带要交还的句柄 0x0000ABCD。
        var frame = EipSession.BuildUnregisterRequest(0x0000ABCD);

        byte[] expected =
        {
            0x66, 0x00,       // Command = UnRegisterSession (0x0066)
            0x00, 0x00,       // Length = 0
            0xCD, 0xAB, 0x00, 0x00, // Session Handle = 0x0000ABCD (little-endian)
            0x00, 0x00, 0x00, 0x00, // Status = 0
            0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // Sender Context = 0
            0x00, 0x00, 0x00, 0x00, // Options = 0
        };

        t.Equal(24, frame.Length, "UnRegisterSession request is 24 bytes (no data)");
        t.Equal(Hex(expected), Hex(frame), "UnRegisterSession frame carries the handle and no data");

        return Task.CompletedTask;
    }

    // ---- 解析 ----

    private static Task RegisterSessionParsesHandle(TestContext t)
    {
        // 一条 RegisterSession 响应：handle 0x12345678、协议版本 1、选项 0。
        var response = EipEncap.BuildFrame(
            EipConstants.CmdRegisterSession, sessionHandle: 0x12345678, senderContext: 0,
            data: new byte[] { 0x01, 0x00, 0x00, 0x00 });

        var reply = EipSession.ParseRegisterResponse(response);
        t.Equal(0x12345678u, reply.SessionHandle, "session handle is read back from the header");
        t.Equal((ushort)1, reply.ProtocolVersion, "protocol version is read from the data");
        t.Equal((ushort)0, reply.OptionsFlags, "options flags are read from the data");

        return Task.CompletedTask;
    }

    private static Task EncapRejectsLengthMismatch(TestContext t)
    {
        // Length 声明 4 字节数据，实际只跟了 2 字节：当场拒绝，不让连接错位。
        var bad = EipEncap.BuildHeader(
            EipConstants.CmdRegisterSession, length: 4, sessionHandle: 0, senderContext: 0);
        var frame = new byte[EipConstants.HeaderSize + 2];
        bad.CopyTo(frame, 0);
        frame[24] = 0x01;
        frame[25] = 0x00;

        var ex = t.Throws<DriverException>(
            () => EipEncap.ParseHeader(frame),
            "a header whose Length disagrees with the actual payload is rejected");
        t.Equal(ErrorKind.Protocol, ex.Kind, "length mismatch is a protocol error");

        return Task.CompletedTask;
    }

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}