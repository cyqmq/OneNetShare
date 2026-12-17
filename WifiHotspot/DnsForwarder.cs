using System;
using System.Net;
using System.Net.Sockets;
using System.Threading;

namespace WifiHotspot
{
    // 内置 DNS 转发器：监听热点网卡 IP:53，把客户端 DNS 查询转发到上游 DNS。
    // 绕过 Windows 移动热点 ICS 不传播 DNS 的问题（客户端 DHCP 租约 DNS=0.0.0.0）。
    // 需要管理员权限绑定 UDP 53（程序以管理员运行）。
    public class DnsForwarder
    {
        private readonly object _lock = new object();
        private UdpClient _server;
        private string[] _upstream;
        private volatile bool _running;
        private Thread _thread;
        private string _bindAddress;

        public bool IsRunning { get { return _running; } }
        public string BindAddress { get { return _bindAddress ?? string.Empty; } }

        public void Start(string bindAddress, string[] upstreamDns)
        {
            Stop();
            if (string.IsNullOrEmpty(bindAddress)) return;
            if (upstreamDns == null || upstreamDns.Length == 0) return;

            IPAddress ip;
            if (!IPAddress.TryParse(bindAddress, out ip)) return;

            _bindAddress = bindAddress;
            _upstream = upstreamDns;
            _server = new UdpClient(new IPEndPoint(ip, 53));
            _running = true;
            _thread = new Thread(Loop) { IsBackground = true, Name = "DnsForwarder" };
            _thread.Start();
        }

        public void Stop()
        {
            _running = false;
            try { if (_server != null) _server.Close(); } catch { }
            _server = null;
            _thread = null;
            _bindAddress = null;
        }

        private void Loop()
        {
            while (_running)
            {
                try
                {
                    var remote = new IPEndPoint(IPAddress.Any, 0);
                    byte[] query = _server.Receive(ref remote);
                    if (query == null || query.Length < 12) continue;
                    byte[] response = Forward(query);
                    if (response != null)
                        _server.Send(response, response.Length, remote);
                }
                catch
                {
                    if (_running) Thread.Sleep(100);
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
