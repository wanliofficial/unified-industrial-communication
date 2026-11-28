using Uic.Host;

namespace Uic.Tests;

/// <summary>
/// host 入口（<c>Uic.Host.Program</c>）里那些「只发生一次、进程内别处到不了」的装配决策。
///
/// 进程内契约用例构造的是 <c>RestApi</c>，不经过 <c>Program.RunAsync</c>，
/// 所以前端静态目录的选择（<c>staticRoot</c> / <c>--web</c> / 默认 <c>wwwroot</c>）
/// 没有天然落点。把它抽成纯函数后，这里用宿主真实调用的同一份逻辑钉住优先级与门槛——
/// 否则三级覆盖和 <c>index.html</c> 判据一条断言都没有，删哪一级都没人发现，
/// 现场表现是「配了 staticRoot 却不生效」或「空目录把首页整页 404」。
/// </summary>
internal static class HostTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("host/web_root_precedence", WebRootPrecedence));
    }

    private static Task WebRootPrecedence(TestContext t)
    {
        var baseDir = t.TempDir;

        // 配了 staticRoot 且目录含 index.html：用它，并启用静态服务。
        var configured = Path.Combine(baseDir, "configured");
        Directory.CreateDirectory(configured);
        File.WriteAllText(Path.Combine(configured, "index.html"), "<html>configured</html>");

        var (root, has) = Uic.Host.Program.ResolveWebRoot(cliWebRoot: null, configuredStaticRoot: configured, baseDir);
        t.Equal(configured, root, "staticRoot overrides the default wwwroot");
        t.Ok(has, "a directory with index.html enables static serving");

        // --web 覆盖 staticRoot：命令行优先于配置。
        var cli = Path.Combine(baseDir, "cli");
        Directory.CreateDirectory(cli);
        File.WriteAllText(Path.Combine(cli, "index.html"), "<html>cli</html>");

        var (cliRoot, cliHas) = Uic.Host.Program.ResolveWebRoot(cli, configured, baseDir);
        t.Equal(cli, cliRoot, "--web overrides staticRoot");
        t.Ok(cliHas, "the --web directory is served when it has index.html");

        // 都没配：回退到宿主目录下的 wwwroot。
        var (fallback, _) = Uic.Host.Program.ResolveWebRoot(cliWebRoot: null, configuredStaticRoot: null, baseDir);
        t.Equal(Path.Combine(baseDir, "wwwroot"), fallback, "unset web root falls back to <base>/wwwroot");

        // 目录存在但缺 index.html：不得启用静态服务，否则首页整页 404。
        var empty = Path.Combine(baseDir, "empty");
        Directory.CreateDirectory(empty);

        var (_, emptyHas) = Uic.Host.Program.ResolveWebRoot(cliWebRoot: null, configuredStaticRoot: empty, baseDir);
        t.Ok(!emptyHas, "a directory without index.html must not enable static serving");

        return Task.CompletedTask;
    }
}