# 此刻

更新：2026-12-22 14:44 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

`#38` 已双机上线（`62058c7` / `0.4.9 (402)`，看板 38/38 全部完成）：① 新增 `ops-console` 路由快照漂移保护（`RoutingSummary.driftThreshold = 15.0`），当 `ai-limit` 60s 实时剩余与 5 分钟 `ops-console` 快照偏差 `≥15%`（如刚重置 `1% → 100%`）时，卡片角标改显 `路由同步中`、次级子桶显 `<label> · 同步中`、顶栏恢复 `主力 [auto→]<Name> (同步中)`，彻底消除「100% 卡片顶着 -4.6% 省用」打架；② `DashboardView.drawBlock` 按 section 收紧百分比环行留白（`54/26 → 38/22` 省出 20pt，保同区环竖直对齐），Mac mini `626pt` 保存窗宽下 `Claude + GPT · Weekly ↻ 12/28 14:57` 稳显不丢；③ 已把 Grok `1%` 烧完窗口 `+1.0%` 与 5 分钟滞后观察反馈给 `air-antigravity-gj`（`gjd-20261222T013714Z-fb9e01`）。Claude 实现 + Copilot BYOK（`openai-api/gpt-5.4`）首轮复审 **`PASS | blocking: 0`**，`ai-limit-gate` 5/5 + Go 14 包 `-race` + Swift 58 测 `-warnings-as-errors` 全绿，Air / Mini 双机 `/health` 均为 `0.4.9 (402) ready` 且 `widget_bridge.healthy = true`（11/11 fresh）。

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
