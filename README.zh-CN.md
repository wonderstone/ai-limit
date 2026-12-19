# ai-limit

[English](README.md) | 中文说明

查看 Claude Code、CodeX 和 Google Gemini / Antigravity 的实时剩余额度与 token 消耗情况。支持 macOS 菜单栏 App 和命令行两种使用方式。

如果觉得有用，欢迎给个 Star 鼓励作者：[GitHub](https://github.com/zhuchenxi113/ai-limit) · [Gitee](https://gitee.com/zhuchenxi113/ai-limit)

## macOS 菜单栏 App

Apple 芯片版菜单栏 App 使用 Swift 6.2 与 AppKit。纯 Go 1.25 后端提供
命令行、额度 API、数据采集和后台通知。构建和运行均为零 Python。

菜单栏显示选定的 5 小时或每周额度。点开可查看各服务用量、余额、
重置时间和刷新状态。设置支持中英文、按服务显示和登录时启动，
也可单独打开额度面板。

**安装当前发版**

```bash
curl -fsSL https://raw.githubusercontent.com/zhuchenxi113/ai-limit/main/install.sh | bash
```

原生发版同时包含 Go 守护进程和命令行。若通过 DMG 将 App 拖入
Applications，可在守护进程缺失时使用 App 的**安装 Go 后台…**操作。

**在 Apple 芯片 Mac 上使用 Swift 6.2 与 Go 1.25 构建**

```bash
./menubar/build_app.sh
./menubar/make-dmg.sh
```

产物位于 `menubar/dist/ai-limit.app`，支持 macOS 13 及以上。默认
签名 Team 为 `N86HJH9M97`，可用 `AI_LIMIT_TEAM_ID` 和可选的
`AI_LIMIT_SIGN_IDENTITY` 指定身份。Team 身份不可用时，构建及 DMG
脚本支持 `--allow-adhoc` 生成开发包。浏览器采集使用已安装 App 的
完全磁盘访问权限及与 Team 签名关联的 Chrome Safe Storage 授权。

App 每 60 秒刷新一次只读 Go API。已安装的 App 还会将经过脱敏的
浏览器观测写入权限受限的 `~/.ai-limit-menubar-cache.json`，包括
Claude、Gemini、Flow、Grok，以及 Claude、Google 和 OpenAI 的 API
余额。每个数据源保留自己的观测时间。参见 [API 余额配置](docs/API_CREDITS.md)
及 [Cookie 白名单导出](docs/COOKIE_EXPORT.md)。

---

## 命令行

输出语言根据系统语言自动切换，无需手动设置。

### 效果

![CLI 截图（英文）](docs/screenshot-cli-en.png)

![CLI 截图（中文）](docs/screenshot-cli.png)

### 构建与安装

在 macOS 安装 Go 1.25 或更高版本，然后在仓库根目录运行：

```bash
mkdir -p "$HOME/.local/bin"
(
  cd go-core
  go build -o "$HOME/.local/bin/ai-limit" ./cmd/ai-limit
  go build -o "$HOME/.local/bin/ai-limitd" ./cmd/ai-limitd
)
```

把 `~/.local/bin` 加入 `PATH`，并移除旧的 `ai-limit` shell 别名。各服务所需的本地输入与菜单栏快照，请见[额度数据配置](go-core/internal/engine/README.md)。

### 用法

```bash
ai-limit              # 最近 7 天（默认）
ai-limit --days 1     # 今天
ai-limit --all        # 全部历史
ai-limit --detail     # 展示每个模型的详细 token 统计
```

输出语言自动识别系统 locale（中文系统输出中文，其他系统输出英文）。可用 `AI_LIMIT_LANG` 环境变量手动指定：

```bash
AI_LIMIT_LANG=en ai-limit   # 强制英文
AI_LIMIT_LANG=zh ai-limit   # 强制中文
```

---

### 本地 JSON API

`~/.local/bin/ai-limitd` 提供只读额度 JSON，入口包括 `http://127.0.0.1:17655/health`、`/v1/quota` 和 `/v1/quota/<provider>`（例如 `/v1/quota/google-flow`）。服务也会定时检查额度，并可发送 macOS 通知。Codex app-server 兜底需按请求显式开启（`?allow_app_server=1`）。

构建后二进制文件就绪，可安装用户 LaunchAgent `com.zhuchenxi.ai-limit-api`。日志位于 `~/Library/Logs/ai-limit/`。

```bash
./install-api-agent.sh            # 安装或重装
./install-api-agent.sh uninstall  # 卸载 LaunchAgent
```

## 数据来源

关于 ai-limit 如何在不做后台浏览器自动化的前提下获取额度数据，见维护者文档：[docs/data-source-architecture.md](docs/data-source-architecture.md)。

紧凑型 API 余额展示分别显示赠送余额与购买余额，保留独立的订阅用量，并要求明确的本机账户绑定。配置与隐私说明见 [API 余额文档](docs/API_CREDITS.md)。Copilot 优先按实际权益 SKU 判断，免费额度明确标注为 **Copilot Free**。

### Claude Code

| 数据 | 来源 |
|------|------|
| token 消耗明细 | `~/.claude/projects/**/*.jsonl` |
| 实时剩余额度 | 浏览器 Cookie → `claude.ai/api/organizations/{orgId}/usage` |
| API 额度（platform.claude.com/settings/billing） | `platform.claude.com` 浏览器 Cookie → `/api/organizations`（prepaid 的 API 组织）→ `/api/organizations/{orgId}/prepaid/credits` |

额度获取依赖 Chrome 或 Chrome Canary 的 claude.ai 登录态。Cookie 失效时自动回退，显示失败原因和网页链接。

只有登录了 platform.claude.com 且账号下有 API 组织时（比如 Max 订阅每月附送的 API 额度），才会出现 API 额度这一行。它是附加信息：控制台读不到时，聊天额度照常显示。

### CodeX

数据源按优先级依次尝试：

| 优先级 | 数据 | 来源 | 是否触发 5h 窗口 |
|------|------|------|------|
| 1 | 实时剩余额度 | 浏览器 Cookie → `chatgpt.com/backend-api/codex/usage` | ❌ 不触发 |
| 2 | 实时剩余额度 | `codex app-server` WebSocket → `account/rateLimits/read` | ⚠️ **会触发** |
| 3 | 本地回退 | `~/.codex/sessions/**/*.jsonl` | ❌ 不触发 |

浏览器路径（路径 1）复用 chatgpt.com 网页分析端点，与 dashboard 同一通道，覆盖 **Cloud + CLI 合并用量**，只读不触发窗口。这是默认推荐路径。

原生监控使用浏览器观测及本机 CLI 历史。单独启动 Codex app-server 可能开启新的滚动窗口。

### Google Gemini / Antigravity

| 数据 | 来源 |
|------|------|
| Gemini App 实时额度 | Chrome Google Cookie → `gemini.google.com` batchexecute usage RPC |
| Google Code Assist / Gemini CLI 额度 | `~/.gemini/oauth_creds.json` 本地 OAuth 登录态 → `cloudcode-pa.googleapis.com/v1internal:retrieveUserQuota` |
| Antigravity 实时额度 | 正在运行的 Antigravity 本地 sidecar → `RetrieveUserQuotaSummary` |
| Antigravity 回退 | `agy /usage` 与 `~/.gemini/antigravity-cli/log` |

ai-limit 会复用你本机已经存在的登录态。Gemini App 和 Claude、ChatGPT 一样走浏览器登录态 + request；Antigravity 不同，优先走正在运行的本地 app sidecar，sidecar 不可用时再回退到 CLI/log/cache。

### GitHub Copilot

| 数据 | 来源 |
|------|------|
| 当月 AI credits（旧计费为 premium requests） | GitHub token → `api.github.com/copilot_internal/user` → `quota_snapshots.premium_interactions` |

token 的查找顺序与 Copilot CLI 一致：`COPILOT_GITHUB_TOKEN` / `GH_TOKEN` / `GITHUB_TOKEN` 环境变量 → `copilot login` 写入 Keychain 的 `copilot-cli` 条目 → `gh auth token`。这是 Copilot CLI 底部额度栏使用的同一个内部接口，**非公开 REST API**，可能随版本变化。

### Grok

| 数据 | 来源 |
|------|------|
| SuperGrok 每周额度池、重置时间、Extra Usage Credits、各产品占比 | grok.com 浏览器 Cookie（任意 Chrome profile）→ `grok.com/grok_api_v2.GrokBuildBilling/GetGrokCreditsConfig`（gRPC-web，protobuf） |

这就是 grok.com 设置页 Settings → Usage 自己发出的请求。2026 年 6 月起，付费档（SuperGrok、X Premium+）的 Chat、Imagine、Build、Voice、API 共用一个按算力计费的每周额度池，重置时间因账号而异。这是**内部接口**，可能随版本变化。

## 说明

- 浏览器 Cookie 读取仅支持 macOS（依赖系统 Keychain 解密 Chrome Cookie）
- Claude 额度使用的是 claude.ai 内部接口，**非官方 API**，可能随版本变化失效
- **不做后台浏览器自动化**：额度采集不应复制浏览器 profile、不应自动启动 Chrome，也不应后台抓取渲染后的网页
- `<synthetic>` 模型记录是 Claude Code 遇到 API 错误时写入的占位，不计入统计
- 各模型输出占比仅 Claude Code 提供；CodeX 不区分模型，无此数据

## 维护说明

个人工具，按自己的使用需求维护，不保证及时处理 issue 或 PR，也不承诺长期支持。

## 作者其他项目

- [CalcPro — 计算器](https://apps.apple.com/us/app/calcpro-calculator-waitsugar/id6759244291)：可在 App Store 下载；如果链接无法直接打开，请在 App Store 搜索 “WaitSugar CalcPro”。
- [观点会审](https://decide.waitsugar.com/)：网页版决策辅助工具。

## License

本项目代码使用 [Apache License 2.0](LICENSE)。
