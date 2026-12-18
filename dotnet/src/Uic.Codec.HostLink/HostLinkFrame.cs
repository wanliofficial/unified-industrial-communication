using Uic.Driver;

namespace Uic.Codec.HostLink;

/// <summary>
/// 一条 Host Link 帧拆开后的三段：单元号、头代码、正文。
/// 正文不含 FCS 与 <c>*CR</c>。
/// </summary>
public readonly record struct HostLinkEnvelope(string Unit, string HeaderCode, string Text);

/// <summary>
/// Host Link 的 ASCII 外壳（W342-E1-14 §2-2）：
/// <c>@</c> + 单元号(2) + 头代码(2) + 正文 + FCS(2) + <c>*</c> + CR。
///
/// 外壳与负载分开的理由：FA（FINS）与 C-mode 两种负载共用同一套起始符、单元号、
/// 校验和与终止符，只有「头代码 + 正文」不同。把外壳写两遍，迟早会出现
/// 「FCS 算法一样、终止符一个有 CR 一个没有」这种只在现场暴露的分叉。
/// </summary>
public static class HostLinkFrame
{
    private const string Protocol = HostLinkConstants.ProtocolName;

    /// <summary>把正文包成完整帧（含 <c>*CR</c>）。<paramref name="body"/> 必须从 <c>@</c> 开始。</summary>
    public static string Build(string body)
    {
        if (body.Length + 4 > HostLinkConstants.MaxCommandChars)
            throw DriverException.ProtocolError(Protocol, "encode",
                $"Host Link command is {body.Length + 4} characters; the limit is " +
                $"{HostLinkConstants.MaxCommandChars}");

        var fcs = HostLinkFcs.Compute(body);
        return string.Concat(body, HostLinkFcs.Format(fcs),
            HostLinkConstants.Terminator.ToString(), "\r");
    }

    /// <summary>
    /// 校验并拆开一条响应帧。<paramref name="frame"/> 是**不含结尾 CR** 的字符序列。
    ///
    /// 校验项逐条对应一种现场故障：起始符错位（上一次超时的尾巴）、终止符缺失
    /// （半双工串帧）、FCS 不符（线噪）。少任何一项，坏帧都会被当成好数据。
    /// </summary>
    public static HostLinkEnvelope ParseResponse(ReadOnlySpan<char> frame)
    {
        // 最短的合法响应是一条 C-mode 写回执：'@' + 单元号(2) + 头代码(2) + 结束码(2)
        // + FCS(2) + '*' = 10 字符。把下界写成 11 会把每一条写回执都当成残帧。
        if (frame.Length < 10)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"Host Link response is {frame.Length} characters; at least 10 are required");

        if (frame.Length > HostLinkConstants.MaxResponseChars)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"Host Link response is {frame.Length} characters; the limit is " +
                $"{HostLinkConstants.MaxResponseChars}");

        if (frame[0] != HostLinkConstants.StartCode)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"Host Link response must start with '{HostLinkConstants.StartCode}', got '{frame[0]}'");

        if (frame[^1] != HostLinkConstants.Terminator)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"Host Link response must end with '{HostLinkConstants.Terminator}', got '{frame[^1]}'");

        // FCS 覆盖从 '@' 到正文最后一个字符；紧挨 '*' 的两位是校验和本身。
        var body = frame[..^3];
        var fcsText = frame[^3..^1];

        var expected = HostLinkFcs.Parse(fcsText);
        var actual = HostLinkFcs.Compute(body);
        if (expected != actual)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"Host Link FCS mismatch: frame says 0x{expected:X2}, computed 0x{actual:X2}");

        var unit = body[1..3].ToString();
        var headerCode = body[3..5].ToString();
        var text = body[5..].ToString();
        return new HostLinkEnvelope(unit, headerCode, text);
    }
}
