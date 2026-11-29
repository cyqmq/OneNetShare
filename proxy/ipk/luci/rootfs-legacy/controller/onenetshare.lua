module("luci.controller.onenetshare", package.seeall)

local jsonc = require "luci.jsonc"
local util = require "luci.util"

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
    ["campus-auth-prepare"] = true,
    ["campus-auth-save"] = true,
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

local function save_credentials()
    local raw = luci.http.formvalue("accounts_json")
    local accounts

    if raw and raw ~= "" then
        local ok, parsed = pcall(jsonc.parse, raw)
        if not ok or type(parsed) ~= "table" or #parsed == 0 then
            return "账号 JSON 无效：必须是非空数组"
        end
        accounts = parsed
    else
        local username = luci.http.formvalue("username") or ""
        local password = luci.http.formvalue("password") or ""
        if username == "" or password == "" then
            return "请填写账号和密码，或提供账号 JSON"
        end
        accounts = {
            {
                username = username,
                password = password,
                channel = tonumber(luci.http.formvalue("channel")) or 1,
                mark = luci.http.formvalue("mark") or ""
            }
        }
    end

    local config = {
        enabled = true,
        web_external_acc = false,
        log_lv = 4,
        log_dir = "./",
        conn_timeout = 10,
        op_timeout = 15,
        web_port = 8888,
        probe_hosts = {
            { host = "connectivitycheck.platform.hicloud.com", ips = { "183.61.185.93", "125.88.255.53" } },
            { host = "connect.rom.miui.com", ips = { "202.69.4.32", "220.181.104.183" } }
        },
        accounts = accounts
    }

    run("campus-auth-prepare")
    local path = "/var/run/onenetshare/campus-auth/credentials.json"
    local file = io.open(path, "w")
    if not file then return "无法写入临时凭据文件" end
    file:write(jsonc.stringify(config, true))
    file:close()
    util.exec("chmod 0600 " .. path .. " >/dev/null 2>&1")
    local output = run("campus-auth-save")
    os.remove(path)

    if luci.http.formvalue("enable") == "1" then
        util.exec("uci -q set hotspot-proxy.campus_auth.enabled=1 && uci commit hotspot-proxy >/dev/null 2>&1")
    end
    return output
end

function action_campus()
    local action = luci.http.formvalue("action")
    local output = ""
    if action == "campus-auth-save" then
        output = save_credentials()
    elseif action and ACTIONS[action] then
        output = run(action)
    end

    luci.template.render("onenetshare/campus", {
        recognition = run("recognition"),
        auth_status = run("campus-auth-status"),
        auth_output = output,
        action = action or ""
    })
end
