local m = Map("hotspot-proxy", "OneNetShare Portal 配置", "设置 Portal 探测 IP，供拦截规则跳过白名单使用。")

local s = m:section(TypedSection, "portal", "Portal 白名单")
s.anonymous = true

s:option(Value, "primary_ip", "主 Portal IP")
s:option(Value, "secondary_ip", "备用 Portal IP")
s:option(Value, "ips", "额外 IP（逗号或空格分隔）")

return m
