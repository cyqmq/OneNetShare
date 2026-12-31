package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"hotspot-proxy/internal/auth"
)

// startWebUI 启动内置管理页（:18090，不依赖 LuCI 版本，OpenWrt 25.12 也可用）。
func startWebUI(configPath string, logger *log.Logger) {
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(webUIHTML))
	})

	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(runHealthCheck(configPath)))
	})

	mux.HandleFunc("/api/auth", func(w http.ResponseWriter, r *http.Request) {
		// 自动登录监控：登录是否成功（已登录/失败原因/最近心跳/最近事件）
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		resp := map[string]any{"available": false}
		if mon := authMon.Load(); mon != nil {
			snap := mon.Snapshot()
			resp = map[string]any{"available": true, "snapshot": snap, "verdict": snap.Verdict(time.Now(), authStaleAfter)}
		} else if snap, err := auth.LoadSnapshot(auth.DefaultStatePath()); err == nil && snap != nil {
			resp = map[string]any{"available": true, "snapshot": snap, "verdict": snap.Verdict(time.Now(), authStaleAfter)}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("/api/log", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(readLogTail(configPath, 200)))
	})

	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if err := updateConfigFromForm(configPath, r); err != nil {
				http.Error(w, "保存失败: "+err.Error(), http.StatusBadRequest)
				return
			}
			fmt.Fprintln(w, "已保存（重启服务后生效）")
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		raw, err := os.ReadFile(configPath)
		if err != nil {
			http.Error(w, "读取配置失败: "+err.Error(), http.StatusNotFound)
			return
		}
		_, _ = w.Write(sanitizeConfig(raw))
	})

	mux.HandleFunc("/api/config/get", func(w http.ResponseWriter, r *http.Request) {
		// 给表单用的可编辑字段（用户名/密码不回传密码明文，仅回显是否已设）
		cfg, err := loadCfgForDiag(configPath)
		if err != nil {
			http.Error(w, "读取配置失败: "+err.Error(), http.StatusNotFound)
			return
		}
		resp := map[string]any{
			"auth_enabled":  cfg.Auth.Enabled,
			"provider":      cfg.Auth.Provider,
			"username":      cfg.Auth.Username,
			"password_set":  cfg.Auth.Password != "",
			"dns_upstreams": cfg.DeviceForge.DNS.UpstreamServers,
			"dns_enabled":   cfg.DeviceForge.DNS.Enabled,
			"deviceforge":   cfg.DeviceForge.Enabled,
			"mode":          cfg.Mode,
			"ttl_enabled":   cfg.TUN.TTL,
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("/api/restart", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		// 先应答再在后台重启（重启会杀掉当前进程）
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "重启中... 2 秒后刷新页面")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		cmd := exec.Command("sh", "-c", "sleep 1; /etc/init.d/oneshare restart >/dev/null 2>&1")
		if err := cmd.Start(); err != nil {
			logger.Printf("webui restart 失败: %v", err)
		}
		go func() { _ = cmd.Wait() }()
	})

	mux.HandleFunc("/api/export", func(w http.ResponseWriter, r *http.Request) {
		tmp, err := os.CreateTemp("", "oneshare-diag-*.zip")
		if err != nil {
			http.Error(w, "创建临时文件失败: "+err.Error(), http.StatusInternalServerError)
			return
		}
		tmp.Close()
		defer os.Remove(tmp.Name())
		if _, err := exportDiag(configPath, tmp.Name()); err != nil {
			http.Error(w, "导出失败: "+err.Error(), http.StatusInternalServerError)
			return
		}
		name := "oneshare-diag-" + time.Now().Format("20060102-150405") + ".zip"
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		http.ServeFile(w, r, tmp.Name())
	})

	ln, err := net.Listen("tcp", "0.0.0.0:18090")
	if err != nil {
		logger.Printf("管理页监听 :18090 失败: %v", err)
		return
	}
	logger.Printf("OneNetShare 管理页: http://<本机IP>:18090/")
	go func() {
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		if serr := srv.Serve(ln); serr != nil {
			logger.Printf("管理页服务结束: %v", serr)
		}
	}()
}

