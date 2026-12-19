# 此刻

更新：2026-12-20 11:11 NZDT（Jade · air-codex-classic-menu）

## 一句话现状

`ac91001` 合入 Swift 6.2 / AppKit 原生菜单栏与纯 Go 1.25 后端。跟踪的 Python 文件为 0。菜单栏以本地只读 API 为主，已安装的 App 通过签名辅助进程生成兼容浏览器快照，保留三项 API 余额、按源观测时间、官网读数及白名单 Cookie 导出。

当前候选为 `feat/24-swift-classic-nsmenu` 的 `menubar/dist/ai-limit.app` 0.4.0（393），已通过 AirM4 构建、Apple Team 签名和严格校验。原生菜单恢复经典状态栏图标与分区额度行，Claude 档位用匹配组织的 CLI 元数据区分 Max 和 Ultra。Go 竞态测试和 Swift 测试通过，安装态切换留待发版。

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
