# 此刻

更新：2026-12-21 10:21 NZDT（controller）

## 一句话现状

`#25` 已双机上线（`2066460`，`0.4.1 / 394`）：按量余额卡已恢复 RunningHub 积分到期时间常显（`即将到期 · 1月10日 03:28 / 11,477 积分`，缺 tranche 时回退 `points_next_expiry`），黄/红临期告警同步带日期，全量浮窗实测 `816 / 850 pt` 单屏零滚动（Codex 实现 + Claude 跨厂复审 PASS + 实图核验）；顺手修掉发版/安装脚本 3 处 `lipo -verify_arch` 参数倒置与 `install-api-agent.sh` 的 `launchctl bootout` 竞态，Air / Mini 双机 `/health` 均为 `0.4.1 (394) ready` 且 11/11 提供方全绿。

## 当前目标

- 菜单栏、本地 API（`127.0.0.1:17655`）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行；保留 `~/Library/LaunchAgents/*.python.bak` 观察 48h 后顺手清理。

## 进行中

- #27 [P1] 修复 Google 瞬态误报、RunningHub 超时吞余额 [go-core/internal/daemon/daemon.go,go-core/internal/providers/runninghub.go,go-core/internal/engine/]：版本：0.4.2。预期：daemon 瞬态不清空 prev 且 Gemini 正常时不反复刷 CRITICAL；RunningHub 可选到期拆短子超时回落缓存不吞主余额；google 瞬态错回落新鲜缓存；go test -race 全绿。进展：12-21 10:11 已定位 daemon.go prev 丢失与 runninghub.go:108 ctx.Err() 根因，派 Codex 隔离工作树并行修复。下一步：Codex 交回后跨厂独立复审，与 #28 合并发版 0.4.2 并双机真机复验。
- #28 [P1] 落地单入口纯 Go 自动化规则链硬门禁(20261219-04) [go-core/cmd/ai-limit-gate/,scripts/release_dual_mac.sh]：版本：0.4.2。预期：单入口 go run ./cmd/ai-limit-gate --repo .. fail-closed 拦 .py 回流、go-core 读 ops-console、Version/UserAgent 漂移、shell 语法与 lipo 倒置，接入 release_dual_mac.sh 且单测全绿。进展：12-21 10:21 Codex 实现 + Claude 跨厂复审 PASS(blocking:0) 已合入 main；首跑实测抓出并清掉 AirM4 隐藏 113MB .venv，5/5 门禁全绿。下一步：随 0.4.2 双机发版验证上线并结卡。此前：原下一步：Codex 交回后跨厂独立复审，与 #27 合并发版 0.4.2；12-21 10:11 响应 20261219-04 与 12-21 自检共识，派 Codex 在隔离工作树并行实现纯 Go 规则链硬门禁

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
