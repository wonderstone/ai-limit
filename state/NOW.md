# 此刻

更新：2026-12-09 21:52 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

Air / Mini 与 `origin/main` 对齐并发布 Team 固定签名的 0.3.78（382）：首轮联合自检全部 7 卡（#9–#15）经 mini-claude-ops Mac mini 真机复验 PASS 且双机全员恢复全绿（Air 11/11、Mini 12/12）；同时完成 Ops 2 条复验细节优化（Copilot 零配额子池 waiting_reset_buckets 与 Mini api_credits 权限边界免催登），并安全加固纳入 InfoWeave 本地 cookie 导出工具（`ai_limit/cookie_export.py` 与 `docs/COOKIE_EXPORT.md`，经 2 轮独立安全复审 PASS，看板 16/16 全部完成）。

## 当前目标

- 菜单栏、本地 API（127.0.0.1:17655）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行

## 进行中

- 无

## 等你拍板

- 无

## 卡住

- 无

## 最近决定

- **安全加固并纳入本地 cookie 导出工具（PR #2 -> 0.3.78）**：复用已签名 ai-limit.app 的钥匙串与完全磁盘访问授权，移除 `--config` 绕过参数并加固目录 fd / O_NOFOLLOW 原子写、空值认证 cookie 拒写与 AppKit 前置纯 CLI 分流；InfoWeave 端改由该工具作为唯一写入方
- **首轮每周联合自检圆桌圆满结案（规则 20261209-08）**：#9–#15 全部落地并经 mini-claude-ops 真机复验 PASS
- **发版后自动统一推送并双机拉齐**：今后 ai-limit 升级发版并独立复审通过后，立刻统一推送 `origin/main` 并将 Air / Mini 双机代码与 Team 签名包拉齐，不再逐版停下等推送确认
- **数据源过期 / 登录态丢失归属铁律**：ai-limit 数据源过期与浏览器登录态丢失由 ai-limit 总控管到底并优先自主排查恢复；确需人工登录（needs_human）时直接告知 Tristan（写明主机、浏览器与页面），绝不把「请去登录」踢回给上报角色
- RunningHub 只显示积分（附到期时间）和钱包，不再显示 RH 币

## 先读

- `AGENTS.md`
- `ai_limit/version.py`
- `ai_limit/api_server.py`
- `ai_limit/cookie_export.py`
- `docs/COOKIE_EXPORT.md`
- `menubar/ai-limit-app.py`
