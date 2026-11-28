# 此刻

更新：2026-11-29 00:54 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

Air / Mini 均已对齐并安装 `0.3.71（375）`（`ai-limit.app` 改为 Apple Team `OU=N86HJH9M97` 固定签名并锁定 Designated Requirement，不再使用 adhoc，后续重装不会丢失钥匙串授权）；浮窗显示 `v0.3.71 (375)`，Gemini App / Cloudflare / Google AI Studio 遇错可见。

## 当前目标

- 菜单栏和本地 API（`127.0.0.1:17655`）的各家额度读得准、刷新及时，并在 Air / Mini 两台保持一致

## 进行中

- Mini 本机手动对固定签名的 `/Applications/ai-limit.app` 放行一次 `Chrome Safe Storage` 钥匙串权限并确认浏览器登录态（不给通用 Python 解释器放行） / 用户 / 下一步：Tristan 在 Mini 点一次放行后核验三家读数恢复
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
