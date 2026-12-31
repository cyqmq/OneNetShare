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
	"strconv"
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
		now := time.Now()
		if g := authGroup.Load(); g != nil {
			snap := g.Snapshot()
			resp = map[string]any{
				"available": true,
				"snapshot":  snap,
				"verdict":   snap.Verdict(now, authStaleAfter),
				"lines":     g.Lines(),
			}
		} else if snap, err := auth.LoadSnapshot(auth.DefaultStatePath()); err == nil && snap != nil {
			resp = map[string]any{"available": true, "snapshot": snap, "verdict": snap.Verdict(now, authStaleAfter)}
		}
		if d := multiDialer.Load(); d != nil {
			resp["multiline"] = d.Stats()
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	mux.HandleFunc("/api/multiline", func(w http.ResponseWriter, r *http.Request) {
		// 多线聚合状态：每条线路的 IP / 已登录 / 权重 / 连接数 / 流量统计
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		resp := map[string]any{"enabled": false}
		if d := multiDialer.Load(); d != nil {
			resp = map[string]any{"enabled": true, "stats": d.Stats(), "summary": d.Summary()}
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
		type lineView struct {
			Name          string `json:"name"`
			BindInterface string `json:"bind_interface"`
			Username      string `json:"username"`
			PasswordSet   bool   `json:"password_set"`
			Weight        int    `json:"weight"`
		}
		lineViews := make([]lineView, 0, len(cfg.Auth.Lines))
		for _, l := range cfg.Auth.Lines {
			lineViews = append(lineViews, lineView{
				Name:          l.Name,
				BindInterface: l.BindInterface,
				Username:      l.Username,
				PasswordSet:   l.Password != "",
				Weight:        l.Weight,
			})
		}
		resp := map[string]any{
			"auth_enabled":       cfg.Auth.Enabled,
			"provider":           cfg.Auth.Provider,
			"username":           cfg.Auth.Username,
			"password_set":       cfg.Auth.Password != "",
			"dns_upstreams":      cfg.DeviceForge.DNS.UpstreamServers,
			"dns_enabled":        cfg.DeviceForge.DNS.Enabled,
			"deviceforge":        cfg.DeviceForge.Enabled,
			"mode":               cfg.Mode,
			"ttl_enabled":        cfg.TUN.TTL,
			"multiline_enabled":  cfg.Multiline.Enabled,
			"setup_macvlan":      cfg.Multiline.SetupMacvlan,
			"parent_interface":   cfg.Multiline.ParentInterface,
			"virtual_interfaces": strings.Join(cfg.Multiline.VirtualInterfaces, ","),
			"macvlan_mode":       cfg.Multiline.MacvlanMode,
			"strategy":           cfg.Multiline.Strategy,
			"require_auth":       cfg.Multiline.IsRequireAuth(),
			"lines":              lineViews,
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
	// ---- 多线聚合配置（multiline + auth.lines[]）----
	if r.FormValue("multiline_present") == "1" {
		ml, _ := root["multiline"].(map[string]any)
		if ml == nil {
			ml = map[string]any{}
			root["multiline"] = ml
		}
		ml["enabled"] = r.FormValue("multiline_enabled") == "1"
		ml["setup_macvlan"] = r.FormValue("setup_macvlan") == "1"
		if v := strings.TrimSpace(r.FormValue("parent_interface")); v != "" {
			ml["parent_interface"] = v
		}
		var virt []string
		for _, s := range strings.Split(r.FormValue("virtual_interfaces"), ",") {
			if s = strings.TrimSpace(s); s != "" {
				virt = append(virt, s)
			}
		}
		if virt == nil {
			virt = []string{}
		}
		ml["virtual_interfaces"] = virt
		if v := strings.TrimSpace(r.FormValue("macvlan_mode")); v != "" {
			ml["macvlan_mode"] = v
		}
		if v := strings.TrimSpace(r.FormValue("strategy")); v != "" {
			ml["strategy"] = v
		}
		if r.FormValue("require_auth") == "1" {
			ml["require_auth"] = true
		} else {
			ml["require_auth"] = false
		}

		authMap, _ := root["auth"].(map[string]any)
		if authMap == nil {
			authMap = map[string]any{}
			root["auth"] = authMap
		}
		// 保留旧线路密码：按 名称|接口 任一匹配
		oldPass := map[string]string{}
		if oldLines, ok := authMap["lines"].([]any); ok {
			for _, it := range oldLines {
				if lm, ok := it.(map[string]any); ok {
					pw, _ := lm["password"].(string)
					if nm, _ := lm["name"].(string); nm != "" && pw != "" {
						oldPass["name:"+nm] = pw
					}
					if bi, _ := lm["bind_interface"].(string); bi != "" && pw != "" {
						oldPass["iface:"+bi] = pw
					}
				}
			}
		}
		lines := make([]any, 0)
		for _, raw := range strings.Split(r.FormValue("lines_text"), "\n") {
			raw = strings.TrimSpace(raw)
			if raw == "" || strings.HasPrefix(raw, "#") {
				continue
			}
			f := strings.Split(raw, "|")
			get := func(i int) string {
				if i < len(f) {
					return strings.TrimSpace(f[i])
				}
				return ""
			}
			obj := map[string]any{}
			name, iface, user, pass, weight := get(0), get(1), get(2), get(3), get(4)
			if name != "" {
				obj["name"] = name
			}
			if iface != "" {
				obj["bind_interface"] = iface
			}
			if user != "" {
				obj["username"] = user
			}
			// 占位符 *** 或留空 = 保留旧密码（按名称/接口匹配）
			if pass == "***" || pass == "" {
				if old := oldPass["name:"+name]; old != "" {
					pass = old
				} else if old := oldPass["iface:"+iface]; old != "" {
					pass = old
				} else {
					pass = ""
				}
			}
			if pass != "" {
				obj["password"] = pass
			}
			if weight != "" {
				if w, werr := strconv.Atoi(weight); werr == nil && w > 0 {
					if w > 100 {
						w = 100
					}
					obj["weight"] = w
				}
			}
			lines = append(lines, obj)
		}
		authMap["lines"] = lines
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
#auth_detail,#ml_detail{font-size:13px;line-height:1.6;white-space:pre-wrap;word-break:break-word}
table.ml{width:100%;border-collapse:collapse;font-size:12px}
table.ml th,table.ml td{border-bottom:1px solid #e5e7eb;padding:5px 6px;text-align:left;white-space:nowrap}
table.ml th{color:#6b7280;font-weight:600}
textarea{width:100%;box-sizing:border-box;padding:7px 9px;border:1px solid #d1d5db;border-radius:6px;font-size:12px;font-family:ui-monospace,Consolas,monospace}
select{width:100%;padding:7px;border:1px solid #d1d5db;border-radius:6px}
.hint{font-size:12px;color:#6b7280;margin-top:3px}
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
<div class="card"><h3>多线聚合（一账号多终端 / 多账号叠加）<span id="ml_badge" class="badge">…</span></h3>
<div id="ml_detail">加载中...</div>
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
<h4 style="margin:16px 0 4px;font-size:14px">多线聚合 / 多账号（macvlan 虚拟 WAN + 连接级负载均衡）</h4>
<div class="row">
<div><label>多线聚合开关</label><select id="multiline_enabled"><option value="1">启用</option><option value="0">关闭</option></select></div>
<div><label>自动创建 macvlan 虚拟 WAN</label><select id="setup_macvlan"><option value="1">自动（uci 写 network 并 reload）</option><option value="0">不自动（我手动建好接口）</option></select></div>
<div><label>仅使用已登录线路</label><select id="require_auth"><option value="1">是（推荐）</option><option value="0">否</option></select></div>
</div>
<div class="row">
<div><label>父 WAN 接口（物理口，如 eth0.2；留 wan 会自动解析默认路由设备）</label><input type="text" id="parent_interface" placeholder="wan"></div>
<div><label>虚拟 WAN 接口名（逗号分隔，如 wan2）</label><input type="text" id="virtual_interfaces" placeholder="wan2"></div>
<div><label>负载策略</label><input type="text" id="strategy" placeholder="weighted_rr"></div>
</div>
<input type="hidden" id="macvlan_mode" value="bridge">
<div style="margin-top:10px"><label>认证线路（每行一条：<code>名称|接口|账号|密码|权重</code>；接口填 <code>wan2</code> 表示虚拟 WAN，留空/wan 表示主 WAN；密码填 <code>***</code> 或留空=不修改；账号留空则继承上面顶层的账号密码，实现“一账号双终端”）</label>
<textarea id="lines_text" rows="4" placeholder="wan2|wan2|||1&#10;wan|wan|||1"></textarea>
<div class="hint">单线传统用法不用填；多线时每行一条线路，比如两条都继承顶层账号密码：<code>line1|||1</code> 与 <code>line2|wan2|||1</code>（名称|接口|账号|密码|权重，空字段保留竖线）。</div>
</div>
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
    $('multiline_enabled').value=g.multiline_enabled?'1':'0';$('setup_macvlan').value=g.setup_macvlan?'1':'0';
    $('require_auth').value=g.require_auth?'1':'0';$('parent_interface').value=g.parent_interface||'';
    $('virtual_interfaces').value=g.virtual_interfaces||'';$('macvlan_mode').value=g.macvlan_mode||'bridge';
    $('strategy').value=g.strategy||'weighted_rr';
    if(document.activeElement!==$('lines_text')){
      $('lines_text').value=(g.lines||[]).map(x=>[x.name||'',x.bind_interface||'',x.username||'',x.password_set?'***':'',x.weight||1].join('|')).join('\n');
    }
  }catch(e){$('health').textContent='加载失败: '+e}
}
function fmtBytes(n){n=Number(n||0);if(n<1024)return n+' B';if(n<1048576)return (n/1024).toFixed(1)+' KB';if(n<1073741824)return (n/1048576).toFixed(1)+' MB';return (n/1073741824).toFixed(2)+' GB';}
async function refreshMultiline(){
  try{
    const m=await fetch('/api/multiline').then(r=>r.json());
    const badge=$('ml_badge');
    if(!m.enabled){badge.textContent='未启用';badge.className='badge';$('ml_detail').textContent='config.multiline.enabled=false（单线出站）';return;}
    const st=m.stats||{},lines=st.lines||[];
    if(!lines.length){badge.textContent='未配置线路';badge.className='badge warn';$('ml_detail').textContent='没有解析到线路（检查 virtual_interfaces 或 auth.lines）';return;}
    const online=lines.filter(l=>l.online).length;
    badge.textContent=online+'/'+lines.length+' 线路在线';badge.className='badge '+(online===lines.length?'ok':(online>0?'warn':'fail'));
    let h='<table class="ml"><tr><th>线路</th><th>接口</th><th>权重</th><th>IPv4</th><th>登录</th><th>在线</th><th>连接</th><th>失败</th><th>活动</th><th>上行</th><th>下行</th><th>最近错误</th></tr>';
    for(const l of lines){
      const lg=l.logged_in===undefined||l.logged_in===null?'-':(l.logged_in?'是':'否');
      h+='<tr><td>'+(l.name||'')+'</td><td>'+(l.interface||'')+'</td><td>'+(l.weight||1)+'</td><td>'+(l.ipv4||'-')+'</td><td>'+lg+'</td><td>'+(l.online?'在线':'离线')+'</td><td>'+(l.conns||0)+'</td><td>'+(l.dial_fails||0)+'</td><td>'+(l.active||0)+'</td><td>'+fmtBytes(l.bytes_up)+'</td><td>'+fmtBytes(l.bytes_down)+'</td><td>'+(l.last_error||'')+'</td></tr>';
    }
    h+='</table><div class="hint" style="margin-top:6px">策略 '+(st.strategy||'')+'，仅已登录线路='+(st.require_auth?'是':'否')+'；更新于 '+ts(st.updated_at)+'。连接级轮询：多线程/多连接下载可叠加，单条 TCP 仍受单终端限速（20M）。</div>';
    $('ml_detail').innerHTML=h;
  }catch(e){$('ml_detail').textContent='加载多线状态失败: '+e;}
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
    const al=a.lines||[];
    if(al.length>1){
      L.push('---- 分线路状态 ----');
      for(const x of al){
        const vv=x.verdict||{},ss=x.snapshot||{};
        L.push((x.name||'')+(x.interface&&x.interface!==x.name?'('+x.interface+')':'')+' [w='+(x.weight||1)+']：'+(vv.label||ss.phase||'未知')+(ss.user_ip?('  IP '+ss.user_ip):''));
      }
    }
    $('auth_detail').textContent=L.join('\n');
    const rec=(s.recent||[]).slice().reverse();
    if(rec.length){$('auth_recent').style.display='block';$('auth_recent').textContent=rec.join('\n');}else{$('auth_recent').style.display='none';}
  }catch(e){$('auth_detail').textContent='加载自动登录状态失败: '+e;}
}
async function saveCfg(){
  const body=new URLSearchParams({auth_enabled:$('auth_enabled').value,provider:$('provider').value,username:$('username').value,password:$('password').value,dns_upstreams:$('dns_upstreams').value,
    multiline_present:'1',multiline_enabled:$('multiline_enabled').value,setup_macvlan:$('setup_macvlan').value,require_auth:$('require_auth').value,
    parent_interface:$('parent_interface').value,virtual_interfaces:$('virtual_interfaces').value,macvlan_mode:$('macvlan_mode').value||'bridge',
    strategy:$('strategy').value||'weighted_rr',lines_text:$('lines_text').value});
  const r=await fetch('/api/config',{method:'POST',body});
  $('msg').textContent=await r.text();$('password').value='';
  setTimeout(()=>{refresh();refreshAuth();refreshMultiline();},300);return false;
}
async function restart(){
  $('msg').textContent='重启中...';
  $('msg').textContent=await fetch('/api/restart',{method:'POST'}).then(r=>r.text());
  setTimeout(()=>{refresh();$('msg').textContent=''},3000);
}
refresh();refreshAuth();refreshMultiline();
setInterval(refreshAuth,5000);setInterval(refreshMultiline,5000);
</script></body></html>
`
