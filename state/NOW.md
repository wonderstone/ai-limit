# 此刻

更新：2026-12-20 11:56 NZDT（Jade · air-claude-ai-limit-compact）

## 一句话现状

`ac91001` 合入 Swift 6.2 / AppKit 原生菜单栏与纯 Go 1.25 后端。跟踪的 Python 文件为 0。菜单栏以本地只读 API 为主，已安装的 App 通过签名辅助进程生成兼容浏览器快照，保留三项 API 余额、按源观测时间、官网读数及白名单 Cookie 导出。

`481eddb` 合入经典状态栏图标与分区额度行，以及使用匹配组织 CLI 元数据的 Claude Max / Ultra 档位识别。

`feat/24-swift-dashboard-parity` 已按 `1ad082e` 移植双栏额度面板。AppKit 测试覆盖家族分组、额度环及告警，0.4.0（393）分支候选在 AirM4 构建、Apple Team 签名及严格校验通过。

`feat/24-swift-menu-quick-login`：菜单下拉按 `1ad082e` 的项目与链接收紧（不再显示额度/余额行）；需要登录时，菜单顶部、浮窗对应区块与「需要注意」提供一键登录按钮。尚未合入 main、未发版安装。

`feat/24-swift-compact-zero-scroll`：浮窗收成一屏（按量余额合并为一张卡、LLM API 压成摘要条、OpenAI/Claude 本月消耗并入各自卡片、隐藏 DeepSeek 零余额币种、胶囊与行内文字垂直居中）。AirM4 上 `swift test`、构建、Team 签名与严格校验通过。尚未合入 main、未发版安装。

## 当前目标

- 菜单栏、本地 API（127.0.0.1:17655）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行

## 进行中

- 无

## 等你拍板

- 无

## 卡住

- 无

## 最近决定

- **工程看板纳入边界（12-17）**：单次 API 登录过期不进 `state/IMPROVEMENTS.md`（由 18790 实时告警与 `needs_human` 处理），仅结构性根因（如桥接掩盖、跨机保活缺口）立卡推进
- **安全加固并纳入本地 cookie 导出工具（PR #2 -> 0.3.78）**：复用已签名 ai-limit.app 的钥匙串与完全磁盘访问授权，移除 `--config` 绕过参数并加固目录 fd / O_NOFOLLOW 原子写、空值认证 cookie 拒写与 AppKit 前置纯 CLI 分流；InfoWeave 端改由该工具作为唯一写入方
- **首轮每周联合自检圆桌圆满结案（规则 20261209-08）**：#9–#15 全部落地并经 mini-claude-ops 真机复验 PASS
- **发版后自动统一推送并双机拉齐**：今后 ai-limit 升级发版并独立复审通过后，立刻统一推送 `origin/main` 并将 Air / Mini 双机代码与 Team 签名包拉齐，不再逐版停下等推送确认
- **数据源过期 / 登录态丢失归属铁律**：ai-limit 数据源过期与浏览器登录态丢失由 ai-limit 总控管到底并优先自主排查恢复；确需人工登录（needs_human）时直接告知 Tristan（写明主机、浏览器与页面），绝不把「请去登录」踢回给上报角色

## 先读

- `AGENTS.md`
- `go-core/internal/engine/README.md`
- `go-core/internal/server/server.go`
- `install-api-agent.sh`
- `docs/COOKIE_EXPORT.md`
- `menubar/build_app.sh`
