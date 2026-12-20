# 此刻

更新：2026-12-20 15:05 NZDT（controller）

## 一句话现状

`#24` 已正式结项（`1739f8b`，`0.4.0 / 393`）：仓库实现 **0 Python**（`git ls-files '*.py' == 0`，63 个 `.py` 全退役），纯 Go 1.25 零外部依赖后端（`go-core/`）+ 原生 Swift 6.2/AppKit 菜单栏（`menubar/`，Apple Team `N86HJH9M97` 签名）已在 Air 与 Mac mini 双机稳定运行；Chrome 不带引号 JSON Cookie 解析已修复，Mac mini **11/11 全绿**（`Claude Ultra`、`Codex pro` 正常），Air/Mini `/health` 均为 `0.4.0 (393) ready` 且 `widget_bridge.healthy = true`。

## 当前目标

- 菜单栏、本地 API（`127.0.0.1:17655`）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行；保留 `~/Library/LaunchAgents/*.python.bak` 观察 48h 后顺手清理。

## 进行中

- #25 按量余额卡片恢复 RunningHub 积分到期时间提醒 [menubar/Sources/AILimit/DashboardContent.swift,menubar/Sources/AILimit/DashboardView.swift,menubar/Tests/AILimitTests/DashboardTests.swift,go-core/internal/model/model.go]：版本：0.4.1。预期：实测 /v1/quota/runninghub 真数据：按量余额 RunningHub 下方常显到期时间与即将到期积分（缺 tranche 回退 points_next_expiry，禁占位/normal 隐藏）；黄/红告警条带日期；浮窗仍单屏(<=850pt)居中、Swift+Go 全绿。进展：12-20 15:05 已定位 DashboardContent.balance 吞掉 metered 到期行，派 Codex 在独立工作树实现 0.4.1 并跑全测。下一步：Codex 交回后跨厂复审，合入 main 并双机发版 0.4.1。

## 等你拍板

- 无

## 卡住

- 无

## 最近决定

- **结项 `#24`（12-20，Tristan 同意）**：`0.4.0 (393)` 纯 Go 1.25 + 原生 Swift 6.2/AppKit 双机全绿上线（`1739f8b`，0 Python）；单屏零滚动双栏浮窗、合并按量卡、`LLM API` 收折、文字垂直居中、Copilot 钥匙串/gh 回退与 Chrome JSON Cookie 解析均已合入并过跨厂商独立复审 `PASS (0 blockers)`；`policies/service-registry-v1.json` 已移除退役的 `ai-limit-daemon-mini`。
- **工程看板纳入边界（12-17）**：单次 API 登录过期不进 `state/IMPROVEMENTS.md`（由 18790 实时告警与 `needs_human` 处理），仅结构性根因（如桥接掩盖、跨机保活缺口）立卡推进。
- **安全加固并纳入本地 cookie 导出工具（PR #2 -> 0.3.78）**：复用已签名 `ai-limit.app` 的钥匙串与完全磁盘访问授权，移除 `--config` 绕过参数并加固目录 fd / `O_NOFOLLOW` 原子写、空值认证 cookie 拒写与 AppKit 前置纯 CLI 分流；InfoWeave 端改由该工具作为唯一写入方。
- **首轮每周联合自检圆桌圆满结案（规则 20261209-08）**：`#9`–`#15` 全部落地并经 `mini-claude-ops` 真机复验 PASS。
- **发版后自动统一推送并双机拉齐**：今后 `ai-limit` 升级发版并独立复审通过后，立刻统一推送 `origin/main` 并将 Air / Mini 双机代码与 Team 签名包拉齐，不再逐版停下等推送确认。
- **数据源过期 / 登录态丢失归属铁律**：`ai-limit` 数据源过期与浏览器登录态丢失由 `ai-limit` 总控管到底并优先自主排查恢复；确需人工登录（`needs_human`）时直接告知 Tristan（写明主机、浏览器与页面），绝不把「请去登录」踢回给上报角色。

## 先读

- `AGENTS.md`
- `go-core/internal/engine/README.md`
- `go-core/internal/server/server.go`
- `install-api-agent.sh`
- `docs/COOKIE_EXPORT.md`
- `menubar/build_app.sh`
