using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;

namespace Uic.Ui.Pages;

/// <summary>
/// 协议页。1c 起 Snet 的 <c>IDaq</c> 不再声明能力四态与配置字段，这里只列
/// 网关实际注册了哪些协议；参数口径以协议文档为准。
/// </summary>
public sealed class DriversPage : IPage, IDisposable
{
    private readonly GatewayApi _api;
    private readonly StackPanel _list = new() { Spacing = 0 };
    private readonly TextBlock _status;

    private bool _disposed;

    public DriversPage(GatewayApi api)
    {
        _api = api;

        var (root, actions, body) = Ui.Scaffold("协议", "网关已注册的协议工厂");

        _status = Ui.Caption(string.Empty);
        actions.Children.Add(Ui.Button("刷新", (_, _) => _ = RefreshAsync(), accent: true));

        var table = new StackPanel();
        table.Children.Add(Ui.Header(
            (Ui.Star(1.2), "协议"),
            (Ui.Star(2.0), "标识"),
            (Ui.Star(4.0), "说明")));
        table.Children.Add(_list);

        var content = new StackPanel { Spacing = 10 };
        content.Children.Add(Ui.Panel(Ui.Scroll(table), new Thickness(0)));

        body.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        body.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        body.Children.Add(content);

        Grid.SetRow(_status, 1);
        _status.Margin = new Thickness(2, 8, 0, 0);
        body.Children.Add(_status);

        View = root;
    }

    public FrameworkElement View { get; }

    public async Task RefreshAsync()
    {
        if (_disposed) return;

        try
        {
            var page = await _api.DriversAsync();
            if (_disposed) return;

            _list.Children.Clear();

            foreach (var driver in page.Items)
            {
                _list.Children.Add(Ui.Row(
                    (Ui.Star(1.2), Ui.Text(driver.Name, 13, Ui.Ink, bold: true)),
                    (Ui.Star(2.0), Ui.Text(driver.Id, 11.5, Ui.Muted, mono: true)),
                    (Ui.Star(4.0), Ui.Text("由 Snet IDaq 工厂提供", 11.5, Ui.Faint))));
            }

            _status.Text = $"{page.Items.Length} 个协议 · 更新于 {UiFormat.Time(DateTimeOffset.Now)}";
        }
        catch (Exception ex)
        {
            if (_disposed) return;

            _list.Children.Clear();
            _status.Text = "加载失败：" + ex.Message;
        }
    }

    public void Dispose() => _disposed = true;
}