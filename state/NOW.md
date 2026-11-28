# 此刻

更新：2026-11-29 00:35 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

Air / Mini 均已对齐 `main`（`3585603`）并安装运行 `0.3.70（374）`（App 与本地 API `/health` 均为 `0.3.70/374`，`/page-sync` 返回 `200`）；浮窗标题栏与关于菜单已显示版本号，Gemini App / Cloudflare / Google AI Studio 遇错显示准确读取状态而不再静默消失。

## 当前目标

- 菜单栏和本地 API（`127.0.0.1:17655`）的各家额度读得准、刷新及时，并在 Air / Mini 两台保持一致

## 进行中

- Mini 端 Chrome Safe Storage 钥匙串放行与登录态核验（恢复 Gemini App / Google AI Studio / Cloudflare 实时读数） / `mini-codex-ai-limit` + 用户 / 下一步：`mini-codex-ai-limit` 配合 Tristan 在 Mini 完成放行并回投核验结果
- 窗口拖到笔记本屏后不再跳回（0.3.56 已修） / 用户 / 下一步：用户实际拖一次确认

## 等你拍板

- 是否在 Mini 的两个 Chrome 配置加载 `browser/page-refresh` 扩展（用于 Grok/OpenAI 一键刷新真实账号验收）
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
