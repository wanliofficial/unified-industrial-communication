using Uic.Driver;

namespace Uic.Driver.HostLink;

/// <summary>一个待读点的协议地址。C-mode 不用 <see cref="AreaCode"/>（它靠区名查命令）。</summary>
internal readonly record struct HlAddress(string AreaName, byte AreaCode, int Word, int Bit, bool IsBit);

/// <summary>窗口规划的输入：一个已通过类型/地址校验、待读的点，及其占用的字数（位访问恒为 1）。</summary>
internal readonly record struct HlReadItem(PointRef Point, HlAddress Address, int Span);

/// <summary>
/// 一个读窗口：同区、同 word/bit 模式、地址严格首尾相接的一段连续内存。
/// <see cref="ItemCount"/> 的单位随模式变化：word 模式是字数，bit 模式恒为 1。
/// </summary>
internal sealed record HlReadWindow(
    string AreaName,
    byte AreaCode,
    bool IsBit,
    int StartWord,
    int StartBit,
    int ItemCount,
    IReadOnlyList<(PointRef Point, int Offset)> Points);

/// <summary>
/// 把一批待读点规划成尽量少的请求。
///
/// 合并条件只有一条：下一个点的起点**恰好等于**当前窗口末地址（严格相邻），
/// 且区名相同。<c>&gt;=</c> 会把地址空洞也读回来——空洞里可能是别的设备写过的值，
/// 读回来当成本设备的点，质量仍然是 good；跨区合并则会把两个不同内存区当成同一片
/// 连续地址，读到的值整体错位。
///
/// 位点不做合并：FINS 位读的地址单位是「字.位」，合并需要跨字换算绝对位号；
/// 位点在现场是少数，一次一位虽然多几帧，但地址换算错一次就是整片点位错位。
/// 这个取舍是刻意的，不是遗漏。
/// </summary>
internal static class HostLinkReadPlanner
{
    public static List<HlReadWindow> Plan(IReadOnlyList<HlReadItem> items, int wordLimit)
    {
        var windows = new List<HlReadWindow>();

        var wordItems = items.Where(i => !i.Address.IsBit).ToArray();
        var bitItems = items.Where(i => i.Address.IsBit).ToArray();

        AppendWordWindows(windows, wordItems, wordLimit);

        foreach (var bit in bitItems)
        {
            windows.Add(new HlReadWindow(
                bit.Address.AreaName, bit.Address.AreaCode, IsBit: true,
                bit.Address.Word, bit.Address.Bit, ItemCount: 1,
                new[] { (bit.Point, 0) }));
        }

        return windows;
    }

    private static void AppendWordWindows(List<HlReadWindow> windows, HlReadItem[] ordered, int limit)
    {
        // 排序键里带点位 Id：同一地址被两个点引用时也要有确定的先后，窗口内容才可复现。
        Array.Sort(ordered, static (a, b) =>
        {
            var byArea = string.CompareOrdinal(a.Address.AreaName, b.Address.AreaName);
            if (byArea != 0) return byArea;

            var byStart = a.Address.Word.CompareTo(b.Address.Word);
            return byStart != 0 ? byStart : string.CompareOrdinal(a.Point.Id, b.Point.Id);
        });

        var i = 0;
        while (i < ordered.Length)
        {
            var areaName = ordered[i].Address.AreaName;
            var areaCode = ordered[i].Address.AreaCode;
            var start = ordered[i].Address.Word;
            var end = start;
            var members = new List<(PointRef Point, int Offset)>();

            var j = i;
            while (j < ordered.Length)
            {
                var item = ordered[j];
                if (!string.Equals(item.Address.AreaName, areaName, StringComparison.Ordinal)) break;
                if (item.Address.Word != end) break;          // 空洞或重叠：另起一窗
                if (end + item.Span - start > limit) break;    // 超单请求上限：切窗

                members.Add((item.Point, end - start));
                end += item.Span;
                j++;
            }

            // 单个点就超过上限时上面的循环一个都收不进来。调用方已用 WordCount 拒绝这种点，
            // 这里仍强制收一个，避免「空窗 + 不前进」变成死循环。
            if (members.Count == 0)
            {
                members.Add((ordered[i].Point, 0));
                end = start + Math.Max(1, ordered[i].Span);
                j = i + 1;
            }

            windows.Add(new HlReadWindow(
                areaName, areaCode, IsBit: false, start, 0, end - start, members));

            i = j;
        }
    }
}
