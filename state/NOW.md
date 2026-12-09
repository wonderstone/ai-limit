# 此刻

更新：2026-12-09 21:45 NZDT（Jade · mini-claude-ai-limit-cookie-export）

## 一句话现状

Air / Mini 与 `origin/main` 对齐并发布 Team 固定签名的 0.3.77（381）：完成首轮联合自检全部红线内改良卡（#9–#12、#14–#15）——双机清理 ~6.5 GB 旧构建与一键发版脚本 `scripts/release_dual_mac.sh`、统一 Provider 状态契约（error_class / waiting_reset / needs_human / human_action）、菜单栏 Cookie Bridge 原子落盘并在 /health 暴露脱敏 widget_bridge、修复 Air LaunchAgent 缺 agy PATH、消除 `ai_limit/` 全部循环导入（2→0）与 11 个死函数、/v1/quota 接入 5s 短缓存快返（?fresh=1 穿透）。

## 当前目标

- 菜单栏和本地 API（127.0.0.1:17655）的各家额度读得准、刷新及时，并在 Air / Mini 两台保持一致

## 进行中

- `export-cookies` Cookie 导出器（InfoWeave yt-dlp 用，Tristan 12-09 批准）/ mini-claude-ai-limit-cookie-export / 代码与测试已在分支 `claude/sad-hopper-c79765`（`ai_limit/cookie_export.py`、`docs/COOKIE_EXPORT.md`）；下一步：主责总控复审合入并在 AirM4 发版，之后 Tristan 写配置并手动导出一次
- 首轮联合自检跨端复验（#9–#15） / mini-claude-ops / 下一步：在 Mac mini 真机核验 df、/v1/quota 统一契约与 widget_bridge 探针后结项

## 等你拍板

- 无（历史外部项已交回各自总控，需要人工登录项统一挂在「卡住」与 `state/IMPROVEMENTS.md`「等主人」）

## 卡住

- #13 需 Tristan 人工重登 2 处失效会话：AirM4 Chrome Default 打开 https://claude.ai/settings/usage 重登 Claude；Mac mini Chrome / Chrome Canary 打开 https://flow.google.com/ 重登 Google Flow（已挂入看板「等主人」）

## 最近决定

- **首轮每周联合自检圆桌完成（规则 20261209-08）**：与 mini-claude-ops 完成防锚定三步圆桌，敲定 7 张改良卡（#9–#15）并按 P0→P1→P2 自主推进、跨端复验
- **发版后自动统一推送并双机拉齐**：今后 ai-limit 升级发版并独立复审通过后，立刻统一推送 `origin/main` 并将 Air / Mini 双机代码与 Team 签名包拉齐，不再逐版停下等推送确认
- **数据源过期 / 登录态丢失归属铁律**：ai-limit 数据源过期与浏览器登录态丢失由 ai-limit 总控管到底并优先自主排查恢复；确需人工登录（needs_human）时直接告知 Tristan（写明主机、浏览器与页面），绝不把「请去登录」踢回给上报角色
- 窗口拖到笔记本屏不再跳回已由 Tristan 真机确认无问题并销项
- RunningHub 只显示积分（附到期时间）和钱包，不再显示 RH 币

## 先读

- `AGENTS.md`
- `ai_limit/version.py`
- `ai_limit/api_server.py`
- `menubar/ai-limit-app.py`
- `ai_limit/api_credits.py`
- `ai_limit/providers.py`
