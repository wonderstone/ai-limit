# 此刻

更新：2026-12-23 19:05 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

生产双机（AirM4 与 Mac mini）均运行 `0.4.13 (406)`（`33620d2`）稳定在线；本轮常备打磨 5 张卡（`#45`–`#49`）已全部在两条隔离分支完成实现、本地全量验证并通过 Codex `--readonly` 独立生产复审 `PASS | blocking: 0`，`main` 业务代码未动，现呈 Tristan 拍板合入并双机发版 `0.4.14 (407)`：`polish/standby-45-47`（`cbd9c28`，`#45` `scripts/release_dual_mac.sh`、`#46` `menubar/Sources/AILimit/Preferences.swift` 59.1%->88.2%、`#47` `go-core/cmd/ai-limitd/main.go` 66.7%->88.6%，Codex R2 PASS）与 `polish/standby-48-49`（`072d4ab`，`#48` `menubar/Sources/AILimit/AppController.swift` 0%->37.37%、`#49` `go-core/internal/providers/codex_batches_cache.go` + `go-core/internal/engine/engine.go` 账号维度缓存隔离，Codex R3 PASS）。

## 当前目标

- 菜单栏、本地 API（`127.0.0.1:17655`）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行；待 Tristan 拍板后合入两条已过审常备打磨分支并双机发版 `0.4.14 (407)`。

## 进行中

- 无

## 等你拍板

- `#45`–`#49`（隔离分支 `polish/standby-45-47` @ `cbd9c28` 与 `polish/standby-48-49` @ `072d4ab`，均已通过 Codex 独立生产复审 `PASS | blocking: 0`）：是否合入 `main` 并通过 `scripts/release_dual_mac.sh` 双机发版 `0.4.14 (407)`。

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
