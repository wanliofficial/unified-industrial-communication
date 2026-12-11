using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>
/// UDT 模板缓存 + 结构句柄三级解析。
/// <list type="number">
///   <item><description>缓存匹配：crc 本身就是已知句柄（预定义 STRING 0x0FCE 或已 Put 的句柄）。</description></item>
///   <item><description>实例号直取：符号实例号落在 ushort 范围且正是已缓存句柄。</description></item>
///   <item><description>符号树反查：由 0x55 登记的 CRC→实例号 / 名字→实例号映射找到实例号，再取句柄。</description></item>
/// </list>
/// 三级全失败抛带协议/操作/上下文的 <see cref="DriverException"/>，绝不静默返回 false。
/// </summary>
public sealed class CipStructTemplateCache
{
    private readonly Dictionary<ushort, CipStructTemplate> _byHandle = new();

    public bool TryGet(ushort handle, out CipStructTemplate template)
        => _byHandle.TryGetValue(handle, out template!);

    public void Put(ushort handle, CipStructTemplate template)
    {
        ArgumentNullException.ThrowIfNull(template);
        _byHandle[handle] = template;
    }

    public bool TryResolve(int instanceId, string tagName, ushort crc, out ushort handle)
    {
        handle = 0;

        // ① 缓存匹配：预定义句柄（如内建 STRING 0x0FCE）与任何已缓存句柄直接命中。
        if (_byHandle.ContainsKey(crc))
        {
            handle = crc;
            return true;
        }

        // ② 实例号直取：部分固件把结构实例号直接当句柄回传。
        if (instanceId >= 0 && instanceId <= ushort.MaxValue &&
            _byHandle.ContainsKey((ushort)instanceId))
        {
            handle = (ushort)instanceId;
            return true;
        }

        // ③ 符号树反查：CRC→实例号（或名字→实例号）→缓存句柄。
        var found = CipSymbolRegistry.TryResolveByCrc(crc, out var resolved)
                    || CipSymbolRegistry.TryResolveByName(tagName ?? string.Empty, out resolved);
        if (found && resolved >= 0 && resolved <= ushort.MaxValue &&
            _byHandle.ContainsKey((ushort)resolved))
        {
            handle = (ushort)resolved;
            return true;
        }

        throw DriverException.Address(
            EipConstants.ProtocolName, "template.resolve",
            $"cannot resolve UDT handle for tag '{tagName}' " +
            $"(instance {instanceId}, crc 0x{crc:X4}); load symbols first (online 0x55 or offline .acd)");
    }

    public void Clear()
    {
        _byHandle.Clear();
        CipSymbolRegistry.Clear();
    }
}
