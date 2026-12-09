# 此刻

更新：2026-12-09 12:00 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

Air / Mini 与 `origin/main` 均已对齐并安装 Team 固定签名的 `0.3.76（380）`：修复 `/v1/quota` 挂死与 8s 抖动（每探针防重入 + 逾期快跳 + 15 分钟有界 stale 回退 + socket 超时/BrokenPipe 护栏）、新增 `google`/`gemini` 菜单栏观测回退与 Chrome TCC 权限错误码区分、修复 Copilot 凭据查找超时误报未登录、点「立即刷新」穿透 Google Flow / Gemini App 120s 缓存，并接入 18790 实时总控台任务看板。

## 当前目标

- 菜单栏和本地 API（`127.0.0.1:17655`）的各家额度读得准、刷新及时，并在 Air / Mini 两台保持一致

## 进行中

- 无（当前看板全部推进项均已闭环；详见 `state/IMPROVEMENTS.md` 与 `http://127.0.0.1:18790/`）

## 等你拍板

- （已全部收口并迁入任务看板 [IMPROVEMENTS.md](state/IMPROVEMENTS.md)；历史外部项如 AIX `feat/venice-provider` 归 AIX 总控、Venice key 更换由主人择机处理）

## 卡住

- `#13` 需 Tristan 人工重登 2 处失效会话：AirM4 Chrome Default 打开 `https://claude.ai/settings/usage` 重登 Claude；Mac mini Chrome / Chrome Canary 打开 `https://flow.google.com/` 重登 Google Flow（已挂入看板「等主人」）

## 最近决定

- **首轮每周联合自检圆桌完成（2026-12-09，`20261209-08`）**：与 `mini-claude-ops` 完成防锚定三步圆桌，敲定 7 张改良卡（`#9`–`#15`）并按 P0→P1→P2 自主推进、跨端复验
- **发版后自动统一推送并双机拉齐（Tristan 2026-12-09 定）**：今后 `ai-limit` 升级发版并独立复审通过后，立刻统一 `git push origin main` 并将 Air / Mini 双机代码与 Team 签名包拉齐，不再逐版停下等推送确认
- **数据源过期 / 登录态丢失归属铁律（Tristan 2026-12-08 23:32 定）**：`ai-limit` 数据源过期与浏览器登录态丢失由 `ai-limit 总控` 管到底并优先自主排查恢复；确需人工登录（`needs_human`）时，由 `ai-limit 总控` 直接告知 Tristan（离开模式开启时同步发 `notice` 到手机，写明主机、浏览器与页面），绝不把「请去登录」踢回给上报的 AIX 角色（如沈知微）；给上报方的回执只报一句状态
- 窗口拖到笔记本屏不再跳回（`0.3.56` 已修）已由 Tristan 2026-12-09 真机确认无问题并销项
- RunningHub 只显示积分（附到期时间）和钱包，不再显示 RH 币

## 先读

- `README.md`
- `ai_limit/version.py`
- `menubar/ai-limit-app.py`
- `ai_limit/openai_platform.py`
- `ai_limit/api_credits.py`
- `ai_limit/providers.py`