// readLogTail 返回日志文件尾部 maxLines 行。
func readLogTail(configPath string, maxLines int) string {
	path := ""
	if cfg, err := loadCfgForDiag(configPath); err == nil && cfg.Log.File != "" {
		path = cfg.Log.File
	}
	if path == "" {
		for _, p := range []string{"/tmp/oneshare.log", "oneshare.log", "proxy.log"} {
			if _, err := os.Stat(p); err == nil {
				path = p
				break
			}
		}
	}
	if path == "" {
		return "（未找到日志文件）"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("（读取日志失败: %v）", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

// updateConfigFromForm 用表单字段更新 config.json（auth 账号密码 + DNS 上游）。
func updateConfigFromForm(configPath string, r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return err
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return err
	}
	if auth, ok := root["auth"].(map[string]any); ok {
		if u := strings.TrimSpace(r.FormValue("username")); u != "" {
			auth["username"] = u
			auth["enabled"] = true
		}
		if p := r.FormValue("password"); p != "" {
			auth["password"] = p
			auth["enabled"] = true
		}
		if r.FormValue("auth_enabled") == "1" {
			auth["enabled"] = true
		} else if r.FormValue("auth_enabled") == "0" {
			auth["enabled"] = false
		}
		if pv := strings.TrimSpace(r.FormValue("provider")); pv != "" {
			auth["provider"] = pv
		}
	}
	if dnsList := strings.TrimSpace(r.FormValue("dns_upstreams")); dnsList != "" {
		var servers []string
		for _, s := range strings.Split(dnsList, ",") {
			if s = strings.TrimSpace(s); s != "" {
				servers = append(servers, s)
			}
		}
		if df, ok := root["deviceforge"].(map[string]any); ok {
			if dns, ok := df["dns"].(map[string]any); ok && len(servers) > 0 {
				dns["upstream_servers"] = servers
			}
		}
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	// 原子写：临时文件 + rename
	tmp := filepath.Join(filepath.Dir(configPath), ".config.json.tmp")
	if err := os.WriteFile(tmp, append(out, '\n'), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, configPath)
}

const webUIHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>OneNetShare 管理</title>
<style>
body{font-family:system-ui,-apple-system,"Segoe UI",sans-serif;margin:0;background:#f2f4f7;color:#222}
header{background:#1b6ec2;color:#fff;padding:14px 20px;font-size:18px;font-weight:600}
main{max-width:980px;margin:18px auto;padding:0 14px}
.card{background:#fff;border-radius:8px;padding:14px 16px;margin-bottom:14px;box-shadow:0 1px 3px rgba(0,0,0,.08)}
h3{margin:0 0 10px;font-size:15px}
pre{white-space:pre-wrap;word-break:break-word;background:#f7f8fa;border:1px solid #e5e7eb;border-radius:6px;padding:10px;font-size:12px;max-height:360px;overflow:auto;margin:0}
button{background:#1b6ec2;color:#fff;border:0;border-radius:6px;padding:8px 14px;font-size:13px;cursor:pointer;margin-right:8px}
button.gray{background:#6b7280}button:active{transform:translateY(1px)}
label{display:block;font-size:13px;margin:8px 0 3px;color:#374151}
input[type=text],input[type=password]{width:100%;box-sizing:border-box;padding:7px 9px;border:1px solid #d1d5db;border-radius:6px;font-size:13px}
.row{display:flex;gap:12px;flex-wrap:wrap}.row>div{flex:1;min-width:200px}
.msg{font-size:12px;color:#059669;margin-top:6px}
.badge{display:inline-block;font-size:12px;font-weight:600;padding:2px 9px;border-radius:10px;margin-left:8px;vertical-align:middle;background:#e5e7eb;color:#374151}
.badge.ok{background:#d1fae5;color:#065f46}.badge.warn{background:#fef3c7;color:#92400e}.badge.fail{background:#fee2e2;color:#991b1b}
#auth_detail{font-size:13px;line-height:1.6;white-space:pre-wrap;word-break:break-word}
</style></head><body>
<header>OneNetShare 透明代理 + 防检测</header>
<main>
<div class="card"><h3>操作</h3>
<button onclick="refresh()">刷新</button>
<button onclick="restart()">重启服务</button>
<button class="gray" onclick="location.href='/api/export'">导出诊断包 (zip)</button>
<span id="msg" class="msg"></span>
</div>
<div class="card"><h3>自动登录状态<span id="auth_badge" class="badge">…</span></h3>
<div id="auth_detail">加载中...</div>
<pre id="auth_recent" style="margin-top:8px;max-height:150px;display:none"></pre>
</div>
<div class="card"><h3>健康检查</h3><pre id="health">加载中...</pre></div>
<div class="card"><h3>配置（自动登录 / DNS 上游）</h3>
<form onsubmit="return saveCfg()">
<div class="row">
<div><label>自动登录开关</label><select id="auth_enabled" style="width:100%;padding:7px;border:1px solid #d1d5db;border-radius:6px"><option value="1">启用</option><option value="0">关闭</option></select></div>
<div><label>运营商类型 (provider)</label><input type="text" id="provider" placeholder="esurfing"></div>
</div>
<div class="row">
<div><label>账号 (username)</label><input type="text" id="username"></div>
<div><label>密码 (password，留空=不改)</label><input type="password" id="password" placeholder="留空则不修改"></div>
</div>
<div><label>DNS 上游（逗号分隔，默认 223.5.5.5,114.114.114.114）</label><input type="text" id="dns_upstreams" placeholder="223.5.5.5,114.114.114.114"></div>
<div style="margin-top:12px"><button type="submit">保存配置</button></div>
</form></div>
<div class="card"><h3>日志（尾部 200 行）</h3><pre id="log">加载中...</pre></div>
<div class="card"><h3>当前配置（脱敏）</h3><pre id="cfg">加载中...</pre></div>
</main>
<script>
const $=id=>document.getElementById(id);
async function refresh(){
  try{
    const [h,l,c]=await Promise.all([fetch('/api/health').then(r=>r.text()),fetch('/api/log').then(r=>r.text()),fetch('/api/config').then(r=>r.text())]);
    $('health').textContent=h;$('log').textContent=l;$('cfg').textContent=c;
    const g=await fetch('/api/config/get').then(r=>r.json());
    $('auth_enabled').value=g.auth_enabled?'1':'0';$('provider').value=g.provider||'';
    $('username').value=g.username||'';$('dns_upstreams').value=(g.dns_upstreams||[]).join(',');
  }catch(e){$('health').textContent='加载失败: '+e}
}
const ts=x=>(!x||String(x).indexOf('0001-')===0)?'':new Date(x).toLocaleString();
async function refreshAuth(){
  try{
    const a=await fetch('/api/auth').then(r=>r.json());
    const badge=$('auth_badge');
    if(!a.available){badge.textContent='未知';badge.className='badge';$('auth_detail').textContent='未找到自动登录状态（proxy 未运行？）';$('auth_recent').style.display='none';return;}
    const v=a.verdict||{},s=a.snapshot||{};
    badge.textContent=v.label||'未知';badge.className='badge '+(v.ok?'ok':(v.fail?'fail':'warn'));
    const L=[];
    L.push('判定: '+(v.detail||''));
    L.push('阶段: '+(s.phase||'-')+'    本机已登录: '+(s.logged_in?'是':'否')+(s.user_ip?('    user_ip: '+s.user_ip):''));
    if(ts(s.last_auth_success)) L.push('最近登录成功: '+ts(s.last_auth_success));
    if(ts(s.last_auth_attempt)) L.push('最近尝试登录: '+ts(s.last_auth_attempt)+'    (尝试 '+s.auth_attempts+' 次 / 成功 '+s.auth_successes+' 次 / 失败 '+s.auth_failures+' 次)');
    if(ts(s.last_heartbeat)) L.push('最近心跳: '+ts(s.last_heartbeat)+(s.heartbeat_interval?('  间隔 '+s.heartbeat_interval+'s'):'')+(s.heartbeat_fails?('  连续失败 '+s.heartbeat_fails+' 次'):''));
    if(s.last_auth_error) L.push('最近登录错误: '+s.last_auth_error+(ts(s.last_auth_error_at)?('  @ '+ts(s.last_auth_error_at)):''));
    if(s.last_heartbeat_error) L.push('最近心跳错误: '+s.last_heartbeat_error);
    $('auth_detail').textContent=L.join('\n');
    const rec=(s.recent||[]).slice().reverse();
    if(rec.length){$('auth_recent').style.display='block';$('auth_recent').textContent=rec.join('\n');}else{$('auth_recent').style.display='none';}
  }catch(e){$('auth_detail').textContent='加载自动登录状态失败: '+e;}
}
async function saveCfg(){
  const body=new URLSearchParams({auth_enabled:$('auth_enabled').value,provider:$('provider').value,username:$('username').value,password:$('password').value,dns_upstreams:$('dns_upstreams').value});
  const r=await fetch('/api/config',{method:'POST',body});
  $('msg').textContent=await r.text();$('password').value='';
  setTimeout(refresh,300);return false;
}
async function restart(){
  $('msg').textContent='重启中...';
  $('msg').textContent=await fetch('/api/restart',{method:'POST'}).then(r=>r.text());
  setTimeout(()=>{refresh();$('msg').textContent=''},3000);
}
refresh();refreshAuth();
setInterval(refreshAuth,5000);
</script></body></html>
`
