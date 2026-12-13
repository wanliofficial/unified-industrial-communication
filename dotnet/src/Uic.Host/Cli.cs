namespace Uic.Host;

/// <summary>
/// 命令行约定。
///
/// 刻意不引入参数解析库：边缘部署常常只能拷一个可执行文件过去，
/// 少一个依赖就少一类「在我机器上能跑」。子命令格式固定为 <c>uic &lt;command&gt; [options]</c>。
/// </summary>
public sealed record CliOptions
{
    public string Command { get; init; } = "run";
    public string? SecretAction { get; init; }
    public string? UserAction { get; init; }
    public string? User { get; init; }
    public string? ConfigPath { get; init; }
    public string? DataDir { get; init; }
    public string? Listen { get; init; }
    public string? WebRoot { get; init; }
    public string? OutPath { get; init; }
    public string? KeyFile { get; init; }
    public int SimPort { get; init; } = 15020;

    /// <summary>sim 模式内置 S7 从站端口。默认 15102：避开需要 root 的 102。</summary>
    public int SimS7Port { get; init; } = 15102;

    /// <summary>
    /// sim 模式内置 BACnet/IP 从站端口。默认 47810 而不是标准的 47808：
    /// 后者常被真实现场或另一个仿真实例占着，而「端口被占」表现为读超时，
    /// 最容易被误判成驱动坏了。
    /// </summary>
    public int SimBacnetPort { get; init; } = 47810;

    /// <summary>
    /// sim 模式内置 MC 3E 从站端口。默认 15000 而不是标准的 5000：
    /// 5000 在开发机上极常被占（各种 Web 框架的默认端口、NAS 管理页），
    /// 而「端口被占」表现为读超时，最容易被误判成驱动坏了。
    /// </summary>
    public int SimMcPort { get; init; } = 15000;

    /// <summary>
    /// sim 模式内置 MC 3E **ASCII** 从站端口。同一份软元件内存、另一条监听口：
    /// 一个端口只说一种编码，配置错了要表现为「连不上/超时」而不是被自动识别掩盖。
    /// 默认 15001（紧挨二进制口），同样避开标准的 5000。
    /// </summary>
    public int SimMcAsciiPort { get; init; } = 15001;

    /// <summary>
    /// sim 模式内置 FINS 从站端口（TCP 与 UDP 共用同一个端口号）。默认 9601 而不是
    /// 标准的 9600：后者常被别的仿真/联调工具占着，而「端口被占」表现为读超时，
    /// 最容易被误判成驱动坏了。
    /// </summary>
    public int SimFinsPort { get; init; } = 9601;

    /// <summary>
    /// sim 模式内置 ADS/AMS 从站端口。默认 48898 就是 AMS 标准端口；仿真时若与本机
    /// TwinCAT 冲突，用 <c>--ads-port</c> 换一个即可。
    /// </summary>
    public int SimAdsPort { get; init; } = 48898;

    /// <summary>
    /// sim 模式内置 IEC 60870-5-104 从站端口。默认 2404 就是 104 的 IANA 注册端口；
    /// 仿真时若与本机网关或另一仿真实例冲突，用 <c>--iec104-port</c> 换一个即可。
    /// </summary>
    public int SimIec104Port { get; init; } = 2404;

    public bool Verbose { get; init; }

