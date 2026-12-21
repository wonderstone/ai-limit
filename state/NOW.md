# 此刻

更新：2026-12-22 09:14 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

`#31` 已双机上线（`29af16d` / `0.4.5 (398)`，看板 31/31 全部完成）：响应主人反馈并完成全厂商 live `/v1/quota` 漏显审计，一次性修复 4 处 UI 漏显/丢弃——① Claude 与 OpenAI API 赠金/购金行内显示 `YYYY-MM-DD` 到期日（单批零增高、多批/部分覆盖或黄红临期自动出 `即将到期` 行，且严格隔离赠金/购金不误归属）；② Google AI Studio 与 Codex 到期日统一带年份 `YYYY-MM-DD`（消除跨年歧义并修复 Codex 英文行 `161.1pt > 159pt` 丢日期）；③ `DashboardView.drawRow` 增加 `MM/dd HH:mm` 紧凑回退（修复 Antigravity `Claude + GPT · Weekly` 中英文 `200.2pt/207.1pt > 185pt` 静默丢重置时间，tooltip 保留完整时间）；④ 明细弹窗补齐单批到期与多批次上限展示。经 Claude 跨厂三轮独立生产复审 `PASS | blocking: 0`（揪出并闭环 `promoFallback` 误归属与时钟单测两处真缺陷）、`ai-limit-gate` 5/5 + Go 13 包 `-race` + Swift 19 测全绿，Air / Mini 双机 `/health` 均为 `0.4.5 (398) ready` 且 `widget_bridge.healthy = true`（11/11 fresh）。

## 当前目标

- 菜单栏、本地 API（`127.0.0.1:17655`）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行；保留 `~/Library/LaunchAgents/*.python.bak` 观察 48h 后顺手清理。

## 进行中

- 无

## 等你拍板

- 无

## 卡住

- 无

## 最近决定

- **结项 `#24`（12-20，Tristan 同意）**：`0.4.0 (393)` 纯 Go 1.25 + 原生 Swift 6.2/AppKit 双机全绿上线（`1739f8b`，0 Python）；单屏零滚动双栏浮窗、合并按量卡、`LLM API` 收折、文字垂直居中、Copilot 钥匙串/gh 回退与 Chrome JSON Cookie 解析均已合入并过跨厂商独立复审 `PASS (0 blockers)`。
- **工程看板纳入边界（12-17）**：单次 API 登录过期不进 `state/IMPROVEMENTS.md`（由 18790 实时告警与 `needs_human` 处理），仅结构性根因（如桥接掩盖、跨机保活缺口）立卡推进。
- **安全加固并纳入本地 cookie 导出工具（PR #2 -> 0.3.78）**：复用已签名 `ai-limit.app` 的钥匙串与完全磁盘访问授权，移除 `--config` 绕过参数并加固目录 fd / `O_NOFOLLOW` 原子写、空值认证 cookie 拒写与 AppKit 前置纯 CLI 分流；InfoWeave 端改由该工具作为唯一写入方。
- **发版后自动统一推送并双机拉齐**：今后 `ai-limit` 升级发版并独立复审通过后，立刻统一推送 `origin/main` 并将 Air / Mini 双机代码与 Team 签名包拉齐，不再逐版停下等推送确认。
- **数据源过期 / 登录态丢失归属铁律**：`ai-limit` 数据源过期与浏览器登录态丢失由 `ai-limit` 总控管到底并优先自主排查恢复；确需人工登录（`needs_human`）时直接告知 Tristan（写明主机、浏览器与页面），绝不把「请去登录」踢回给上报角色。

## 先读

- `AGENTS.md`
- `go-core/internal/engine/README.md`
- `go-core/internal/server/server.go`
- `install-api-agent.sh`
- `docs/COOKIE_EXPORT.md`
- `menubar/build_app.sh`
