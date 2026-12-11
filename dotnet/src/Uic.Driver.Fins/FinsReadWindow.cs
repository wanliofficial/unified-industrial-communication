using Uic.Codec.Fins;
using Uic.Driver;

namespace Uic.Driver.Fins;

/// <summary>
/// 一个 0101 读窗口：同区、同 word/bit 模式、地址严格首尾相接的一段连续内存。
///
/// <see cref="StartWord"/>/<see cref="StartBit"/> 是窗口起点的 FINS 地址，
/// <see cref="ItemCount"/> 的单位随模式变化（word 模式是字数、bit 模式是位数），
/// <see cref="OffsetInWindow"/> 同单位，供解码时切出单个点的数据。
/// </summary>
internal sealed record FinsReadWindow(
    byte AreaCode,
    bool IsBit,
    int StartWord,
    int StartBit,
    int ItemCount,
    IReadOnlyList<(PointRef Point, int OffsetInWindow)> Points);

/// <summary>窗口规划的输入：一个已通过类型/地址校验、待读的点，及其占用长度。</summary>
internal readonly record struct FinsReadItem(PointRef Point, FinsAddress Address, int Span);

/// <summary>
/// 把一批待读点规划成尽量少的 0101 请求。
///
/// 合并条件只有一条：下一个点的起点**恰好等于**当前窗口末地址（严格相邻），
/// 且 area code 与 word/bit 模式相同。<c>&gt;=</c> 会把地址空洞也读回来——空洞里
/// 可能是别的设备写过的值，读回来当成本设备的点，质量仍然是 good；
/// 跨区合并则会把两个不同内存区当成同一片连续地址，读到的值整体错位。
///
/// word 与 bit 分开规划：FINS 里它们是不同的 area code，一条 0101 只能选一种模式。
/// </summary>
internal static class FinsReadPlanner
{
    /// <summary>
    /// 规划窗口。<paramref name="items"/> 必须已经过滤掉非法点（地址/类型错误），
    /// 且每个 word 点的 <see cref="FinsReadItem.Span"/> 不超过单请求上限。
    /// </summary>
    public static List<FinsReadWindow> Plan(IReadOnlyList<FinsReadItem> items)
    {
        var windows = new List<FinsReadWindow>();

        var wordItems = items.Where(i => !i.Address.IsBit).ToArray();
        var bitItems = items.Where(i => i.Address.IsBit).ToArray();

        AppendWindows(windows, wordItems, isBit: false, limit: FinsConstants.MaxReadWords);
        AppendWindows(windows, bitItems, isBit: true, limit: FinsConstants.MaxReadBits);

        return windows;
    }

    private static void AppendWindows(
        List<FinsReadWindow> windows, FinsReadItem[] ordered, bool isBit, int limit)
    {
        // 排序键里带点位 Id：同一地址被两个点引用时也要有确定的先后，窗口内容才可复现。
        Array.Sort(ordered, static (a, b) =>
        {
            var byStart = Start(a).CompareTo(Start(b));
            return byStart != 0 ? byStart : string.CompareOrdinal(a.Point.Id, b.Point.Id);
        });

        var i = 0;
        while (i < ordered.Length)
        {
            var areaCode = ordered[i].Address.AreaCode;
            var start = Start(ordered[i]);
            var end = start;
            var members = new List<(PointRef Point, int OffsetInWindow)>();

            var j = i;
            while (j < ordered.Length)
            {
                var item = ordered[j];
                if (item.Address.AreaCode != areaCode) break; // 换区：另起一窗
                if (Start(item) != end) break;                // 空洞或重叠：另起一窗
                if (end + item.Span - start > limit) break;   // 超单请求上限：切窗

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

            var (startWord, startBit) = isBit
                ? (start / 16, start % 16)
                : (start, 0);

            windows.Add(new FinsReadWindow(
                areaCode, isBit, startWord, startBit, end - start, members));

            i = j;
        }
    }

    /// <summary>窗口规划用的绝对坐标：word 模式是字地址，bit 模式是绝对位号（字×16+位）。</summary>
    private static int Start(FinsReadItem item)
        => item.Address.IsBit
            ? item.Address.WordAddress * 16 + item.Address.BitAddress
            : item.Address.WordAddress;
}