    public const string Usage = """
        uic — 工业网关

        用法:
          uic run   [--config <file>] [--data <dir>] [--listen <host:port>] [--web <dir>] [-v]
          uic sim   [--port <modbus-port>] [--s7-port <s7-port>] [--bacnet-port <bacnet-port>] [--mc-port <mc-port>] [--mc-ascii-port <mc-ascii-port>] [--fins-port <fins-port>] [--ads-port <ads-port>] [--iec104-port <iec104-port>] [--data <dir>] [--listen <host:port>] [-v]
          uic check [--config <file>]
          uic secret keygen [--out <file>]          # 生成 32 字节密封密钥（0600）
          uic secret seal [--key-file <file>]       # 从 stdin 读明文，输出 enc:v1:...
          uic user list [--data <dir>]              # 列出本地账号
          uic user reset-password --user <id> [--data <dir>]
                                                    # 重置口令并打印一次性临时口令
          uic version

        选项:
          --config <file>   配置文件路径（默认读取数据目录里的当前版本）
          --data <dir>      数据目录（配置版本、上报队列、日志），默认 ./data
          --listen <addr>   覆盖 northbound.rest.listen
          --web <dir>       覆盖前端静态资源目录
          --port <n>        sim 模式内置 Modbus 从站端口，默认 15020
          --s7-port <n>     sim 模式内置 S7 从站端口，默认 15102
          --bacnet-port <n> sim 模式内置 BACnet/IP 从站端口（UDP），默认 47810
          --mc-port <n>     sim 模式内置 MC 3E 二进制从站端口，默认 15000
          --mc-ascii-port <n>  sim 模式内置 MC 3E ASCII 从站端口，默认 15001
          --fins-port <n>   sim 模式内置 FINS 从站端口（TCP 与 UDP 共用），默认 9601
          --ads-port <n>    sim 模式内置 ADS/AMS 从站端口，默认 48898
          --iec104-port <n> sim 模式内置 IEC 60870-5-104 从站端口，默认 2404
          --out <file>      keygen 的密钥输出路径；缺省时打印到 stdout
          --key-file <file> seal 使用的密钥文件（缺省读 UIC_SECRET_KEY / UIC_SECRET_KEY_FILE）
          --user <id>       user 子命令要操作的账号
          -v, --verbose     以 Debug 级别输出日志
          -h, --help        显示本帮助

        退出码:
          0  成功
          2  配置非法
          3  配置无法读取
        """;

