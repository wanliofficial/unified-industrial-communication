using System.Text;
using Uic.Codec.Ads;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// 符号访问三索引组（0xF003/0xF005/0xF006）的请求体黄金帧，以及 ADS 返回码到 ErrorKind 的映射。
/// </summary>
internal static class AdsSymbolAddressTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("ads/symhandle_byname_request_golden", SymHandleByNameRequestGolden));
        tests.Add(new TestCase("ads/symval_byhandle_request_golden", SymValByHandleRequestGolden));
        tests.Add(new TestCase("ads/release_handle_request_golden", ReleaseHandleRequestGolden));
        tests.Add(new TestCase("ads/symhandle_response_parses_handle", SymHandleResponseParsesHandle));
        tests.Add(new TestCase("ads/error_code_maps_kind", ErrorCodeMapsKind));
        tests.Add(new TestCase("ads/symbol_version_invalid_is_rebuildable", SymbolVersionInvalidIsRebuildable));
    }

    private static Task SymHandleByNameRequestGolden(TestContext t)
    {
        // GET_SYMHANDLE_BYNAME(0xF003) 是 ReadWrite：写 "MAIN.Temp"+NUL，读 4 字节句柄。
        var body = AdsSymbolAddress.BuildGetHandleByName("MAIN.Temp");
        t.Equal((byte)0x03, body[0], "grp b0");
        t.Equal((byte)0xF0, body[1], "grp b1");
        t.Equal((byte)0x00, body[4], "offset b0");
        t.Equal((byte)0x04, body[8], "read length 4");
        t.Equal((byte)0x0A, body[12], "write length 10 (9 chars + NUL)");
        t.Equal((byte)0x00, body[^1], "name NUL terminated");
        var name = Encoding.UTF8.GetString(body, 16, body.Length - 16 - 1);
        t.Equal("MAIN.Temp", name, "name bytes present");
        return Task.CompletedTask;
    }

    private static Task SymValByHandleRequestGolden(TestContext t)
    {
        // SYMVAL_BYHANDLE(0xF005)：IndexOffset=句柄 0x1000
        var body = AdsSymbolAddress.BuildReadByHandle(handle: 0x1000, length: 4);
        t.Equal((byte)0x05, body[0], "grp b0");
        t.Equal((byte)0xF0, body[1], "grp b1");
        t.Equal((byte)0x00, body[4], "handle b0");
        t.Equal((byte)0x10, body[5], "handle b1");
        t.Equal((byte)0x00, body[6], "handle b2");
        t.Equal((byte)0x00, body[7], "handle b3");
        t.Equal((byte)0x04, body[8], "read length 4");
        return Task.CompletedTask;
    }

    private static Task ReleaseHandleRequestGolden(TestContext t)
    {
        // RELEASE_SYMHANDLE(0xF006)：写 4B 句柄，IndexOffset=0
        var body = AdsSymbolAddress.BuildReleaseHandle(0x1000);
        t.Equal((byte)0x06, body[0], "grp b0");
        t.Equal((byte)0xF0, body[1], "grp b1");
        t.Equal((byte)0x00, body[4], "offset b0");
        t.Equal((byte)0x04, body[8], "write length 4");
        t.Equal((byte)0x00, body[12], "handle data b0");
        t.Equal((byte)0x10, body[13], "handle data b1");
        return Task.CompletedTask;
    }

    private static Task SymHandleResponseParsesHandle(TestContext t)
    {
        // ReadWrite 响应：Result(4)=0, Length(4)=4, Handle=0x1000 → 00 10 00 00
        var resp = new byte[] { 0, 0, 0, 0, 4, 0, 0, 0, 0x00, 0x10, 0x00, 0x00 };
        t.Equal(0x1000u, AdsSymbolAddress.ParseHandleResponse(resp), "handle");
        return Task.CompletedTask;
    }

    private static Task ErrorCodeMapsKind(TestContext t)
    {
        t.Equal(ErrorKind.Connection, AdsErrorCode.KindOf(0x6), "port not found → connection");
        t.Equal(ErrorKind.Connection, AdsErrorCode.KindOf(0x7), "route not found → connection");
        t.Equal(ErrorKind.Connection, AdsErrorCode.KindOf(0x712), "invalid state → connection");
        t.Equal(ErrorKind.Protocol, AdsErrorCode.KindOf(0x710), "symbol not found → protocol");
        t.Equal(ErrorKind.Protocol, AdsErrorCode.KindOf(0x702), "invalid group → protocol");
        return Task.CompletedTask;
    }

    private static Task SymbolVersionInvalidIsRebuildable(TestContext t)
    {
        t.Ok(AdsErrorCode.IsSymbolVersionInvalid(0x711), "0x711 rebuildable");
        t.Ok(!AdsErrorCode.IsSymbolVersionInvalid(0x710), "0x710 not rebuildable");
        return Task.CompletedTask;
    }
}