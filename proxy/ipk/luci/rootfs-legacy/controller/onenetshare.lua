module("luci.controller.onenetshare", package.seeall)

local ACTIONS = {
    start = true,
    stop = true,
    restart = true,
    probe = true,
    rules = true,
    tun = true,
    tproxy = true,
    redirect = true,
    clear = true,
    counters = true,
    ["watchdog-start"] = true,
    ["watchdog-stop"] = true,
    ["campus-auth-start"] = true,
    ["campus-auth-stop"] = true,
    ["campus-auth-restart"] = true,
    log = true
}

local function run(action)
    local handle = io.popen("/usr/lib/onenetshare/luci.sh " .. action .. " 2>&1")
    local output = handle and handle:read("*a") or ""
    if handle then handle:close() end
    return output
end

function index()
    local root = entry({"admin", "services", "onenetshare"}, call("action_status"), "OneNetShare", 80)
    root.dependent = true
    entry({"admin", "services", "onenetshare", "status"}, call("action_status"), "状态与操作", 10)
    entry({"admin", "services", "onenetshare", "campus"}, call("action_campus"), "校园网识别", 15)
    entry({"admin", "services", "onenetshare", "config"}, cbi("onenetshare/portal"), "运行配置", 20)
end

function action_status()
    local action = luci.http.formvalue("action")
    local output = ""
    if action and ACTIONS[action] then output = run(action) end

    luci.template.render("onenetshare/status", {
        output = output,
        action = action or "",
        status = run("status")
    })
end

function action_campus()
    local action = luci.http.formvalue("action")
    local output = ""
    if action and ACTIONS[action] then output = run(action) end

    luci.template.render("onenetshare/campus", {
        recognition = run("recognition"),
        auth_status = run("campus-auth-status"),
        auth_output = output,
        action = action or ""
    })
end
