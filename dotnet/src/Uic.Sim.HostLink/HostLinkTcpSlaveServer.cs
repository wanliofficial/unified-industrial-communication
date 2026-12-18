using System.Net;
using System.Net.Sockets;
using System.Text;

namespace Uic.Sim.HostLink;

/// <summary>
/// Host Link 的 TCP 从站适配器（串口服务器把 RS-232 转成 TCP 时就是这种形态）。
///
/// 与串口侧唯二的差别是「字节从哪里来、往哪里去」：分帧规则完全一样——读到 CR 为止，
/// 回一行以 CR 结尾的 ASCII。因此这里刻意复用 <see cref="HostLinkSlaveHandler"/>，
/// 不在 TCP 分支里再实现一遍 C-mode / FA 的语义。
/// </summary>
public sealed class HostLinkTcpSlaveServer : IAsyncDisposable
{
    private const int MaxLineChars = 1024;

    private readonly TcpListener _listener;
    private readonly HostLinkSlaveModel _model;
    private readonly CancellationTokenSource _cts = new();
    private readonly List<Task> _clients = new();
    private Task? _acceptLoop;
    private int _closed;

    public HostLinkTcpSlaveServer(IPAddress address, int port, HostLinkSlaveModel model)
    {
        _listener = new TcpListener(address, port);
        _model = model;
    }

    public int Port => ((IPEndPoint)_listener.LocalEndpoint).Port;

    public void Start()
    {
        _listener.Start();
        _acceptLoop = Task.Run(() => AcceptLoopAsync(_cts.Token));
    }

    private async Task AcceptLoopAsync(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            TcpClient client;
            try
            {
                client = await _listener.AcceptTcpClientAsync(ct).ConfigureAwait(false);
            }
            catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException)
            {
                return;
            }

            var task = Task.Run(() => ServeAsync(client, ct), ct);
            lock (_clients) _clients.Add(task);
        }
    }

    private async Task ServeAsync(TcpClient client, CancellationToken ct)
    {
        using (client)
        {
            client.NoDelay = true;
            var stream = client.GetStream();
            var buffer = new byte[256];
            var line = new StringBuilder(64);

            while (!ct.IsCancellationRequested)
            {
                int read;
                try
                {
                    read = await stream.ReadAsync(buffer, ct).ConfigureAwait(false);
                }
                catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException or IOException)
                {
                    return;
                }

                if (read == 0) return;

                for (var i = 0; i < read; i++)
                {
                    var b = buffer[i];
                    if (b == (byte)'\r')
                    {
                        var request = line.ToString();
                        line.Clear();

                        var response = HostLinkSlaveHandler.Handle(_model, request);
                        if (response is null) continue;

                        var bytes = Encoding.ASCII.GetBytes(response);
                        try
                        {
                            await stream.WriteAsync(bytes, ct).ConfigureAwait(false);
                        }
                        catch (Exception ex) when (ex is OperationCanceledException or ObjectDisposedException or SocketException or IOException)
                        {
                            return;
                        }

                        continue;
                    }

                    line.Append((char)b);
                    if (line.Length > MaxLineChars) line.Clear();
                }
            }
        }
    }

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _closed, 1) != 0) return;

        _cts.Cancel();
        try { _listener.Stop(); } catch { /* 关闭期异常忽略 */ }

        Task[] clients;
        lock (_clients) clients = _clients.ToArray();

        try { await Task.WhenAll(clients).WaitAsync(TimeSpan.FromSeconds(2)).ConfigureAwait(false); }
        catch { /* 关闭期异常忽略 */ }

        if (_acceptLoop is not null)
        {
            try { await _acceptLoop.WaitAsync(TimeSpan.FromSeconds(2)).ConfigureAwait(false); }
            catch { /* 关闭期忽略 */ }
        }

        _cts.Dispose();
    }
}
