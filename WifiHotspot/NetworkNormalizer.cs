using System;
using System.IO;
using System.Runtime.InteropServices;
using System.Threading;

namespace WifiHotspot
{
    public class NetworkNormalizer
    {
        private const int BufferSize = 65575;
        private const int LayerNetwork = 0;
        private const int LayerNetworkForward = 1;
        private const uint ImpostorFlag = 1u << 19;

        private IntPtr _networkHandle = IntPtr.Zero;
        private IntPtr _forwardHandle = IntPtr.Zero;
        private Thread _networkThread;
        private Thread _forwardThread;
        private volatile bool _running;
        private string _lastMessage = "未运行";
        private int _ipIdCounter = 0x4000;
        private readonly object _timestampLock = new object();
        private int _lastTimestampTick = Environment.TickCount;
        private uint _tcpTimestampCounter = (uint)Environment.TickCount;
        private static readonly NetworkNormalizer SharedInstance = new NetworkNormalizer();

        public static NetworkNormalizer Shared
        {
            get { return SharedInstance; }
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct WinDivertAddress
        {
            public long Timestamp;
            public uint Flags;
            public uint Reserved2;
            [MarshalAs(UnmanagedType.ByValArray, SizeConst = 64)]
            public byte[] Reserved3;
        }

        [DllImport("WinDivert.dll", EntryPoint = "WinDivertOpen", CallingConvention = CallingConvention.Cdecl, CharSet = CharSet.Ansi, SetLastError = true)]
        private static extern IntPtr WinDivertOpen(string filter, int layer, short priority, ulong flags);

        [DllImport("WinDivert.dll", EntryPoint = "WinDivertRecv", CallingConvention = CallingConvention.Cdecl, SetLastError = true)]
        private static extern bool WinDivertRecv(IntPtr handle, IntPtr packet, uint packetLen, out uint recvLen, ref WinDivertAddress address);

        [DllImport("WinDivert.dll", EntryPoint = "WinDivertSend", CallingConvention = CallingConvention.Cdecl, SetLastError = true)]
        private static extern bool WinDivertSend(IntPtr handle, IntPtr packet, uint packetLen, out uint sendLen, ref WinDivertAddress address);

        [DllImport("WinDivert.dll", EntryPoint = "WinDivertHelperCalcChecksums", CallingConvention = CallingConvention.Cdecl, SetLastError = true)]
        private static extern bool WinDivertHelperCalcChecksums(IntPtr packet, uint packetLen, ref WinDivertAddress address, ulong flags);

        [DllImport("WinDivert.dll", EntryPoint = "WinDivertClose", CallingConvention = CallingConvention.Cdecl, SetLastError = true)]
        private static extern bool WinDivertClose(IntPtr handle);

        public bool IsRunning
        {
            get { return _running; }
        }

        public string LastMessage
        {
            get { return _lastMessage; }
        }

        public static bool DriverAvailable()
        {
            string dir = AppDomain.CurrentDomain.BaseDirectory;
            bool dll = File.Exists(Path.Combine(dir, "WinDivert.dll")) ||
                       File.Exists(Path.Combine(Environment.SystemDirectory, "WinDivert.dll"));
            return dll &&
                   File.Exists(Path.Combine(dir, "WinDivert32.sys")) &&
                   File.Exists(Path.Combine(dir, "WinDivert64.sys"));
        }

        public HotspotResult Start(ProxySettings settings)
        {
            if (_running)
            {
                _lastMessage = "网络层归一化已在运行";
                return new HotspotResult { Success = true, Message = _lastMessage };
            }
            if (settings == null || !settings.NetworkEnabled)
            {
                _lastMessage = "网络层归一化未启用";
                return new HotspotResult { Success = true, Message = _lastMessage };
            }
            if (!HotspotManager.IsAdministrator())
            {
                _lastMessage = "网络层归一化需要管理员权限";
                return new HotspotResult { Success = false, Message = _lastMessage };
            }
            if (!DriverAvailable())
            {
                _lastMessage = "未找到 WinDivert 2.x 文件。请把 WinDivert.dll、WinDivert32.sys、WinDivert64.sys 放到程序目录后重试。";
                return new HotspotResult { Success = false, Message = _lastMessage };
            }

            try
            {
                _networkHandle = OpenLayer(LayerNetwork);
                if (settings.NetworkForward)
                    _forwardHandle = OpenLayer(LayerNetworkForward);
            }
            catch (Exception ex)
            {
                CloseHandles();
                _lastMessage = "WinDivert 初始化失败: " + ex.Message + "\n需要以管理员权限运行，并确认 WinDivert 驱动已安装。";
                return new HotspotResult { Success = false, Message = _lastMessage };
            }

            _running = true;
            _networkThread = StartThread(_networkHandle, settings);
            if (_forwardHandle != IntPtr.Zero)
                _forwardThread = StartThread(_forwardHandle, settings);
            _lastMessage = "网络层指纹归一化已启动";
            return new HotspotResult { Success = true, Message = _lastMessage };
        }

        public HotspotResult Stop()
        {
            if (!_running)
            {
                _lastMessage = "网络层归一化未运行";
                return new HotspotResult { Success = true, Message = _lastMessage };
            }
            _running = false;
            if (_networkThread != null && _networkThread.IsAlive) _networkThread.Join(3000);
            if (_forwardThread != null && _forwardThread.IsAlive) _forwardThread.Join(3000);
            CloseHandles();
            _lastMessage = "网络层指纹归一化已停止";
            return new HotspotResult { Success = true, Message = _lastMessage };
        }

        private static IntPtr OpenLayer(int layer)
        {
            // 排除 DNS（端口 53，UDP+TCP）：实测开启网络层归一化后 nslookup 超时——
            // NetworkNormalizer 捕获 DNS 包重注时被丢弃/破坏（UDP 53 和 TCP 53 都受影响）。
            // DNS 无需 TTL/IPID 归一化，直接从过滤器排除，让 DNS 包完全绕过本模块。
            // 注意 WinDivert 的 not 不能跟带括号的表达式（实测 not (udp.DstPort == 53)
            // 报错误 87，IPv6Guard 的 ula-only 也有此隐患），必须写成
            // not udp.DstPort == 53（无括号）并链式 and 排除 4 种端口组合。
            // 语法已用 WinDivert.dll 实测：两层过滤器均编译通过（非错误 87）。
            string notDns = " and not udp.DstPort == 53 and not udp.SrcPort == 53" +
                            " and not tcp.DstPort == 53 and not tcp.SrcPort == 53";
            // NETWORK_FORWARD(1) 层无 outbound/inbound 关键字；NETWORK(0) 层用 outbound 限本机出站
            string filter = layer == LayerNetworkForward
                ? "(ip or ipv6)" + notDns
                : "outbound and (ip or ipv6)" + notDns;
            int err; string repair;
            IntPtr handle = WinDivertHelper.Open(filter, layer, 0, 0, out err, out repair);
            if (handle == IntPtr.Zero || handle == new IntPtr(-1))
                throw new InvalidOperationException("WinDivertOpen 失败，错误码 " + err +
                    (string.IsNullOrEmpty(repair) ? string.Empty : "\n自动修复: " + repair) +
                    "\n" + TrafficMonitor.ErrorHint(err));
            return handle;
        }

        private Thread StartThread(IntPtr handle, ProxySettings settings)
        {
            var thread = new Thread(delegate() { Loop(handle, settings); });
            thread.IsBackground = true;
            thread.Start();
            return thread;
        }

        private void Loop(IntPtr handle, ProxySettings settings)
        {
            IntPtr buffer = Marshal.AllocHGlobal(BufferSize);
            var managed = new byte[BufferSize];
            try
            {
                while (_running && handle != IntPtr.Zero && handle != new IntPtr(-1))
                {
                    WinDivertAddress address = NewAddress();
                    uint received = 0;
                    if (!WinDivertRecv(handle, buffer, BufferSize, out received, ref address))
                    {
                        if (!_running) break;
                        Thread.Sleep(2);
                        continue;
                    }
                    if (received == 0 || received > BufferSize) continue;
                    if ((address.Flags & ImpostorFlag) != 0) continue;

                    int length = (int)received;
                    Marshal.Copy(buffer, managed, 0, length);
                    // DNS（UDP 53）不参与 TTL/IPID 归一化：实测改写 DNS 会破坏解析（nslookup 超时）。
                    // 检测到 DNS 包直接原样回注（changed=false，仅重算校验和由 WinDivertSend 处理）。
                    bool changed = IsDnsPacket(managed, length) ? false : Rewrite(managed, ref length, settings);
                    if (changed)
                    {
                        Marshal.Copy(managed, 0, buffer, length);
                        WinDivertHelperCalcChecksums(buffer, (uint)length, ref address, 0);
                    }

                    uint sent = 0;
                    WinDivertSend(handle, buffer, (uint)length, out sent, ref address);
                }
            }
            catch { }
            finally
            {
                Marshal.FreeHGlobal(buffer);
            }
        }

        private static WinDivertAddress NewAddress()
        {
            return new WinDivertAddress { Reserved3 = new byte[64] };
        }

        // 判断是否为 DNS 包（UDP 或 TCP 且源/目的端口 53）。DNS 不参与 TTL/IPID 归一化，
        // 避免改写破坏解析（用户实测：开启网络层归一化后 nslookup 超时，UDP/TCP 53 均受影响）。
        private static bool IsDnsPacket(byte[] packet, int length)
        {
            if (packet == null || length < 20) return false;
            int version = packet[0] >> 4;
            int protocol;
            int l4Offset;
            if (version == 4)
            {
                int ipLength = (packet[0] & 0x0f) * 4;
                if (ipLength < 20 || length < ipLength) return false;
                protocol = packet[9];
                l4Offset = ipLength;
            }
            else if (version == 6)
            {
                if (length < 40) return false;
                protocol = packet[6];
                l4Offset = 40;
            }
            else
            {
                return false;
            }
            // UDP(17) 或 TCP(6)：两者都可能是 DNS（nslookup 默认 UDP，-vc 用 TCP）。
            if (protocol != 17 && protocol != 6) return false;
            if (length < l4Offset + 8) return false;
            int srcPort = (packet[l4Offset] << 8) | packet[l4Offset + 1];
            int dstPort = (packet[l4Offset + 2] << 8) | packet[l4Offset + 3];
            return srcPort == 53 || dstPort == 53;
        }

        private bool Rewrite(byte[] packet, ref int length, ProxySettings settings)
        {
            bool changed = false;
            int version = packet[0] >> 4;
            int ipLength;
            int protocol;
            bool ipv4;

            if (version == 4)
            {
                ipLength = (packet[0] & 0x0f) * 4;
                if (ipLength < 20 || length < ipLength) return false;
                ipv4 = true;
                protocol = packet[9];

                if (settings.NetworkTTL > 0 && packet[8] != settings.NetworkTTL)
                {
                    packet[8] = (byte)settings.NetworkTTL;
                    changed = true;
                }
                if (settings.NetworkIPID)
                {
                    ushort id = (ushort)Interlocked.Increment(ref _ipIdCounter);
                    packet[4] = (byte)(id >> 8);
                    packet[5] = (byte)id;
                    changed = true;
                }
                int fragment = ReadU16(packet, 6);
                if ((fragment & 0x1fff) != 0 || (fragment & 0x2000) != 0) return changed;
            }
            else if (version == 6)
            {
                ipLength = 40;
                if (length < ipLength) return false;
                ipv4 = false;
                protocol = packet[6];

                if (settings.NetworkTTL > 0 && packet[7] != settings.NetworkTTL)
                {
                    packet[7] = (byte)settings.NetworkTTL;
                    changed = true;
                }
                if (settings.NetworkIPID && (packet[1] != 0 || packet[2] != 0 || packet[3] != 0))
                {
                    packet[1] = 0;
                    packet[2] = 0;
                    packet[3] = 0;
                    changed = true;
                }
            }
            else
            {
                return false;
            }

            if (protocol != 6) return changed;
            int mssClamp = settings.MtuClampEnabled && settings.MssClamp > 0 ? settings.MssClamp : 1460;
            if (settings.NetworkTCPOptions)
            {
                bool optionsChanged = RewriteTcpOptions(packet, ref length, ipLength, ipv4, mssClamp);
                bool timestampChanged = NormalizeTcpTimestamps(packet, ipLength, length);
                return optionsChanged || timestampChanged || changed;
            }
            if (settings.MtuClampEnabled)
                return ClampTcpMss(packet, ipLength, length, mssClamp) || changed;
            return changed;
        }

        private bool RewriteTcpOptions(byte[] packet, ref int length, int ipLength, bool ipv4, int mssClamp)
        {
            int tcp = ipLength;
            if (length < tcp + 20) return false;
            int dataOffset = (packet[tcp + 12] >> 4) * 4;
            if (dataOffset < 20 || tcp + dataOffset > length) return false;
            int flags = packet[tcp + 13];
            if ((flags & 0x02) == 0) return false;

            int optionLength = dataOffset - 20;
            int cursor = tcp + 20;
            int end = tcp + dataOffset;
            while (cursor < end)
            {
                int kind = packet[cursor];
                if (kind != 0 && kind != 1 && kind != 2 && kind != 3 && kind != 4 && kind != 8) return false;
                if (kind == 0) break;
                if (cursor + 1 >= end) break;
                int optionSize = packet[cursor + 1];
                if (optionSize < 2) break;
                cursor += optionSize;
            }

            WriteU16(packet, tcp + 14, 65535);
            byte[] options = BuildTcpOptions(mssClamp, NextTcpTimestamp());
            if (optionLength == options.Length)
            {
                bool same = true;
                for (int i = 0; i < options.Length; i++)
                {
                    if (packet[tcp + 20 + i] != options[i]) { same = false; break; }
                }
                if (same) return true;
            }

            int delta = options.Length - optionLength;
            if (length + delta > packet.Length) return true;
            int payloadStart = tcp + dataOffset;
            int payloadLength = length - payloadStart;
            if (delta > 0)
                Array.Copy(packet, payloadStart, packet, payloadStart + delta, payloadLength);
            else if (delta < 0)
                Array.Copy(packet, payloadStart, packet, payloadStart + delta, payloadLength);
            Array.Copy(options, 0, packet, tcp + 20, options.Length);
            packet[tcp + 12] = (byte)(((20 + options.Length) / 4) << 4);
            length += delta;

            if (ipv4)
                WriteU16(packet, 2, (ushort)length);
            else
                WriteU16(packet, 4, (ushort)(length - 40));
            return true;
        }

        private uint NextTcpTimestamp()
        {
            lock (_timestampLock)
            {
                int now = Environment.TickCount;
                uint candidate = now > _lastTimestampTick ? (uint)now : _tcpTimestampCounter + 1;
                if (candidate <= _tcpTimestampCounter) candidate = _tcpTimestampCounter + 1;
                _lastTimestampTick = now;
                _tcpTimestampCounter = candidate;
                return _tcpTimestampCounter;
            }
        }

        private bool NormalizeTcpTimestamps(byte[] packet, int tcp, int length)
        {
            if (length < tcp + 20) return false;
            int dataOffset = (packet[tcp + 12] >> 4) * 4;
            if (dataOffset < 20 || tcp + dataOffset > length) return false;

            uint timestamp = NextTcpTimestamp();
            bool changed = false;
            int cursor = tcp + 20;
            int end = tcp + dataOffset;
            while (cursor < end)
            {
                int kind = packet[cursor];
                if (kind == 0) break;
                if (kind == 1) { cursor++; continue; }
                if (cursor + 1 >= end) break;
                int optionSize = packet[cursor + 1];
                if (optionSize < 2 || cursor + optionSize > end) break;
                if (kind == 8 && optionSize == 10)
                {
                    if (ReadU32(packet, cursor + 2) != timestamp)
                    {
                        WriteU32(packet, cursor + 2, timestamp);
                        changed = true;
                    }
                }
                cursor += optionSize;
            }
            return changed;
        }

        private static bool ClampTcpMss(byte[] packet, int tcp, int length, int mssClamp)
        {
            if (length < tcp + 20) return false;
            int dataOffset = (packet[tcp + 12] >> 4) * 4;
            if (dataOffset < 20 || tcp + dataOffset > length) return false;
            if ((packet[tcp + 13] & 0x02) == 0) return false;

            int cursor = tcp + 20;
            int end = tcp + dataOffset;
            while (cursor < end)
            {
                int kind = packet[cursor];
                if (kind == 0) break;
                if (kind == 1) { cursor++; continue; }
                if (cursor + 1 >= end) break;
                int optionSize = packet[cursor + 1];
                if (optionSize < 2) break;
                if (kind == 2 && optionSize >= 4)
                {
                    int current = ReadU16(packet, cursor + 2);
                    if (current <= mssClamp) return false;
                    WriteU16(packet, cursor + 2, (ushort)mssClamp);
                    return true;
                }
                cursor += optionSize;
            }
            return false;
        }

        private static byte[] BuildTcpOptions(int mssClamp, uint timestamp)
        {
            int mss = mssClamp > 0 && mssClamp <= 65535 ? mssClamp : 1460;
            return new byte[]
            {
                2, 4, (byte)(mss >> 8), (byte)mss,
                3, 3, 8,
                4, 2,
                1, 1,
                8, 10,
                (byte)(timestamp >> 24), (byte)(timestamp >> 16), (byte)(timestamp >> 8), (byte)timestamp,
                0, 0, 0, 0,
                1, 1, 1
            };
        }

        private static uint ReadU32(byte[] data, int offset)
        {
            return ((uint)data[offset] << 24) |
                   ((uint)data[offset + 1] << 16) |
                   ((uint)data[offset + 2] << 8) |
                   data[offset + 3];
        }

        private static void WriteU32(byte[] data, int offset, uint value)
        {
            data[offset] = (byte)(value >> 24);
            data[offset + 1] = (byte)(value >> 16);
            data[offset + 2] = (byte)(value >> 8);
            data[offset + 3] = (byte)value;
        }

        private static ushort ReadU16(byte[] data, int offset)
        {
            return (ushort)((data[offset] << 8) | data[offset + 1]);
        }

        private static void WriteU16(byte[] data, int offset, ushort value)
        {
            data[offset] = (byte)(value >> 8);
            data[offset + 1] = (byte)value;
        }

        private void CloseHandles()
        {
            if (_networkHandle != IntPtr.Zero && _networkHandle != new IntPtr(-1))
            {
                try { WinDivertClose(_networkHandle); } catch { }
                _networkHandle = IntPtr.Zero;
            }
            if (_forwardHandle != IntPtr.Zero && _forwardHandle != new IntPtr(-1))
            {
                try { WinDivertClose(_forwardHandle); } catch { }
                _forwardHandle = IntPtr.Zero;
            }
        }
    }
}
