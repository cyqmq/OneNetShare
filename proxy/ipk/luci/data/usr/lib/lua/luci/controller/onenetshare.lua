module("luci.controller.onenetshare", package.seeall)

local ACTIONS = {
    start = "/etc/init.d/hotspot-proxy start",
    stop = "/etc/init.d/hotspot-proxy stop",
    restart = "/etc/init.d/hotspot-proxy restart",
    rules = "sh /usr/lib/onenetshare/setup-openwrt.sh rules-only",
    tun = "sh /usr/lib/onenetshare/setup-capture.sh tun install",
    tproxy = "sh /usr/lib/onenetshare/setup-capture.sh tproxy install",
    redirect = "sh /usr/lib/onenetshare/setup-capture.sh redirect install",
    clear = "PACKAGE_MANAGED=1 sh /usr/lib/onenetshare/setup-openwrt.sh uninstall && PACKAGE_MANAGED=1 sh /usr/lib/onenetshare/setup-capture.sh tun uninstall",
    counters = "sh /usr/lib/onenetshare/setup-openwrt.sh reset-counters"
}

local function run(command)
    local handle = io.popen(command .. " 2>&1")
    local output = handle and handle:read("*a") or ""
    if handle then handle:close() end
    return output
end

function action_status()
    local action = luci.http.formvalue("action")
    local output = ""
    if action and ACTIONS[action] then output = run(ACTIONS[action]) end

    luci.template.render("onenetshare/status", {
        output = output,
        action = action or "",
        process = run("ps | grep '[h]otspot-proxy' 2>/dev/null"),
        service = run("/etc/init.d/hotspot-proxy status 2>&1"),
        platform = run("sh /usr/lib/onenetshare/setup-openwrt.sh platform 2>&1"),
        capture = run("sh /usr/lib/onenetshare/setup-openwrt.sh status 2>&1"),
        api = run("command -v curl >/dev/null 2>&1 && curl -s http://127.0.0.1:18089/status 2>&1 || echo 'curl 未安装'"),
        log = run("logread 2>/dev/null | grep '[h]otspot-proxy' | tail -n 30")
    })
end
