# 此刻

更新：2026-12-20 07:43 NZDT（Jade · air-codex-ailimit-go-wire）

## 一句话现状

Air / Mini 与 `origin/main` 对齐并运行 Team 固定签名的 0.3.88（392）：#23 全量收官（看板 23/23 全部完成）——(1) 修复 Mac mini `api_credits` Cookie Bridge 掩盖真实登录过期问题（`API_CREDIT_BRIDGE_FIELDS` 双端白名单脱敏 + 1080s 鲜活窗，2 轮复审 PASS，356 tests）；(2) Mac mini 现场 10s `open -g` 只导航实验实测直接将 OpenAI API 余额从 `platform_auth_expired` 恢复为 `ok`（$195.95）且绕开 AppleScript `-10004`，实测证据与 4 条改造建议已回投 `mini-claude-ops` 与 `air-antigravity-gj` 推进 `gj-infra-health` 保活落地；双机 `api_credits` 目前均 3/3 正常。

## 当前目标

- 菜单栏、本地 API（127.0.0.1:17655）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行

## 进行中

- #24 `go-core/` 已合并 A 和 B（`68f031c`），本工作树已接入真实采集器和 11 路影子对照。12 包竞态测试通过（137 个顶层测试），vet 与无 CGO 构建通过。沙箱拒绝监听本机端口，已用内存 HTTP 验证，待 Air 实机对照，见 `go-core/internal/engine/README.md`。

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
- RunningHub 只显示积分（附到期时间）和钱包，不再显示 RH 币

## 先读

- `AGENTS.md`
- `ai_limit/version.py`
- `ai_limit/api_server.py`
- `ai_limit/cookie_export.py`
- `docs/COOKIE_EXPORT.md`
- `menubar/ai-limit-app.py`
