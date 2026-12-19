# 此刻

更新：2026-12-20 09:49 NZDT（Jade · air-codex-ai-limit-fix）

## 一句话现状

Air 的 `com.zhuchenxi.ai-limit-api` 正在运行 Go 版 `ai-limitd`。实查返回 12 路额度（9 路可用）和 3 路正常的菜单栏 API credit。Air 已安装的菜单栏 App 仍为内置 Python 的 0.3.88 版。

#24 的 Grok、Google Flow 字段与 Go 安装入口已合入 `main`（`04baf39`）。`feat/24-fix-codex-timeout-gemini-bridge` 已修复聚合额度接口的 Codex 超时与 Gemini 菜单栏回退，Go vet 和 12 个包的竞态测试均通过。

## 当前目标

- 菜单栏、本地 API（127.0.0.1:17655）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行

## 进行中

- 无

## 等你拍板

- 确认 Swift 菜单栏源码所在位置，或确认菜单栏独立保留现有安装。

## 卡住

- 本分支及当前远端分支均无 Swift 菜单栏源码。删除现有 Python 源码将导致菜单栏 App 无法在本分支重建。

## 最近决定

- **工程看板纳入边界（12-17）**：单次 API 登录过期不进 `state/IMPROVEMENTS.md`（由 18790 实时告警与 `needs_human` 处理），仅结构性根因（如桥接掩盖、跨机保活缺口）立卡推进
- **安全加固并纳入本地 cookie 导出工具（PR #2 -> 0.3.78）**：复用已签名 ai-limit.app 的钥匙串与完全磁盘访问授权，移除 `--config` 绕过参数并加固目录 fd / O_NOFOLLOW 原子写、空值认证 cookie 拒写与 AppKit 前置纯 CLI 分流；InfoWeave 端改由该工具作为唯一写入方
- **首轮每周联合自检圆桌圆满结案（规则 20261209-08）**：#9–#15 全部落地并经 mini-claude-ops 真机复验 PASS
- **发版后自动统一推送并双机拉齐**：今后 ai-limit 升级发版并独立复审通过后，立刻统一推送 `origin/main` 并将 Air / Mini 双机代码与 Team 签名包拉齐，不再逐版停下等推送确认
- **数据源过期 / 登录态丢失归属铁律**：ai-limit 数据源过期与浏览器登录态丢失由 ai-limit 总控管到底并优先自主排查恢复；确需人工登录（needs_human）时直接告知 Tristan（写明主机、浏览器与页面），绝不把「请去登录」踢回给上报角色

## 先读

- `AGENTS.md`
- `go-core/internal/engine/README.md`
- `go-core/internal/server/server.go`
- `install-api-agent.sh`
- `docs/COOKIE_EXPORT.md`
- `menubar/ai-limit-app.py`
