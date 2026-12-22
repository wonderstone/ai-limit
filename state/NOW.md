# 此刻

更新：2026-12-22 16:03 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

C 路代码质量冲刺 `#39`–`#41` 已落地并随 `0.4.10 (403)` 准备双机发版（`fb3b7fb`，看板 41/41 全部完成）：① `#39` 加固 `menubar/Sources/AILimit/BrowserBridge.swift`（`Darwin.poll` 单调时钟有界超时 + 非阻塞写 + `F_SETNOSIGPIPE` + 父端多余 FD 关闭 + `SIGTERM`/`SIGKILL` 回收防僵尸 + `O_NOFOLLOW` 绑定读取），行覆盖 `0.0% → 65.9%`（6 测全绿）；② `#40` 补齐 `go-core/internal/engine`（`80.8% → 90.4%`）与 `go-core/internal/server`（`83.6% → 100.0%`）覆盖与 `-race` 并发压测，实战抓出并修复 `MenuBridge.Refresh` 并发下 14 处 DATA RACE 与私有 cookie 串号隐患；③ `#41` 消除 `menubar/Sources/AILimit/Presentation.swift` 每行 `DateFormatter` 分配，`Presentation.swift` 达 `99.05%`、`CookieExport.swift` 达 `77.53%`。三路 Claude 实现 + Copilot BYOK（OpenAI 赠金 gpt-5.4）首轮生产复审 **`PASS | blocking: 0`**，`ai-limit-gate` 5/5 + Go 14 包 `-race` + Swift 102 测（`-warnings-as-errors`，`816.0 / 850 pt`）全绿。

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
