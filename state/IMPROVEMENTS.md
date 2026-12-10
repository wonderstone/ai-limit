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
| 9 | [P0] 双机 ~6.5 GB 旧构建/旧 venv/旧 worktree 清理 + 一键发版自清脚本 | 卫生 | 已完成 | scripts/release_dual_mac.sh,.gj-code-hygiene-entrypoints.json | 已清理 Air 4.5G->261M 与 Mini 1.9G->226M，补 scripts/release_dual_mac.sh 与 .gj-code-hygiene-entrypoints.json；mini-claude-ops Mac mini 真机复验 PASS 已结案 |
| 10 | [P0] 统一 Provider 结果契约（error_class / waiting_reset / needs_human / human_action）+ 宽 except 排查 | 架构 | 已完成 | ai_limit/providers.py,ai_limit/api_server.py | 0.3.77 落地且 Ops 真机复验 PASS；0.3.78 (382) 按 Ops 2 条观察进一步补齐 waiting_reset_buckets（跳过 Copilot 零配额子池）并将 Mini api_credits 权限边界设 needs_human=False |
| 11 | [P0] 补齐 AGENTS.md（live_state.py adopt + 运维手册段）并收口 NOW.md 陈旧拍板项 | 文档 | 已完成 | AGENTS.md,state/NOW.md | 已生成 AGENTS.md/CLAUDE.md 并写入运维速查，NOW.md 校验全过；Ops 复验 PASS 已结案 |
| 12 | [P1] 菜单栏 Cookie Bridge 统一协议 + /health 暴露桥接实活度 + 缓存原子落盘 | 稳定性 | 已完成 | ai_limit/api_server.py,menubar/ai-limit-app.py,install-api-agent.sh | 0.3.77 落地原子写 + /health 脱敏 widget_bridge + google_flow 权限回退 + LaunchAgent PATH 补齐；Ops Mac mini 真机复验 PASS（green/red 探针交 air-antigravity-gj 补 JSON 字段探针） |
| 13 | [P1] 闭环当前双机 3 项线上登录态异常（Air claude/google 403、Mini google_flow） | 登录态 | 已完成 | readonly | Air google 403 已自修，Tristan 已重登 Air Claude 与 Mini Google Flow；双机 ?fresh=1 实测全绿（Air 11/11、Mini 12/12 全 available=True） |
| 14 | [P2] 消除 2 处循环导入 + 人工复核清理 repo-audit 疑似死代码 | 卫生 | 已完成 | ai_limit/api_credits.py,ai_limit/google_billing.py,ai_limit/page_readings.py,menubar/ai-limit-app.py | 0.3.77 已将 ai_limit/ 循环导入清零（2->0）并清理 11 处死函数；Ops 复验 PASS 已结案 |
| 15 | [P2] 高频耦合区渐进拆分（ai-limit-app.py / providers.py）+ /v1/quota 短缓存快返评估 | 架构 | 已完成 | menubar/ai-limit-app.py,ai_limit/providers.py,ai_limit/api_server.py | 0.3.77 已上线 5s 短缓存快返（?fresh=1 穿透），Ops 实测 Mini 冷 1.72s -> 命中 0.01s -> 穿透 1.83s，复验 PASS 已结案 |
| 16 | [P1] 纳入并安全加固 InfoWeave 本地 cookie 导出工具（PR #2 -> 0.3.78） | 安全 | 已完成 | ai_limit/cookie_export.py,menubar/ai-limit-app.py,menubar/setup.py,docs/COOKIE_EXPORT.md,test_cookie_export.py | 独立安全复审拦截 5 项高危阻塞（移除 --config 绕过、dir_fd/O_NOFOLLOW 防符号链接与 TOCTOU、空值认证 cookie 拒写、AppKit 前置纯 CLI 分流防 py2app 弹窗、档案白名单防穿越），一轮加固后第 2 轮安全复审 PASS（339 tests），随 0.3.78 (382) 双机发版 |
| 17 | [P1] 多批次重叠到期 API/点数额度双边联动升级（next_expiring_tranche + 拆分展示 + 48h黄/24h红临期提示） | 体验 | 已完成 | ai_limit/api_credits.py,ai_limit/api_server.py,menubar/ai-limit-app.py,test_tranche_expiry.py | 0.3.79 (383) 已落地并经 2 轮独立生产复审 PASS（344 tests）：claude.api_credit / api_credits / runninghub / google_flow 统一向后兼容输出 next_expiring_tranche（remaining/granted/expires_at/hours_to_expire/overlap_count/urgency），浮窗 overlap_count>1 或临期部分到期时拆分为「即将到期批次」与「含 N 批重叠总余额」，48h 黄灯 / 24h 红灯高亮并同步接入「需要注意」 |
| 18 | [P1] 双机 RunningHub 积分一致性修复 + 浮窗 Google 卡片固定左上角布局 | 体验 | 已完成 | ai_limit/providers.py,ai_limit/api_server.py,menubar/ai-limit-app.py,test_runninghub_status.py,test_provider_panels.py | 0.3.80 (384) 已落地并经 2 轮独立生产复审 PASS（348 tests）：① RunningHub 磁盘缓存总和与实时 remain_points 偏差 >5% 时拒用旧批次（stale_mismatch）、原子 0600 落盘并接入签名菜单栏 Cookie Bridge 实时批次；② 浮窗固定 Google 卡片置顶第一行第一列（左上角），右侧上下自然排开 Claude 与 OpenAI |
| 19 | [P1] Google Flow 日常 Chrome 被动 SSO 放行与 profile_diagnostics + Mini api_credits Cookie Bridge 闭环 | 稳定性 | 已完成 | ai_limit/google_flow.py,ai_limit/api_server.py,menubar/ai-limit-app.py,test_google_flow.py,test_provider_contract.py | 0.3.81 (385) 已落地并经 2 轮独立生产复审 PASS（351 tests）：① google_flow 首次 GET 放行 accounts.google.com 被动 SSO（严防 .. 穿越、RPC POST 仍严格同源）并输出脱敏 profile_diagnostics，Mini 自动切回日常 Chrome/Default 不再依赖闲置 Canary；② api_credits 接入签名菜单栏 Cookie Bridge（严格校验属主/组织绑定与 _spendable_view 重算），Mini /v1/quota 恢复读取 OpenAI/Google API 积分与分批到期明细 |

最近更新：2026-12-11 11:42 NZDT
