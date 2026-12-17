using System;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;

namespace WifiHotspot
{
    /// <summary>
    /// WinDivert 打开统一入口：首次 WinDivertOpen 失败且为可修复错误（3/1450/87）时，
    /// 自动停止并删除残留的 WinDivert 驱动服务（BINARY_PATH_NAME 指向旧目录/旧路径），
    /// 然后重试一次。所有使用 WinDivert 的模块（网络层归一化 / 出站封堵 / TTL+DNS 监控）
    /// 都应经由 <see cref="Open"/>，避免残留驱动状态导致 1450/87。
    /// </summary>
    internal static class WinDivertHelper
    {
        [DllImport("WinDivert.dll", EntryPoint = "WinDivertOpen", CallingConvention = CallingConvention.Cdecl, CharSet = CharSet.Ansi, SetLastError = true)]
        private static extern IntPtr WinDivertOpen(string filter, int layer, short priority, ulong flags);

        /// <summary>可自动修复的错误码：3 路径不存在、1450 系统资源/驱动状态异常、87 参数无效。</summary>
        public static bool IsRepairableError(int error)
        {
            return error == 3 || error == 1450 || error == 87;
        }

        private static readonly object EnsureLock = new object();
        private static bool _ensureChecked;

        /// <summary>
        /// 打开 WinDivert 句柄。失败且可修复时自动修复驱动服务并重试一次。
        /// 返回句柄（成功）或 IntPtr.Zero（失败，error 为最终错误码，repairDetail 为修复说明）。
        /// </summary>
        public static IntPtr Open(string filter, int layer, short priority, ulong flags, out int error, out string repairDetail)
        {
            error = 0;
            repairDetail = string.Empty;
            // 进程内首次打开前主动校准驱动服务路径（自适应：换目录后自动重置，无需固定目录/手动 sc delete）
            string ensureDetail = string.Empty;
            if (!_ensureChecked)
            {
                lock (EnsureLock)
                {
                    if (!_ensureChecked)
                    {
                        _ensureChecked = true;
                        ensureDetail = EnsureCurrentDriver();
                    }
                }
            }
            IntPtr handle = WinDivertOpen(filter, layer, priority, flags);
            if (handle != IntPtr.Zero && handle != new IntPtr(-1)) { repairDetail = ensureDetail; return handle; }
            error = Marshal.GetLastWin32Error();
            if (!IsRepairableError(error)) return IntPtr.Zero;

            string detail;
            if (!TryRepair(out detail)) return IntPtr.Zero;

            repairDetail = detail;
            handle = WinDivertOpen(filter, layer, priority, flags);
            if (handle != IntPtr.Zero && handle != new IntPtr(-1)) { error = 0; return handle; }
            error = Marshal.GetLastWin32Error();
            return IntPtr.Zero;
        }

        /// <summary>
        /// 自适应校准：若 WinDivert 服务的 BINARY_PATH_NAME 不指向当前程序目录的 WinDivert64.sys
        /// （换过目录/旧版本残留），自动 stop + delete，让下一次 WinDivertOpen 从当前目录重新注册。
        /// 返回操作说明；无需操作时返回空串。
        /// </summary>
        public static string EnsureCurrentDriver()
        {
            try
            {
                int queryCode;
                string query = RunSc("qc WinDivert", out queryCode);
                if (queryCode != 0) return string.Empty;              // 无服务，无需处理
                string rawPath = ParseServicePath(query);
                string path = NormalizePath(rawPath);
                string appDir = AppDomain.CurrentDomain.BaseDirectory.TrimEnd('\\', '/');
                string wanted = Path.Combine(appDir, "WinDivert64.sys");
                bool stale = string.IsNullOrEmpty(path) ||
                             !File.Exists(path) ||
                             !string.Equals(path, wanted, StringComparison.OrdinalIgnoreCase);
                if (!stale) return string.Empty;                      // 已指向当前目录，无需处理
                int stopCode;
                RunSc("stop WinDivert", out stopCode);
                int deleteCode;
                string delete = RunSc("delete WinDivert", out deleteCode);
                if (deleteCode != 0 && !delete.Contains("1060") && !delete.Contains("not exist"))
                    return "重置残留 WinDivert 服务失败：" + delete;
                return "已自动重置 WinDivert 驱动服务到当前目录（原路径: " +
                       (string.IsNullOrEmpty(rawPath) ? "<空>" : rawPath) + "）";
            }
            catch { return string.Empty; }
        }

