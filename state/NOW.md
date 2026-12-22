# 此刻

更新：2026-12-23 10:44 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

`#44`（Codex 点数批次间歇丢失修复，响应 `mini-claude-gj` `gjd-20261222T202204Z-dad4b3`）已获 Tristan 拍板放行并随 `0.4.13 (406)` 准备双机发版（`92c0b4e`，看板 44/44 全部完成）：① `go-core/cmd/ai-limit-menubar-bridge/main.go` 与 `go-core/internal/engine/live.go` 仅在后台 `menubar-bridge` 将 Codex 3 步请求链超时放宽至 `10s`（守住 `ai-limitd` 前台 `2s/5s` SLA）；② `go-core/internal/providers/codex.go` 与 `go-core/internal/providers/codex_batches_cache.go` 补齐 `codex-credit-batches-cache.json`（原子 `0600`、`6h` TTL、同 `account_id`、余额仅减 FIFO 扣减、`batches_source`/`batches_observed_at` 溯源、实时空/零清缓存与只读端内存水位、401/403 不掩盖、畸形/超 128 行防覆盖）；③ `go-core/internal/engine/widget.go` 与 `go-core/internal/engine/engine.go` 在全缓存及聚合拼装路径强制执行 6h 截断。Claude 实现 + Codex 3 轮生产复审（闭环全部同账号/6h/畸形阻塞，虚拟双账号水位隔离经 Tristan 拍板记入 backlog），`ai-limit-gate` 5/5 + Go 14 包 `-race` 全绿。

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
