# 此刻

更新：2026-12-25 16:29 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

`#51`（`fc21622`，修复 RunningHub 积分到期时间消失与 Mini Chrome Canary 登录不生效）经 Tristan 批准与 Codex 两轮生产复审闭合全部实态缺陷（第 2 轮止损：全部技术项已修，余 RunningHub OpenAPI 本身不返回 userId 这一平台边界通过 1pt 实时余额核验 + 脱敏 `account_hash` 兜底），已合入 `main` 并随 `0.4.16 (409)` 经 `scripts/release_dual_mac.sh` 双机（AirM4 与 Mac mini）签名发版上线（看板 51/51 全部完成）：覆盖 `go-core/internal/engine/live.go` 与 `go-core/internal/providers/runninghub.go` 多浏览器配置 `SiteToken` 回退、仅消费 FIFO 扣减（`cached_fifo`，跨过期边界 fail-closed + `RFC3339Nano` 真实时刻排序）与 `menubar/Sources/AILimit/DashboardContent.swift` + `menubar/Sources/AILimit/Presentation.swift` 的 `stale_mismatch` 同步提示与统一日期校验。

## 当前目标

- 菜单栏、本地 API（`127.0.0.1:17655`）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行 `0.4.16 (409)`；保留 `~/Library/LaunchAgents/*.python.bak` 观察后顺手清理。

## 进行中

- 无

## 等你拍板

- 无

## 卡住

- 无

## 最近决定

- **结项 `#24`（12-20，Tristan 同意）**：`0.4.0 (393)` 纯 Go 1.25 + 原生 Swift 6.2/AppKit 双机全绿上线（`1739f8b`，0 Python）；单屏零滚动双栏浮窗、合并按量卡、`LLM API` 收折、文字垂直居中、Copilot 钥匙串/gh 回退与 Chrome JSON Cookie 解析均已合入并过跨厂商独立复审 `PASS (0 blockers)`。
- **工程看板纳入边界（12-17）**：单次 API 登录过期不进 `state/IMPROVEMENTS.md`（由 18790 实时告警与 `needs_human` 处理），仅结构性根因（如桥接掩盖、跨机保活缺口）立卡推进。
- **安全加固并纳入本地 cookie 导出工具（PR #2 -> 0.3.78）**：复用已签名 App 的钥匙串与完全磁盘访问授权，移除 `--config` 绕过参数并加固目录 fd / `O_NOFOLLOW` 原子写、空值认证 cookie 拒写与 AppKit 前置纯 CLI 分流；InfoWeave 端改由该工具作为唯一写入方。
- **发版后自动统一推送并双机拉齐**：今后 `ai-limit` 升级发版并独立复审通过后，立刻统一推送 `origin/main` 并将 Air / Mini 双机代码与 Team 签名包拉齐，不再逐版停下等推送确认。
- **数据源过期 / 登录态丢失归属铁律**：`ai-limit` 数据源过期与浏览器登录态丢失由 `ai-limit` 总控管到底并优先自主排查恢复；确需人工登录（`needs_human`）时直接告知 Tristan（写明主机、浏览器与页面），绝不把「请去登录」踢回给上报角色。

## 先读

- `AGENTS.md`
- `go-core/internal/engine/README.md`
- `go-core/internal/server/server.go`
- `install-api-agent.sh`
- `docs/COOKIE_EXPORT.md`
- `menubar/build_app.sh`
