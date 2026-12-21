# 此刻

更新：2026-12-21 19:00 NZDT（controller）

## 一句话现状

`#29` 已双机上线（`90522be` / `0.4.3 (396)`，看板 29/29 全部完成）：`RoutingSummary.swift` 补齐两处 UI 兜底——① `dashboardBadge` 在 `surplus_percent == nil`（如 Google 刚满血重置到 100%）时回退显示角色 + `remaining_percent`（`自动主力 · 100%` / `Auto primary · 100%`），不再吞徽章；② 顶部 `summary` 与卡片 `dashboardBadge` 共用 `eligibleDelegates` 过滤 `dispatch_only`，杜绝 Codex 同时出现在「委派」与「禁派」且保持 `委派#N` 顺位一致。经 Claude 跨厂独立复审 PASS、`ai-limit-gate` 5/5 + Go 13 包 `-race` + Swift 16 测全绿，Air / Mini 双机 `/health` 均为 `0.4.3 (396) ready` 且 `widget_bridge.healthy = true`。

## 当前目标

- 菜单栏、本地 API（`127.0.0.1:17655`）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行；保留 `~/Library/LaunchAgents/*.python.bak` 观察 48h 后顺手清理。

## 进行中

- #30 对齐 #263 Google Antigravity 双周子桶 0px UI 展示 [menubar/Sources/AILimit/RoutingSummary.swift,menubar/Sources/AILimit/DashboardContent.swift,menubar/Tests/AILimitTests/DashboardTests.swift,go-core/internal/model/model.go,go-core/internal/providers/client.go]：版本：0.4.4。预期：实测 live ops-console state.json：① 顶部条显示 Google/<active_bucket_label>；② Google 大标题角标带主桶名(兼容 idle_full/null surplus)；③ Antigravity 子标题右侧 0px 展示副桶节奏；旧快照零回归，Swift+Go+gate 全绿发 0.4.4。进展：12-21 19:00 收到 Tristan 放行(ff44ff)，已核对 live state.json 双桶实时结构，开始实现 RoutingSummary 与 DashboardContent 0px 对齐并补单测。下一步：本地提交后送 Claude 跨厂独立复审，通过即双机发版 0.4.4 并知会 air-antigravity-gj。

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
