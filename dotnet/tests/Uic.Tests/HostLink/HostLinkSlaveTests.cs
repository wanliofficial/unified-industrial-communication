using Uic.Codec.Fins;
using Uic.Codec.HostLink;
using Uic.Driver;
using Uic.Sim.HostLink;

namespace Uic.Tests;

/// <summary>
/// <see cref="HostLinkSlaveHandler"/> 的纯函数口径：给定请求行与内存模型返回响应行。
///
/// 从站解析与主站组帧刻意分开实现。若从站复用主站的「解码器」去反解请求，
/// 同一处布局错误会在两端同时出现并互相抵消，回环测试就永远抓不到它。
/// </summary>
internal static class HostLinkSlaveTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("hostlink/slave_fa_reads_words", FaReadsWords));
        tests.Add(new TestCase("hostlink/slave_fa_reads_and_writes_bits", FaReadsAndWritesBits));
        tests.Add(new TestCase("hostlink/slave_fa_writes_words", FaWritesWords));
        tests.Add(new TestCase("hostlink/slave_cmode_reads_and_writes", CModeReadsAndWrites));
        tests.Add(new TestCase("hostlink/slave_is_silent_on_bad_fcs_or_wrong_unit", SilentOnBadFrame));
    }

    private static Task FaReadsWords(TestContext t)
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.Seed("DM", 100, 0x1234);

        var fins = FinsMessage.BuildDirectMemoryAreaRead(
            sid: 1, FinsAddress.From(AddressText.Parse("DM:100")), count: 1);
        var response = HostLinkSlaveHandler.Handle(model, Trim(HostLinkFins.BuildRequest(0, 0, fins)));
        t.Ok(response is not null, "the slave answers a valid FA read");

        var finsResponse = HostLinkFins.ParseResponseText(
            HostLinkFrame.ParseResponse(Trim(response!)).Text);
        var parsed = FinsMessage.ParseDirectResponse(finsResponse, 1, 0x01, 0x01, 2);
        t.Equal((ushort)0, parsed.EndCode, "normal end code");
        t.Equal("1234", Convert.ToHexString(parsed.Data), "DM:100 is returned");
        return Task.CompletedTask;
    }

    private static Task FaReadsAndWritesBits(TestContext t)
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.SeedBit("CIO", 10, 3, value: true);

        var address = FinsAddress.From(AddressText.Parse("CIO:10.3"));
        var readRequest = FinsMessage.BuildDirectMemoryAreaRead(1, address, count: 1);
        var readResponse = HostLinkSlaveHandler.Handle(model, Trim(HostLinkFins.BuildRequest(0, 0, readRequest)));
        var readFins = HostLinkFins.ParseResponseText(HostLinkFrame.ParseResponse(Trim(readResponse!)).Text);
        var read = FinsMessage.ParseDirectResponse(readFins, 1, 0x01, 0x01, 1);
        t.Equal("01", Convert.ToHexString(read.Data), "bit 3 is ON");

        var writeRequest = FinsMessage.BuildDirectMemoryAreaWrite(2, address, count: 1, new byte[] { 0x00 });
        var writeResponse = HostLinkSlaveHandler.Handle(model, Trim(HostLinkFins.BuildRequest(0, 0, writeRequest)));
        t.Ok(writeResponse is not null, "the slave answers a valid FA bit write");
        t.Ok(!model.BitAt("CIO", 10, 3), "bit 3 is now OFF");

        return Task.CompletedTask;
    }

    private static Task FaWritesWords(TestContext t)
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        var request = FinsMessage.BuildDirectMemoryAreaWrite(
            sid: 1, FinsAddress.From(AddressText.Parse("DM:100")), count: 2,
            data: new byte[] { 0x12, 0x34, 0xAB, 0xCD });

        var response = HostLinkSlaveHandler.Handle(model, Trim(HostLinkFins.BuildRequest(0, 0, request)));
        t.Ok(response is not null, "the slave answers a valid FA write");

        t.Equal((ushort)0x1234, model.WordAt("DM", 100), "first word stored");
        t.Equal((ushort)0xABCD, model.WordAt("DM", 101), "second word stored");
        return Task.CompletedTask;
    }

    private static Task CModeReadsAndWrites(TestContext t)
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        var dm = HostLinkCMode.ResolveArea("DM");
        model.Seed("DM", 100, 0x1234);
        model.Seed("DM", 101, 0x5678);

        var readResponse = HostLinkSlaveHandler.Handle(model, Trim(HostLinkCMode.BuildRead(0, dm, 100, 2)));
        var read = HostLinkCMode.ParseResponse(
            HostLinkFrame.ParseResponse(Trim(readResponse!)), 0, dm.ReadCode, 2);
        t.Equal((ushort)0x1234, read.Words[0], "RD word 0");
        t.Equal((ushort)0x5678, read.Words[1], "RD word 1");

        var writeResponse = HostLinkSlaveHandler.Handle(
            model, Trim(HostLinkCMode.BuildWrite(0, dm, 200, new ushort[] { 0xBEEF })));
        var write = HostLinkCMode.ParseResponse(
            HostLinkFrame.ParseResponse(Trim(writeResponse!)), 0, dm.WriteCode, 0);
        t.Equal((ushort)0, write.EndCode, "write accepted");
        t.Equal((ushort)0xBEEF, model.WordAt("DM", 200), "WD stored the word");

        return Task.CompletedTask;
    }

    private static Task SilentOnBadFrame(TestContext t)
    {
        var model = new HostLinkSlaveModel { Unit = 0 };

        var badFcs = HostLinkCMode.BuildRead(0, HostLinkCMode.ResolveArea("DM"), 0, 1);
        var corrupted = badFcs[..^4] + (badFcs[^4] == '0' ? '1' : '0') + badFcs[^3..];
        t.Ok(HostLinkSlaveHandler.Handle(model, Trim(corrupted)) is null, "a bad FCS is dropped, not answered");

        var wrongUnit = HostLinkCMode.BuildRead(5, HostLinkCMode.ResolveArea("DM"), 0, 1);
        t.Ok(HostLinkSlaveHandler.Handle(model, Trim(wrongUnit)) is null, "a frame for another unit is ignored");
        return Task.CompletedTask;
    }

    private static string Trim(string frame) => frame.TrimEnd('\r');
}
