using Uic.Domain;

namespace Uic.Config;

/// <summary>
/// 开箱即用的示例配置。
///
/// 它的用途不是「演示玩具」，而是提供一套可在无硬件环境完整跑通
/// 采集 → 缓存 → 北向 → 落盘的闭环，便于 CI 与新同事上手。
/// </summary>
public static class DemoConfig
{
    /// <summary>
    /// <paramref name="enableLocalModbus"/> 为 true 时启用指向本机 15020 的 Modbus 设备，
    /// <paramref name="enableLocalS7"/> 为 true 时启用指向本机 15102 的 S7 设备，
    /// <paramref name="enableLocalBacnet"/> 为 true 时启用指向本机 47810/UDP 的 BACnet/IP 设备，
    /// <paramref name="enableLocalMc"/> 为 true 时启用指向本机 15000 的 MC 3E 设备，
    /// <param name="enableLocalFins"/> 为 true 时启用指向本机 9601 的 FINS 设备（TCP 与 UDP 各一条），
    /// <paramref name="enableLocalAds"/> 为 true 时启用指向本机 48898 的 ADS/AMS 设备，
    /// <paramref name="enableLocalIec104"/> 为 true 时启用指向本机 2404 的 IEC 60870-5-104 设备，
    /// 供 <c>uic sim</c> 使用：模拟从站与采集主站跑在同一个进程里，开箱即可看到完整闭环。
    /// </summary>
    public static ConfigDocument Build(
        bool enableLocalModbus = false,
        int modbusPort = 15020,
        bool enableLocalS7 = false,
        int s7Port = 15102,
        bool enableLocalBacnet = false,
        int bacnetPort = 47810,
        bool enableLocalMc = false,
        int mcPort = 15000,
        bool enableLocalFins = false,
        int finsPort = 9601,
        bool enableLocalAds = false,
        int adsPort = 48898,
        bool enableLocalIec104 = false,
        int iec104Port = 2404) => new()
    {
        SchemaVersion = 1,
        Site = "demo-site",
        Description = "开箱即用的示例配置：一台虚拟设备 + 本机 Modbus TCP / S7 / BACnet / MC 3E / FINS / ADS / IEC 104 设备",
        Channels = new List<Channel>
        {
            new()
            {
                Id = "virtual-bus",
                Name = "虚拟总线",
                Protocol = "virtual",
                Transport = "none",
            },
            new()
            {
                Id = "modbus-tcp-1",
                Name = "本机 Modbus TCP",
                Protocol = "modbus-tcp",
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = modbusPort,
                Timeout = TimeSpan.FromSeconds(2),
                ConnectTimeout = TimeSpan.FromSeconds(2),
                MaxConcurrency = 2,
            },
            new()
            {
                Id = "s7-tcp-1",
                Name = "本机 S7 PLC",
                Protocol = "s7",
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = s7Port,
                Timeout = TimeSpan.FromSeconds(2),
                ConnectTimeout = TimeSpan.FromSeconds(2),
                MaxConcurrency = 1,
            },
            new()
            {
                Id = "bacnet-udp-1",
                Name = "本机 BACnet/IP",
                Protocol = "bacnet",
                Transport = "udp",
                Host = "127.0.0.1",
                Port = bacnetPort,
                Timeout = TimeSpan.FromSeconds(2),
                // BACnet/IP 没有「连接」：每条报文一个数据报，所以连接超时只用于
                // 「首条报文发出前」的保底，取与响应超时相同的量级即可。
                ConnectTimeout = TimeSpan.FromSeconds(2),
                MaxConcurrency = 1,
            },
            new()
            {
                Id = "mc-tcp-1",
                Name = "本机 MC 3E",
                Protocol = "mitsubishi-mc-3e",
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = mcPort,
                Timeout = TimeSpan.FromSeconds(2),
                ConnectTimeout = TimeSpan.FromSeconds(2),
                MaxConcurrency = 1,
            },
            new()
            {
                Id = "fins-tcp-1",
                Name = "本机 FINS/TCP",
                // 同一个 fins 协议由 transport 决定外层封装：TCP 多一层 16 字节头 + 节点握手。
                Protocol = "fins",
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = finsPort,
                Timeout = TimeSpan.FromSeconds(2),
                ConnectTimeout = TimeSpan.FromSeconds(2),
                MaxConcurrency = 1,
            },
            new()
            {
                Id = "fins-udp-1",
                Name = "本机 FINS/UDP",
                Protocol = "fins",
                Transport = "udp",
                Host = "127.0.0.1",
                Port = finsPort,
                Timeout = TimeSpan.FromSeconds(2),
                // UDP 没有连接：连接超时只用于首条报文前的保底，取与响应超时同量级即可。
                ConnectTimeout = TimeSpan.FromSeconds(2),
                MaxConcurrency = 1,
            },
            new()
            {
                Id = "ads-tcp-1",
                Name = "本机 ADS/AMS",
                // ADS 走 AMS over TCP：外层 6 字节（reserved + length）+ 32 字节 AMS 头。
                Protocol = "ads",
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = adsPort,
                Timeout = TimeSpan.FromSeconds(2),
                ConnectTimeout = TimeSpan.FromSeconds(2),
                MaxConcurrency = 1,
            },
            new()
            {
                Id = "iec104-tcp-1",
                Name = "本机 IEC 60870-5-104",
                // IEC 104 的 APDU 直接承载于 TCP（0x68+长度自定界），没有 TPKT/COTP。
                Protocol = "iec104",
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = iec104Port,
                Timeout = TimeSpan.FromSeconds(2),
                ConnectTimeout = TimeSpan.FromSeconds(2),
                MaxConcurrency = 1,
            },
        },
        Devices = new List<Device>
        {
            new()
            {
                Id = "virtual-1",
                Name = "虚拟设备 1",
                ChannelId = "virtual-bus",
                Enabled = true,
                Interval = TimeSpan.FromSeconds(1),
                UnitId = 1,
                Labels = new Dictionary<string, string>(StringComparer.Ordinal)
                {
                    ["mode"] = "sine",
                    ["periodSeconds"] = "30",
                    ["amplitude"] = "100",
                    ["baseline"] = "50",
                },
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "temperature",
                        Name = "温度",
                        AddressName = "holding:0",
                        DataType = DataType.Double,
                        Unit = "°C",
                        Scale = 1,
                        Deadband = 0.05,
                    },                    new()
                    {
                        Id = "pressure",
                        Name = "压力",
                        AddressName = "holding:4",
                        DataType = DataType.Double,
                        Unit = "kPa",
                        Scale = 1,
                        Deadband = 0.1,
                    },
                    new()
                    {
                        Id = "running",
                        Name = "运行状态",
                        AddressName = "coil:0",
                        DataType = DataType.Bool,
                    },
                    new()
                    {
                        Id = "counter",
                        Name = "累计计数",
                        AddressName = "holding:8",
                        DataType = DataType.UInt32,
                        Unit = "pcs",
                    },
                },
            },
            new()
            {
                Id = "modbus-1",
                Name = "本机 Modbus 从站",
                ChannelId = "modbus-tcp-1",
                Enabled = enableLocalModbus,
                Interval = TimeSpan.FromMilliseconds(500),
                UnitId = 1,
                ByteOrder = DataFormat.ABCD,
                Timeout = TimeSpan.FromSeconds(2),
                FailureThreshold = 3,
                RecoverInterval = TimeSpan.FromSeconds(10),
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "holding-0",
                        Name = "保持寄存器 0",
                        AddressName = "holding:0",
                        DataType = DataType.UInt16,
                    },
                    new()
                    {
                        Id = "flow",
                        Name = "流量",
                        AddressName = "holding:10",
                        DataType = DataType.Float,
                        Unit = "m³/h",
                        Scale = 0.1,
                        Deadband = 0.01,
                    },
                    new()
                    {
                        Id = "alarm",
                        Name = "报警位",
                        AddressName = "coil:3",
                        DataType = DataType.Bool,
                    },
                },
            },
            new()
            {
                Id = "s7-1",
                Name = "本机 S7 从站",
                ChannelId = "s7-tcp-1",
                Enabled = enableLocalS7,
                Interval = TimeSpan.FromMilliseconds(500),
                UnitId = 1,
                ByteOrder = DataFormat.ABCD,
                Timeout = TimeSpan.FromSeconds(2),
                FailureThreshold = 3,
                RecoverInterval = TimeSpan.FromSeconds(10),
                // 机架/槽位是会话参数，不是点位参数：S7-1200/1500 用 0/1，
                // S7-300 常见 0/2。内置从站不校验，填默认值即可连通。
                Labels = new Dictionary<string, string>(StringComparer.Ordinal)
                {
                    ["rack"] = "0",
                    ["slot"] = "1",
                },
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "temperature",
                        Name = "温度",
                        // S7 的 offset 是**字节**偏移，不是寄存器序号。
                        AddressName = "db1:0",
                        DataType = DataType.Double,
                        Unit = "°C",
                        Deadband = 0.05,
                    },
                    new()
                    {
                        Id = "pressure",
                        Name = "压力",
                        AddressName = "db1:8",
                        DataType = DataType.Double,
                        Unit = "kPa",
                        Deadband = 0.1,
                    },
                    new()
                    {
                        Id = "counter",
                        Name = "累计计数",
                        AddressName = "db1:16",
                        DataType = DataType.UInt32,
                        Unit = "pcs",
                    },
                    new()
                    {
                        Id = "running",
                        Name = "运行状态",
                        // 位地址：M0.0。bool 点位必须带 bit，否则驱动会拒绝。
                        AddressName = "m:0.0",
                        DataType = DataType.Bool,
                    },
                },
            },
            new()
            {
                Id = "bacnet-1",
                Name = "本机 BACnet/IP 从站",
                ChannelId = "bacnet-udp-1",
                Enabled = enableLocalBacnet,
                Interval = TimeSpan.FromMilliseconds(500),
                UnitId = 1,
                Timeout = TimeSpan.FromSeconds(2),
                FailureThreshold = 3,
                RecoverInterval = TimeSpan.FromSeconds(10),
                // deviceInstance 让探活核对 I-Am 里的实例号：同网段常有多台 BACnet 设备，
                // 不核对的话「收到任何一台的 I-Am」都会被当成探活成功。
                Labels = new Dictionary<string, string>(StringComparer.Ordinal)
                {
                    ["deviceInstance"] = "1001",
                },
                Points = new List<Point>
                {
                    // BACnet 的点位是「对象类型 + 实例 + 属性」：
                    // objectType 0 = analog-input，85 = present-value。
                    new()
                    {
                        Id = "temperature",
                        Name = "温度",
                        AddressName = "object:0:1:85",
                        DataType = DataType.Float,
                        Unit = "°C",
                        Deadband = 0.05,
                    },
                    new()
                    {
                        Id = "pressure",
                        Name = "压力",
                        AddressName = "object:0:2:85",
                        DataType = DataType.Float,
                        Unit = "kPa",
                        Deadband = 0.1,
                    },
                    new()
                    {
                        Id = "counter",
                        Name = "累计计数",
                        AddressName = "object:0:3:85",
                        DataType = DataType.UInt32,
                        Unit = "pcs",
                    },
                    new()
                    {
                        Id = "running",
                        Name = "运行状态",
                        // 3 = binary-input：布尔值在 BACnet 里是「值就在标签头里」的应用标签，
                        // 没有载荷字节，与寄存器线圈是完全不同的编码。
                        AddressName = "object:3:1:85",
                        DataType = DataType.Bool,
                    },
                },
            },
            new()
            {
                Id = "mc-1",
                Name = "本机 MC 3E",
                ChannelId = "mc-tcp-1",
                Enabled = enableLocalMc,
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "mc-temp",
                        Name = "温度",
                        // D 是字软元件：32 位值跨 D0/D1，三菱默认低字在前（cdab），
                        // 由驱动先把每字字节对调、再按 cdab 还原。
                        AddressName = "D:0",
                        DataType = DataType.Float,
                        ByteOrder = DataFormat.CDAB,
                        Unit = "°C",
                    },
                    new()
                    {
                        Id = "mc-pressure",
                        Name = "压力",
                        AddressName = "D:2",
                        DataType = DataType.Float,
                        ByteOrder = DataFormat.CDAB,
                    },
                    new()
                    {
                        Id = "mc-counter",
                        Name = "计数",
                        // 32 位计数用 cdab 低字在前，与从站写入顺序一致。
                        AddressName = "D:4",
                        DataType = DataType.UInt32,
                        ByteOrder = DataFormat.CDAB,
                    },
                    new()
                    {
                        Id = "mc-running",
                        Name = "运行状态",
                        // M 是位软元件：布尔值必须落在位上，所以带 .bit 后缀。
                        AddressName = "M:0",
                        DataType = DataType.Bool,
                    },
                },
            },
            new()
            {
                Id = "fins-1",
                Name = "本机 FINS/TCP 从站",
                ChannelId = "fins-tcp-1",
                Enabled = enableLocalFins,
                Interval = TimeSpan.FromMilliseconds(500),
                UnitId = 1,
                Timeout = TimeSpan.FromSeconds(2),
                FailureThreshold = 3,
                RecoverInterval = TimeSpan.FromSeconds(10),
                // targetNode 是 PLC 的 FINS 节点（DA1），必填；TCP 上 sourceNode=0 表示请
                // 服务端分配本机节点，握手的返回值才是后续 SA1。
                Labels = new Dictionary<string, string>(StringComparer.Ordinal)
                {
                    ["targetNode"] = "1",
                    ["sourceNode"] = "0",
                },
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "fins-dm100",
                        Name = "温度（0.1 °C）",
                        // DM 是字区：非 bool 点位走字读写，占 1 个寄存器。
                        AddressName = "DM:100",
                        DataType = DataType.UInt16,
                        Unit = "0.1°C",
                    },
                    new()
                    {
                        Id = "fins-cio0",
                        Name = "运行状态",
                        // 位地址必须写成 area:word.bit；word 区上的 bool 不带 .bit 会被驱动拒绝。
                        AddressName = "CIO:0.0",
                        DataType = DataType.Bool,
                    },
                    new()
                    {
                        Id = "fins-dm200",
                        Name = "双字数组",
                        // Count>1 表示数组：UInt16 × 2 占 DM:200..DM:201，只发一帧。
                        AddressName = "DM:200",
                        DataType = DataType.UInt16,
                        Count = 2,
                    },
                },
            },
            new()
            {
                Id = "fins-2",
                Name = "本机 FINS/UDP 从站",
                ChannelId = "fins-udp-1",
                Enabled = enableLocalFins,
                Interval = TimeSpan.FromMilliseconds(500),
                UnitId = 1,
                Timeout = TimeSpan.FromSeconds(2),
                FailureThreshold = 3,
                RecoverInterval = TimeSpan.FromSeconds(10),
                // UDP 没有握手可以分配节点，sourceNode 必须显式给 1..254，否则帧里的 SA1
                // 会是 0（保留值），现场设备多半直接丢弃。
                Labels = new Dictionary<string, string>(StringComparer.Ordinal)
                {
                    ["targetNode"] = "1",
                    ["sourceNode"] = "2",
                },
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "fins-dm100",
                        Name = "温度（0.1 °C）",
                        AddressName = "DM:100",
                        DataType = DataType.UInt16,
                        Unit = "0.1°C",
                    },
                    new()
                    {
                        Id = "fins-cio0",
                        Name = "运行状态",
                        AddressName = "CIO:0.0",
                        DataType = DataType.Bool,
                    },
                    new()
                    {
                        Id = "fins-dm200",
                        Name = "双字数组",
                        AddressName = "DM:200",
                        DataType = DataType.UInt16,
                        Count = 2,
                    },
                },
            },
            new()
            {
                Id = "ads-1",
                Name = "本机 TwinCAT ADS",
                ChannelId = "ads-tcp-1",
                Enabled = enableLocalAds,
                Interval = TimeSpan.FromMilliseconds(500),
                UnitId = 1,
                Timeout = TimeSpan.FromSeconds(2),
                FailureThreshold = 3,
                RecoverInterval = TimeSpan.FromSeconds(10),
                // AMS 两侧 NetId：目标（PLC）与源（本机）。演示配置两端都指向回环地址，
                // 源端口用 65534 避免落在 TC3 runtime 的 851/852 上。
                Labels = new Dictionary<string, string>(StringComparer.Ordinal)
                {
                    ["targetNetId"] = "127.0.0.1.1.1",
                    ["sourceNetId"] = "127.0.0.1.2.2",
                    ["targetPort"] = "851",
                    ["sourcePort"] = "65534",
                },
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "ads-temp",
                        Name = "温度",
                        // ADS 线上是 PLC 原生小端；值点位用 DCBA（整段反转）交给 ValueCodec。
                        AddressName = "MAIN.Temp",
                        DataType = DataType.Float,
                        ByteOrder = DataFormat.DCBA,
                        Unit = "°C",
                    },
                    new()
                    {
                        Id = "ads-pressure",
                        Name = "压力",
                        AddressName = "MAIN.Pressure",
                        DataType = DataType.Float,
                        ByteOrder = DataFormat.DCBA,
                    },
                    new()
                    {
                        Id = "ads-counter",
                        Name = "计数",
                        AddressName = "MAIN.Counter",
                        DataType = DataType.UInt32,
                        ByteOrder = DataFormat.DCBA,
                    },
                    new()
                    {
                        Id = "ads-running",
                        Name = "运行状态",
                        // BOOL 在 ADS 里按 2 字节对齐存放，解码只看非零。
                        AddressName = "MAIN.Running",
                        DataType = DataType.Bool,
                    },
                },
            },
            new()
            {
                Id = "iec104-1",
                Name = "本机 IEC 104 从站",
                ChannelId = "iec104-tcp-1",
                Enabled = enableLocalIec104,
                Interval = TimeSpan.FromMilliseconds(500),
                UnitId = 1,
                Timeout = TimeSpan.FromSeconds(2),
                FailureThreshold = 3,
                RecoverInterval = TimeSpan.FromSeconds(10),
                // 每点一个 IOA，地址写成 ca:ioa（CA=1）。IEC 104 无位寻址，值字节序为
                // Mode 1（小端在前），驱动侧映射到 DataFormat.DCBA 交给 ValueCodec。
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "iec104-running",
                        Name = "运行状态",
                        // 单点 M_SP_NA_1（type 1），值在 SIQ 的 bit0。
                        AddressName = "1:1",
                        DataType = DataType.Bool,
                    },
                    new()
                    {
                        Id = "iec104-temp",
                        Name = "温度",
                        // 短浮点 M_ME_NC_1（type 13），float32 小端 + QDS。
                        AddressName = "1:2",
                        DataType = DataType.Float,
                        ByteOrder = DataFormat.DCBA,
                        Unit = "°C",
                    },
                    new()
                    {
                        Id = "iec104-counter",
                        Name = "计数",
                        // 同样承载在 type 13 的 4 字节体里，按 UInt32 解出原始计数。
                        AddressName = "1:3",
                        DataType = DataType.UInt32,
                        ByteOrder = DataFormat.DCBA,
                    },
                    new()
                    {
                        Id = "iec104-pressure",
                        Name = "压力",
                        AddressName = "1:4",
                        DataType = DataType.Float,
                        ByteOrder = DataFormat.DCBA,
                    },
                },
            },
        },
        Northbound = new NorthboundOptions
        {
            Rest = new RestOptions
            {
                Enabled = true,
                Listen = "0.0.0.0:8080",
            },
            Mqtt = new MqttOptions
            {
                Enabled = false,
                Host = "127.0.0.1",
                Port = 1883,
                TopicPrefix = "uic",
                Qos = 1,
            },
            OpcUa = new OpcUaOptions
            {
                Enabled = false,
                Endpoint = "opc.tcp://0.0.0.0:4840",
            },
        },
        Storage = new StorageOptions
        {
            DataDir = "./data",
            Journal = false,
            OutboxBatchSize = 64,
            OutboxFlushInterval = TimeSpan.FromSeconds(1),
        },
    };
}