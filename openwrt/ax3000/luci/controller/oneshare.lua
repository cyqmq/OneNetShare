-- OneNetShare LuCI 控制器（OpenWrt 21.02 Lua LuCI；22.03+ 需 luci-compat）
-- 只加一个「服务 → OneNetShare」页面：显示运行状态 / 健康检查 / 最近日志 / 当前配置，
-- 并提供「重启服务」和「健康检查纯文本」两个入口。
module("luci.controller.oneshare", package.seeall)

local http = require "luci.http"
local sys = require "luci.sys"
local fs = require "nixio.fs"
local dispatcher = require "luci.dispatcher"
local template = require "luci.template"

local CFG = "/etc/oneshare/config.json"
local BIN = "/usr/bin/oneshare-proxy"

function index()
	if not fs.access(BIN) then
		return
	end
	entry({"admin", "services", "oneshare"}, call("action_page"), _("OneNetShare"), 60).leaf = true
	entry({"admin", "services", "oneshare", "restart"}, call("action_restart")).leaf = true
	entry({"admin", "services", "oneshare", "health"}, call("action_health")).leaf = true
end

function action_page()
	local health = sys.exec(BIN .. " -config " .. CFG .. " -health 2>&1") or ""
	local log = ""
	if fs.access("/tmp/oneshare.log") then
		log = sys.exec("tail -n 120 /tmp/oneshare.log 2>&1") or ""
	end
	local cfg = fs.readfile(CFG) or ""
	local svc = sys.exec("ps w 2>/dev/null | grep -v grep | grep oneshare-proxy | head -n 1 2>&1") or ""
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
	sys.call("/etc/init.d/oneshare restart >/dev/null 2>&1")
	http.redirect(dispatcher.build_url("admin/services/oneshare"))
end

function action_health()
	http.prepare_content("text/plain; charset=utf-8")
	http.write(sys.exec(BIN .. " -config " .. CFG .. " -health 2>&1") or "")
end