        /// <summary>
        /// 删除指向旧路径的残留 WinDivert 驱动服务，供 WinDivertOpen 重新注册。
        /// 修正：驱动服务 BINARY_PATH_NAME 形如 \??\D:\...\WinDivert64.sys，\??\ 是 NT 命名空间
        /// 前缀，直接 File.Exists 永远为 false 会误判「残留」；需先归一化为真实路径再比较。
        /// </summary>
        public static bool TryRepair(out string detail)
        {
            detail = string.Empty;
            int queryCode;
            string query = RunSc("qc WinDivert", out queryCode);
            if (queryCode != 0)
            {
                detail = "WinDivert 服务不存在或无法查询（sc qc 退出码 " + queryCode + "）";
                return false;
            }
            string rawPath = ParseServicePath(query);
            string path = NormalizePath(rawPath);
            string appDir = AppDomain.CurrentDomain.BaseDirectory.TrimEnd('\\', '/');
            bool stale = string.IsNullOrEmpty(path) || !File.Exists(path) ||
                         !path.StartsWith(appDir, StringComparison.OrdinalIgnoreCase);
            if (!stale)
            {
                detail = "WinDivert 服务存在且驱动路径有效（" + rawPath + "），仍需重启以释放残留驱动状态";
                return false;
            }
            int stopCode;
            RunSc("stop WinDivert", out stopCode);
            int deleteCode;
            string delete = RunSc("delete WinDivert", out deleteCode);
            if (deleteCode != 0 && !delete.Contains("1060") && !delete.Contains("not exist"))
            {
                detail = "删除残留 WinDivert 服务失败：" + delete;
                return false;
            }
            detail = "已自动删除残留 WinDivert 服务（原驱动路径: " +
                     (string.IsNullOrEmpty(rawPath) ? "<空>" : rawPath) + "），将由 WinDivertOpen 重新注册";
            return true;
        }

        /// <summary>归一化 WinDivert 服务 BINARY_PATH_NAME 为真实路径（去掉 \??\ / \SystemRoot\ 前缀）。</summary>
        private static string NormalizePath(string p)
        {
            if (string.IsNullOrEmpty(p)) return p;
            p = p.Trim();
            if (p.StartsWith("\\??\\", StringComparison.Ordinal)) return p.Substring(4);
            if (p.StartsWith("\\SystemRoot\\", StringComparison.OrdinalIgnoreCase))
                return Environment.GetFolderPath(Environment.SpecialFolder.Windows) + "\\" + p.Substring("\\SystemRoot\\".Length);
            return p;
        }

        private static string ParseServicePath(string query)
        {
            foreach (string line in (query ?? string.Empty).Split(new[] { '\r', '\n' }, StringSplitOptions.RemoveEmptyEntries))
            {
                int marker = line.IndexOf("BINARY_PATH_NAME", StringComparison.OrdinalIgnoreCase);
                if (marker < 0) continue;
                int colon = line.IndexOf(':', marker + "BINARY_PATH_NAME".Length);
                if (colon < 0) continue;
                return line.Substring(colon + 1).Trim();
            }
            return string.Empty;
        }

        private static string RunSc(string arguments, out int exitCode)
        {
            exitCode = -1;
            try
            {
                var start = new ProcessStartInfo("sc.exe", arguments)
                {
                    CreateNoWindow = true,
                    RedirectStandardError = true,
                    RedirectStandardOutput = true,
                    UseShellExecute = false
                };
                using (var process = Process.Start(start))
                {
                    string output = process.StandardOutput.ReadToEnd() + process.StandardError.ReadToEnd();
                    process.WaitForExit();
                    exitCode = process.ExitCode;
                    return output.Trim();
                }
            }
            catch (Exception ex)
            {
                return ex.Message;
            }
        }
    }
}
