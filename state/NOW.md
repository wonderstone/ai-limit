# 此刻

更新：2026-12-21 13:56 NZDT（controller）

## 一句话现状

12-21 每周联合自检（`20261209-08`）全部 3 张 P1 卡（`#26`、`#27`、`#28`）已闭环并随 **`0.4.2 / 395`**（`2852f67`）双机上线（看板 28/28 全部完成）：① 双机累计清零 ~383 MB 旧 Python 残留并补齐 `state/hygiene.json`；② 修复 `daemon.go` 瞬态清空基线与 Google 误报 `0%`（Air/Mini 实测均从 `Google=0%` 恢复为 `Google=74%`）、`runninghub.go` 只读缓存超时回退及 `engine.go` Google 瞬态 `widget`/lastGood 兜底；③ 落地纯 Go 单入口规则链硬门禁 `go-core/cmd/ai-limit-gate` 并接入 `scripts/release_dual_mac.sh`（5/5 全绿，30s 双机发版一把过）。Air 12/12、Mini 11/11 全绿，双机 `/health` 均为 `0.4.2 (395) ready` 且 `widget_bridge.healthy = true`。

## 当前目标

- 菜单栏、本地 API（`127.0.0.1:17655`）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行；保留 `~/Library/LaunchAgents/*.python.bak` 观察 48h 后顺手清理。

## 进行中

- #29 补 RoutingSummary 两处 UI 兜底（满血徽章+委派过滤禁派） [menubar/Sources/AILimit/RoutingSummary.swift,menubar/Tests/AILimitTests/DashboardTests.swift,go-core/internal/model/model.go,go-core/internal/providers/client.go]：版本：0.4.3。预期：实测 live state.json：google 无 surplus_percent 时显示「自动主力 · 100%」不吞徽章；顶部委派与卡片委派#N 过滤 dispatch_only 防 Codex 重复；Swift+Go+gate 全绿发 0.4.3。进展：12-21 13:56 已完成 RoutingSummary.swift 修复、单测与 0.4.3 版本递增，Swift 16 测 + ai-limit-gate 全绿，送 Claude 跨厂独立复审。下一步：Claude 复审通过后双机发版 0.4.3，回投 air-antigravity-gj 并结卡。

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
