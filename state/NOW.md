# 此刻

更新：2026-12-11 12:04 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

Air / Mini 与 `origin/main` 对齐并发布 Team 固定签名的 0.3.83（387）：在 0.3.82 Google Flow 被动 SSO + Mini api_credits Cookie Bridge 闭环（#19）基础上，新增 Codex 积分逐批到期读取与浮窗拆分展示（#20，经 2 轮独立生产复审 PASS，353 tests）——经 ChatGPT 只读接口拉取 `remaining_balance` 批次明细（含防解压炸弹上限与非致命降级），`providers.codex` 动态输出 `credits.batches` 与 `next_expiring_tranche`，浮窗按最早到期批次拆分展示并接入 48h 黄/24h 红提示与「需要注意」（看板 20/20 全部完成）。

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
