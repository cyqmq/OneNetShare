using System;
using System.Net;
using System.Net.Sockets;
using System.Threading;
using System.Threading.Tasks;

namespace WifiHotspot
{
    // 内置 DNS 转发器：监听热点网卡 IP:53，把客户端 DNS 查询转发到上游 DNS。
    // 绕过 Windows 移动热点 ICS 不传播 DNS 的问题（客户端 DHCP 租约 DNS=0.0.0.0）。
    // 需要管理员权限绑定 UDP 53（程序以管理员运行）。
    // 并发处理：收到查询后异步转发，避免单个客户端（如 DNS=0.0.0.0 疯狂重试）阻塞其他客户端/宿主机。
    public class DnsForwarder
    {
        private readonly object _sendLock = new object();
        private UdpClient _server;
        private string[] _upstream;
        private volatile bool _running;
        private Thread _thread;
        private string _bindAddress;
        private string _lastError;

        public bool IsRunning { get { return _running; } }
        public string BindAddress { get { return _bindAddress ?? string.Empty; } }
        public string LastError { get { return _lastError ?? string.Empty; } }

        public void Start(string bindAddress, string[] upstreamDns)
        {
            Stop();
            _lastError = null;
            if (string.IsNullOrEmpty(bindAddress)) { _lastError = "绑定地址为空"; return; }
            if (upstreamDns == null || upstreamDns.Length == 0) { _lastError = "上游 DNS 为空"; return; }

            IPAddress ip;
            if (!IPAddress.TryParse(bindAddress, out ip)) { _lastError = "绑定地址无效: " + bindAddress; return; }

            try
            {
                _bindAddress = bindAddress;
                _upstream = upstreamDns;
                _server = new UdpClient(new IPEndPoint(ip, 53));
                _running = true;
                _thread = new Thread(Loop) { IsBackground = true, Name = "DnsForwarder" };
                _thread.Start();
            }
            catch (Exception ex)
            {
                _lastError = ex.Message;
                _running = false;
                try { if (_server != null) _server.Close(); } catch { }
                _server = null;
                _bindAddress = null;
            }
        }

        public void Stop()
        {
            _running = false;
            try { if (_server != null) _server.Close(); } catch { }
            _server = null;
            _thread = null;
            _bindAddress = null;
        }

        // 判断当前转发器是否已用相同绑定地址/上游集运行（避免周期性重启造成短暂中断）。
        public bool Matches(string bindAddress, string[] upstreamDns)
        {
            if (!_running || _server == null) return false;
            if (!string.Equals(_bindAddress, bindAddress, StringComparison.OrdinalIgnoreCase)) return false;
            if (_upstream == null || upstreamDns == null || _upstream.Length != upstreamDns.Length) return false;
            for (int i = 0; i < _upstream.Length; i++)
                if (!string.Equals(_upstream[i], upstreamDns[i], StringComparison.OrdinalIgnoreCase)) return false;
            return true;
        }

        private void Loop()
        {
            while (_running)
            {
                try
                {
                    var result = _server.ReceiveAsync().Result;
                    byte[] query = result.Buffer;
                    if (query == null || query.Length < 12) continue;
                    var remote = result.RemoteEndPoint;
                    // 异步转发，避免阻塞接收线程（单客户端疯狂重试不会淹没其他客户端）。
                    Task.Run(() =>
                    {
                        byte[] response = Forward(query);
                        if (response == null) return;
                        lock (_sendLock)
                        {
                            try { _server.Send(response, response.Length, remote); } catch { }
                        }
                    });
                }
                catch
                {
                    if (_running) Thread.Sleep(50);
                }
            }
        }

        // 把 DNS 查询转发到上游，返回第一个成功的响应。
        private byte[] Forward(byte[] query)
        {
            string[] upstream = _upstream;
            if (upstream == null) return null;
            foreach (string dns in upstream)
            {
                if (string.IsNullOrEmpty(dns)) continue;
                try
                {
                    using (var udp = new UdpClient())
                    {
                        udp.Client.SendTimeout = 3000;
                        udp.Client.ReceiveTimeout = 3000;
                        udp.Send(query, query.Length, dns, 53);
                        var remote = new IPEndPoint(IPAddress.Any, 0);
                        byte[] response = udp.Receive(ref remote);
                        if (response != null && response.Length >= 12) return response;
                    }
                }
                catch { }
            }
            return null;
        }
    }
}
