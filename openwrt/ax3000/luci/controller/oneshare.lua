-- OneNetShare LuCI 控制器（OpenWrt 21.02 Lua LuCI；22.03+ 需 luci-compat）
-- 只加一个「服务 → OneNetShare」页面：显示运行状态 / 健康检查 / 最近日志 / 当前配置，
-- 并提供「重启服务」和「健康检查纯文本」两个入口。
--
-- 注意：本文件不使用 nixio（只用 Lua 标准库 io / os），且 index() 内不引用任何本文件的 local。
-- 原因：OpenWrt 21.02 LuCI 会把各控制器 index 函数 string.dump 成字节码缓存到
-- /tmp/luci-indexcache.*.lua，还原后 upvalue（模块 local，如 fs / file_exists / BIN）
-- 都会变成 nil，导致整个 LuCI 后台报 "attempt to index/call upvalue ... (a nil value)" 500。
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

-- ⚠️ 重要：OpenWrt 21.02 LuCI 的 dispatcher.createindex() 会把这个 index 函数用
-- string.dump() 序列化成字节码缓存到 /tmp/luci-indexcache.*.lua，下次请求直接
-- loadstring 还原并调用。字节码不会保存 upvalue 的值，还原后本文件顶部所有
-- local（BIN、file_exists、CFG 等 upvalue）都会变成 nil！
-- 所以 index() 里只能访问全局（entry / call / _ / io / require 等，由 dispatcher 的
-- scope 提供），绝不能引用本文件里的 local 变量或 local 函数。
-- 其余 action_* 函数由 dispatcher 通过 require(模块) 直接取，不走字节码缓存，可正常用 local。
function index()
	local f = io.open("/usr/bin/oneshare-proxy", "r")
	if not f then
		return
	end
	f:close()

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