    public static CliOptions Parse(string[] args)
    {
        var command = "run";
        string? secretAction = null;
        string? userAction = null;
        string? user = null;
        string? config = null;
        string? data = null;
        string? listen = null;
        string? web = null;
        string? outPath = null;
        string? keyFile = null;
        var port = 15020;
        var s7Port = 15102;
        var bacnetPort = 47810;
        var mcPort = 15000;
        var mcAsciiPort = 15001;
        var finsPort = 9601;
        var adsPort = 48898;
        var iec104Port = 2404;
        var verbose = false;

        for (var i = 0; i < args.Length; i++)
        {
            var arg = args[i];

            switch (arg)
            {
                case "-h" or "--help" or "help":
                    command = "help";
                    break;

                case "-check" or "check":
                    command = "check";
                    break;

                case "secret":
                    command = "secret";
                    break;

                case "user":
                    command = "user";
                    break;

                case "keygen" or "seal":
                    secretAction = arg;
                    break;

                case "list":
                    if (command == "user") userAction = arg;
                    else throw new ArgumentException($"unknown argument '{arg}'");
                    break;

                case "reset-password":
                    if (command == "user") userAction = arg;
                    else throw new ArgumentException($"unknown argument '{arg}'");
                    break;

                case "run" or "sim" or "version":
                    command = arg;
                    break;

                case "-v" or "--verbose":
                    verbose = true;
                    break;

                case "--config":
                    config = Next(args, ref i, arg);
                    break;

                case "--data":
                    data = Next(args, ref i, arg);
                    break;

                case "--listen":
                    listen = Next(args, ref i, arg);
                    break;

                case "--web":
                    web = Next(args, ref i, arg);
                    break;

                case "--out":
                    outPath = Next(args, ref i, arg);
                    break;

                case "--key-file":
                    keyFile = Next(args, ref i, arg);
                    break;

                case "--user":
                    user = Next(args, ref i, arg);
                    break;

                case "--port":
                    port = int.TryParse(Next(args, ref i, arg), out var p) ? p : port;
                    break;

                case "--s7-port":
                    s7Port = int.TryParse(Next(args, ref i, arg), out var sp) ? sp : s7Port;
                    break;

                case "--bacnet-port":
                    bacnetPort = int.TryParse(Next(args, ref i, arg), out var bp) ? bp : bacnetPort;
                    break;

                case "--mc-port":
                    mcPort = int.TryParse(Next(args, ref i, arg), out var mp) ? mp : mcPort;
                    break;

                case "--mc-ascii-port":
                    mcAsciiPort = int.TryParse(Next(args, ref i, arg), out var map) ? map : mcAsciiPort;
                    break;

                case "--fins-port":
                    finsPort = int.TryParse(Next(args, ref i, arg), out var fp) ? fp : finsPort;
                    break;

                case "--ads-port":
                    adsPort = int.TryParse(Next(args, ref i, arg), out var ap) ? ap : adsPort;
                    break;

                case "--iec104-port":
                    iec104Port = int.TryParse(Next(args, ref i, arg), out var ip) ? ip : iec104Port;
                    break;

                default:
                    if (arg.StartsWith("--config=", StringComparison.Ordinal)) config = arg["--config=".Length..];
                    else if (arg.StartsWith("--data=", StringComparison.Ordinal)) data = arg["--data=".Length..];
                    else if (arg.StartsWith("--listen=", StringComparison.Ordinal)) listen = arg["--listen=".Length..];
                    else if (arg.StartsWith("--web=", StringComparison.Ordinal)) web = arg["--web=".Length..];
                    else if (arg.StartsWith("--out=", StringComparison.Ordinal)) outPath = arg["--out=".Length..];
                    else if (arg.StartsWith("--key-file=", StringComparison.Ordinal)) keyFile = arg["--key-file=".Length..];
                    else if (arg.StartsWith("--user=", StringComparison.Ordinal)) user = arg["--user=".Length..];
                    else if (arg.StartsWith("--port=", StringComparison.Ordinal))
                        port = int.TryParse(arg["--port=".Length..], out var p2) ? p2 : port;
                    else if (arg.StartsWith("--s7-port=", StringComparison.Ordinal))
                        s7Port = int.TryParse(arg["--s7-port=".Length..], out var sp2) ? sp2 : s7Port;
                    else if (arg.StartsWith("--mc-port=", StringComparison.Ordinal))
                        mcPort = int.TryParse(arg["--mc-port=".Length..], out var mp2) ? mp2 : mcPort;
                    else if (arg.StartsWith("--mc-ascii-port=", StringComparison.Ordinal))
                        mcAsciiPort = int.TryParse(arg["--mc-ascii-port=".Length..], out var map2) ? map2 : mcAsciiPort;
                    else if (arg.StartsWith("--fins-port=", StringComparison.Ordinal))
                        finsPort = int.TryParse(arg["--fins-port=".Length..], out var fp2) ? fp2 : finsPort;
                    else if (arg.StartsWith("--ads-port=", StringComparison.Ordinal))
                        adsPort = int.TryParse(arg["--ads-port=".Length..], out var ap2) ? ap2 : adsPort;
                    else if (arg.StartsWith("--iec104-port=", StringComparison.Ordinal))
                        iec104Port = int.TryParse(arg["--iec104-port=".Length..], out var ip2) ? ip2 : iec104Port;

                    // 拼错的子命令或选项必须立刻失败。
                    // 静默忽略的后果是 `uic simm` 被当成 `uic run` 起了一个网关：
                    // 运维会以为自己启动的是仿真环境，实际连的却是真实设备。
                    else throw new ArgumentException($"unknown argument '{arg}'");
                    break;
            }
        }

        return new CliOptions
        {
            Command = command,
            SecretAction = secretAction,
            UserAction = userAction,
            User = user,
            ConfigPath = config,
            DataDir = data,
            Listen = listen,
            WebRoot = web,
            OutPath = outPath,
            KeyFile = keyFile,
            SimPort = port,
            SimS7Port = s7Port,
            SimBacnetPort = bacnetPort,
            SimMcPort = mcPort,
            SimMcAsciiPort = mcAsciiPort,
            SimFinsPort = finsPort,
            SimAdsPort = adsPort,
            SimIec104Port = iec104Port,
            Verbose = verbose,
        };
    }

    private static string Next(string[] args, ref int i, string name)
    {
        if (i + 1 >= args.Length)
            throw new ArgumentException($"{name} requires a value");

        return args[++i];
    }
}
