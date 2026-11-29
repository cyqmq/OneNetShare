local m = Map("hotspot-proxy", "OneNetShare 运行配置", "配置 JSON 目录、日志、看门狗、探测目标与 Portal 白名单。")

local s = m:section(NamedSection, "config", "global", "服务参数")
s.anonymous = true

s:option(Flag, "enabled", "启用代理服务")
s:option(Value, "dir", "JSON 配置目录")
s:option(Value, "log_dir", "日志目录")
s:option(Flag, "watchdog", "启用看门狗")
s:option(Value, "watchdog_interval", "看门狗检查间隔（秒）")
s:option(Value, "probe_hosts", "探测目标（域名|IP1,IP2，空格分隔）")

local p = m:section(TypedSection, "portal", "Portal 白名单")
p.anonymous = true

p:option(Value, "primary_ip", "主 Portal IP")
p:option(Value, "secondary_ip", "备用 Portal IP")
p:option(Value, "ips", "额外 IP（逗号或空格分隔）")

local c = m:section(NamedSection, "campus_auth", "campus_auth", "校园网自动认证")
c.anonymous = true

c:option(Flag, "enabled", "启用校园网自动认证")
c:option(Value, "credential_file", "加密凭据文件")

return m
