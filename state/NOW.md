# 此刻

更新：2026-12-14 21:50 NZDT（Jade · air-antigravity-ai-limit）

## 一句话现状

Air / Mini 与 `origin/main` 对齐并发布 Team 固定签名的 0.3.85（389）：在 0.3.84 Google Flow 错误分类与脱敏留证（#21）基础上，完成浮窗单源回显 Global Jade 路由速览条与卡片结余角标（#22，经首轮独立生产复审 PASS，355 tests）——仅菜单栏 UI 层只读鲜活读取 ops-console `state.json`（`/v1/quota` 严守零环形依赖，缺失/过期优雅省略），顶部新增 1 行路由速览条（+28px），各卡片/子标题右侧挂载结余与角色角标（0px 卡片增高，Google 组合卡分开挂 Antigravity/Gemini/Flow，RunningHub 标按量积分；看板 22/22 全部完成）。

## 当前目标

- 菜单栏、本地 API（127.0.0.1:17655）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行

## 进行中

- 无

## 等你拍板

- 无

## 卡住

- 无

## 最近决定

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
