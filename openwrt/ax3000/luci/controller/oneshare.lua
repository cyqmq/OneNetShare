-- OneNetShare LuCI 控制器（OpenWrt 21.02 Lua LuCI；22.03+ 需 luci-compat）
-- 只加一个「服务 → OneNetShare」页面：显示运行状态 / 健康检查 / 最近日志 / 当前配置，
-- 并提供「重启服务」和「健康检查纯文本」两个入口。
--
-- 注意：不使用 require "nixio.fs"。部分 21.02 / 定制固件的 nixio 未提供 fs 子模块
-- （fs 返回 nil），会让整个 LuCI 菜单加载时报
--   attempt to index upvalue 'fs' (a nil value)
-- 并导致 LuCI 后台所有页面 500。这里只用 Lua 标准库 io / os，彻底去掉 nixio 依赖。
module("luci.controller.oneshare", package.seeall)

local http = require "luci.http"
local dispatcher = require "luci.dispatcher"
local template = require "luci.template"

local CFG = "/etc/oneshare/config.json"
local BIN = "/usr/bin/oneshare-proxy"

local function file_exists(path)
	local f = io.open(path, "r")
	if f then
		f:close()
		return true
	end
	return false
end

local function read_file(path)
	local f = io.open(path, "r")
	if not f then
		return nil
	end
	local data = f:read("*a")
	f:close()
	return data
end

local function run(cmd)
	local p = io.popen(cmd, "r")
	if not p then
		return ""
	end
	local data = p:read("*a") or ""
	p:close()
	return data
end

function index()
	if not file_exists(BIN) then
		return
	end
	entry({"admin", "services", "oneshare"}, call("action_page"), _("OneNetShare"), 60).leaf = true
	entry({"admin", "services", "oneshare", "restart"}, call("action_restart")).leaf = true
	entry({"admin", "services", "oneshare", "health"}, call("action_health")).leaf = true
end

function action_page()
	local health = run(BIN .. " -config " .. CFG .. " -health 2>&1")
	local log = ""
	if file_exists("/tmp/oneshare.log") then
		log = run("tail -n 120 /tmp/oneshare.log 2>&1")
	end
	local cfg = read_file(CFG) or ""
	local svc = run("ps w 2>/dev/null | grep -v grep | grep oneshare-proxy | head -n 1 2>&1")
	local running
	if svc ~= "" then
		running = "运行中: " .. svc
	else
		running = "未运行（请点下方重启服务，或查看日志）"
	end
	template.render("oneshare", {
		health = health,
		log = log,
		cfg = cfg,
		running = running,
	})
end

function action_restart()
	os.execute("/etc/init.d/oneshare restart >/dev/null 2>&1")
	http.redirect(dispatcher.build_url("admin/services/oneshare"))
end

function action_health()
	http.prepare_content("text/plain; charset=utf-8")
	http.write(run(BIN .. " -config " .. CFG .. " -health 2>&1"))
end
