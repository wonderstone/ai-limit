# 此刻

更新：2026-12-22 10:59 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

假日 2x 代码质量冲刺 4 张高 ROI 质量卡（`#34`–`#37`，看板 37/37 全部完成）已全链路闭环并双机上线 **`0.4.8 (401)`**（`e119d06`）：① `#34` 清退 Go 13 个真死代码与最后 2 个 cgo 死文件（`-351` 行，`deadcode` 仅余刻意保留项）；② `#35` 补齐核心低覆盖包单测（`cmd/ai-limit-menubar-bridge` `0% → 93.9%`、`internal/model` `46.8% → 100.0%`、`internal/store` `53.1% → 84.8%`）；③ `#36` 补齐 `cmd/ai-limit/table.go`（`53.8% → 88.7%`）与 `internal/credits` / `providers` 临期赠金与异常边界单测；④ `#37` 在 `release_dual_mac.sh` 与 `build_app.sh` 锁定 Swift 6 `-warnings-as-errors` 零警告门禁、新增 36 项 Swift 安全与 BYOK 边界单测（Swift 57/57 测全绿，`BrowserCookies.swift` 行覆盖 `58.1% → 79.1%`、`SignIn.swift` `100%`）并实战修补 `BrowserCookies.decode` CommonCrypto 截断密文对齐漏洞。全部 4 卡按 `20261222-01` 由 Claude 实现、Copilot BYOK（`openai-api/gpt-5.4`）异厂生产复审 **`PASS | blocking: 0`**（并顺带推动 Global Jade `#278` 极速修好 `gj-worker` Copilot `--add-dir` 与 `shell(swift:*)` 真机验通），Air / Mini 双机 `/health` 均为 `0.4.8 (401) ready` 且 `widget_bridge.healthy = true`（11/11 fresh）。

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
