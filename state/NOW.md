# 此刻

更新：2026-12-17 15:21 NZDT（controller）

## 一句话现状

Air / Mini 与 `origin/main` 对齐并发布 Team 固定签名的 0.3.88（392）：修完 Mac mini `api_credits` Cookie Bridge 掩盖真实登录过期的 Bug（#23 第一半，经 2 轮独立生产复审 PASS，356 tests）——写/读双端严格按 `API_CREDIT_BRIDGE_FIELDS` 白名单脱敏透传 `ok` 与认证失败状态，并将认证失败桥接鲜活窗对齐 900s 退避上限（1080s）杜绝抖动；#23 第二半（账单页只导航保活）经 Ops 核查发现现有唤醒从未成功过，待 Tristan 同意在 Air Chrome 跑 10s 单标签页实验验证。

## 当前目标

- 菜单栏、本地 API（127.0.0.1:17655）及签名 App 的白名单 `export-cookies` CLI 在 Air / Mini 两台稳定一致运行

## 进行中

- 无

## 等你拍板

- #23 修 Mini api_credits 桥接掩盖登录过期并接入保活 [menubar/ai-limit-app.py,ai_limit/api_server.py,test_menubar_cache_api_credit.py,test_provider_contract.py]：版本：0.3.88。进展：12-17 15:21 0.3.88 桥接透传修复经 2 轮复审 PASS（356 tests）发双机；Ops 核查现有唤醒从未成功，待做 10s Air 实验。下一步：等 Tristan 同意在 Air Chrome 做 10s 账单页实验并回投 Ops。此前：原下一步：完成桥接透传与单测，送独立生产复审后发 0.3.88 双机上线；12-17 15:13 Tristan 拍板同意（12-17）：开始修签名菜单栏桥接透传脱敏认证失败状态，并同步致信 Ops 接入账单页只导航保活；原版本：未发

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
