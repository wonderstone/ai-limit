# ai-limit 任务看板

| # | 项目 | 分类 | 状态 | 写入范围 | 最新情况 |
| --- | --- | --- | --- | --- | --- |
| 1 | 修复 Mini /v1/quota 挂死与 8s 超时抖动（handler 护栏 + 独立探针缓存/stale 回退 + gemini/google_flow 菜单栏观测回退） | 稳定性 | 已完成 | ai_limit/api_server.py,menubar/ai-limit-app.py | 0.3.76 (380) 已修复并经 2 轮独立复审 PASS：防重入 + 逾期快跳 + 有界 stale 回退 + google/gemini 菜单栏回退与 TCC 错误码区分 + socket/BrokenPipe 护栏 |
| 2 | 点「立即刷新」穿透 Google Flow / Gemini App 120s 内存缓存 | 体验 | 已完成 | ai_limit/providers.py,menubar/ai-limit-app.py | 0.3.76 (380) 已将 force=force_api_refresh 接通 Google Flow 与 Gemini App 120s 内存缓存 |
| 3 | 核查 Mini LaunchAgent 下 copilot 偶发 sign-in not found | 稳定性 | 已完成 | ai_limit/providers.py | 0.3.76 (380) 已区分 subprocess.TimeoutExpired 报瞬态 CopilotQuotaError（3s 超时）而非误报未登录，配合 stale 回退自愈 |
| 4 | Mini Chrome Canary 重登 platform.claude.com 恢复 claude.api_credit | 登录态 | 已完成 | readonly | Mini 实测 credit.claude 已恢复 status=ok（2026-12-08T22:38Z） |
| 5 | 推送本地提交 5b643d5（0.3.75）及即将完成的 0.3.76 到 origin/main | 发版 | 已完成 | readonly | 已按 2026-12-09 新规随 0.3.76 统一推送 origin/main 并拉齐 Air / Mini |
| 6 | 窗口拖到笔记本屏不再跳回真机确认（0.3.56 已修） | 验收 | 已完成 | readonly | Tristan 2026-12-09 真机确认无问题并销项 |
| 7 | 0.3.75：Mini Grok/Cursor 合并额度菜单栏观测共享回退 | 修复 | 已完成 | ai_limit/api_server.py,ai_limit/providers.py,menubar/ai-limit-app.py | 5b643d5 已部署双机，Mini worker_ledger.py quota xai/cursor 恢复 ok |
| 8 | 0.3.74：修复 Google 赠金归零解析并补下拉菜单入口 | 修复 | 已完成 | ai_limit/google_billing.py,menubar/ai-limit-app.py | a57de77 已推送 origin/main 并部署双机 |

最近更新：2026-12-09 11:59 NZDT
