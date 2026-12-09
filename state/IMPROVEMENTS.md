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
| 9 | [P0] 双机 ~6.5 GB 旧构建/旧 venv/旧 worktree 清理 + 一键发版自清脚本 | 卫生 | 已完成 | scripts/release_dual_mac.sh,.gj-code-hygiene-entrypoints.json | 已清理 Air 4.5G->261M（68旧目录+3旧venv，df Used 752->748GiB）与 Mini 1.9G->226M（30旧目录+2旧venv+2旧分支/工作树归档清净，df Avail 331->333GiB）；已补 scripts/release_dual_mac.sh 与 .gj-code-hygiene-entrypoints.json（待 Ops 复验） |
| 10 | [P0] 统一 Provider 结果契约（error_class / waiting_reset / needs_human / human_action）+ 宽 except 排查 | 架构 | 已完成 | ai_limit/providers.py,ai_limit/api_server.py | 0.3.77 (381) 已落地并经 2 轮独立生产复审 PASS（318 tests）：全量 provider 与 api_credits 统一输出 error_class / waiting_reset / needs_human / human_action；区分真实未登录/登录过期/TCC 权限拒绝/等待重置/超时/上游故障（待 Ops 复验） |
| 11 | [P0] 补齐 AGENTS.md（live_state.py adopt + 运维手册段）并收口 NOW.md 陈旧拍板项 | 文档 | 已完成 | AGENTS.md,state/NOW.md | 已执行 live_state.py adopt 生成 AGENTS.md/CLAUDE.md 并写入 17655/三服务/发版/needs_human 运维速查；已收口 NOW.md 格式与陈旧拍板（待 Ops 复验） |
| 12 | [P1] 菜单栏 Cookie Bridge 统一协议 + /health 暴露桥接实活度 + 缓存原子落盘 | 稳定性 | 已完成 | ai_limit/api_server.py,menubar/ai-limit-app.py,install-api-agent.sh | 0.3.77 (381) 已落地：_save_cache 改用 mkstemp+os.replace 原子落盘；/health 与 /v1/quota 暴露脱敏 widget_bridge（status/healthy/cache_file/observed_at/age_seconds/ttl_seconds/fresh_providers）；google_flow 纳入权限拒绝回退；install-api-agent.sh 补 $HOME/.local/bin PATH 恢复 Air agy（待 Ops 接入 service-registry 复验） |
| 13 | [P1] 闭环当前双机 3 项线上登录态异常（Air claude/google 403、Mini google_flow） | 登录态 | 等主人 | readonly | Air google 403 已在 0.3.77 随 LaunchAgent PATH 自修；确需 Tristan 人工重登 2 处：① AirM4 Chrome Default 打开 https://claude.ai/settings/usage 重登 Claude（account_session_invalid）；② Mac mini Chrome/Chrome Canary 打开 https://flow.google.com/ 重登 Google Flow |
| 14 | [P2] 消除 2 处循环导入 + 人工复核清理 repo-audit 疑似死代码 | 卫生 | 已完成 | ai_limit/api_credits.py,ai_limit/google_billing.py,ai_limit/page_readings.py,menubar/ai-limit-app.py | 0.3.77 (381) 已拆出 _credit_types.py / _page_store.py（ai_limit/ 循环导入 2->0 且保留 page_readings.load 测试接缝），清理 menubar/ai-limit-app.py 10 个死函数（165 行）及 providers.py 死函数 _load_chatgpt_cookies（待 Ops 复验） |
| 15 | [P2] 高频耦合区渐进拆分（ai-limit-app.py / providers.py）+ /v1/quota 短缓存快返评估 | 架构 | 已完成 | menubar/ai-limit-app.py,ai_limit/providers.py,ai_limit/api_server.py | 0.3.77 (381) 已在 /v1/quota 接入 5s 短缓存快返（generated_at / cache_age_seconds / cache_hit，?fresh=1 穿透，allow_app_server 隔离 + deepcopy 防污染），并完成第一批 _credit_types/_page_store 渐进拆解（待 Ops 复验） |

最近更新：2026-12-09 21:35 NZDT
