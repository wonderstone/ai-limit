# 此刻

更新：2026-11-29 00:24 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

已由 `air-antigravity-ai-limit` 接手 Mini 交接的 `0.3.69 (373)` 补丁，并在 AirM4 准备 `0.3.70 (374)` 候选：浮窗与关于菜单补齐版本号显示，Gemini App / Cloudflare / Google AI Studio 遇错改为展示明确读取状态而不再静默消失。待 Tristan 确认后提交推送并同步双机安装。

## 当前目标

- 菜单栏和本地 API（`127.0.0.1:17655`）的各家额度读得准、刷新及时，并在 Air / Mini 两台保持一致

## 进行中

- `0.3.70 (374)` 候选（含 `0.3.69` 官网读数扩展、界面版本号、Gemini App/Cloudflare/AI Studio 报错可见性修复） / `air-antigravity-ai-limit` / 下一步：完成测试与独立复审后请 Tristan 确认推送与双机安装
- 窗口拖到笔记本屏后不再跳回（0.3.56 已修） / 用户 / 下一步：用户实际拖一次确认

## 等你拍板

- 是否提交推送 `0.3.70 (374)` 并同步安装到 AirM4 与 Mac mini（以及是否在 Mini 两个 Chrome 配置启用 `browser/page-refresh` 扩展）
- Mini 上 AIX `feat/venice-provider`（`c39c3d4e4`、`742cf1df5`）未推送也未安装，是否安装
- 之前误打印过的 Venice key 何时更换（用户说过稍后再换）

## 卡住

- Mini 端 Chrome/钥匙串读取限制（Gemini App `authorization denied`、Google AI Studio `google_credit_cookie_unavailable`、Cloudflare Canary `HTTP 403`）需在 Mini 本机确认浏览器登录态或钥匙串权限；Google AI Ultra 已恢复活跃，5 笔开发者月度赠金已领齐（NZ$142.40，2027-04-07 起到期），预付款 NZ$10.00 有意未纳入购买余额解析

## 最近决定

- 本轮由 `air-antigravity-ai-limit` 接手 `0.3.69` 收口、补界面版本号与修复信息缺失；Mini `mini-codex-ai-limit` 已停改并交接校验补丁
- 不经用户同意不推送、不开 PR
- 按 Astra 总控流程：派工前精简 TaskGraph，按实时目录选择 Sol/Terra Worker 与推理强度，记录 internal/external 通道，独立复审后最终验收
- 0.3.57 是另一会话的 Claude 浏览器配置修复；OpenAI 额度读取修复归入 0.3.58
- RunningHub 只显示积分（附到期时间）和钱包，不再显示 RH 币

## 先读

- `README.md`
- `ai_limit/version.py`
- `menubar/ai-limit-app.py`
- `ai_limit/openai_platform.py`
- `ai_limit/api_credits.py`
- `ai_limit/providers.py`
