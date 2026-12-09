# export-cookies：从指定 Chrome 档案导出某域 cookies.txt / Export one domain's cookies from one Chrome profile

给 yt-dlp 等工具用浏览器自己续期的登录态，替代会过期的手工导出。
Lets tools such as yt-dlp use a login the browser keeps renewed, instead of a hand export that goes stale.

代码 / Code: `ai_limit/cookie_export.py`，测试 / tests: `test_cookie_export.py`。

## 红线 / Red lines

- 只服务配置白名单里的域、Chrome 档案和输出目录；其他一律拒绝，且拒绝发生在读取任何 cookie 之前。
- 不打印、不记录 cookie 名或值；回执只有数量和一个原因码（`reason`）。
- 输出 0600、同目录临时文件 + fsync + rename 原子写入；旧文件保留为 `<name>.prev`；空 jar 或缺认证 cookie（youtube.com 需 `SAPISID`/`__Secure-3PAPISID` 与 `SID`/`__Secure-3PSID` 各至少一个未过期）时拒绝写入并保留旧文件。
- 解密复用额度读取器同一路径（`browser_cookie3` + `Chrome Safe Storage` 钥匙串项），没有第二条解密路径。

## 配置 / Config — `~/.config/ai-limit/cookie-export.json`

文件不存在时：域白名单只有 `youtube.com`，输出目录只有 `~/.infoweave/secrets`，**档案白名单为空**（必须写配置才能导出），定时关闭。

```json
{
  "domains": ["youtube.com"],
  "profiles": ["Profile 3"],
  "output_dirs": ["~/.infoweave/secrets"],
  "schedule": {
    "enabled": false,
    "interval_hours": 6,
    "jobs": [
      {"profile": "Profile 3", "domain": "youtube.com", "out": "~/.infoweave/secrets/youtube-cookies.txt"}
    ]
  }
}
```

`profiles` 写 Chrome 档案目录名（`Default`、`Profile 3`…）；Canary 写 `Chrome Canary/Profile 1`。查目录名（不读 cookie）：

```bash
/Applications/ai-limit.app/Contents/MacOS/ai-limit export-cookies --list-profiles
```

## 手动导出 / Manual export

须在包含本功能的 ai-limit 版本发版装到 `/Applications/ai-limit.app` 之后，用签名 App 的二进制运行（沿用它已有的钥匙串与完全磁盘访问授权）：

```bash
/Applications/ai-limit.app/Contents/MacOS/ai-limit export-cookies --profile "Profile 3" --domain youtube.com --out ~/.infoweave/secrets/youtube-cookies.txt
```

退出码 / exit codes：`0` 成功，`2` 白名单/参数拒绝，`3` jar 为空或降级（旧文件保留），`4` 读不到浏览器 cookie（如 `browser_key_unavailable`），`5` 写文件失败。
回执同时追加到 `~/Library/Logs/ai-limit/cookie-export.jsonl`（无 cookie 名或值）。

## 定时（默认关闭）/ Schedule (off by default)

菜单栏 App 每 15 分钟检查一次配置；只有 `schedule.enabled` 为 `true` 时才跑到期的 `jobs`（成功后间隔 `interval_hours`，失败后每小时重试一次）。
开启：把配置里 `"enabled": false` 改成 `true` 即可，无需重启 App。状态记在 `~/.config/ai-limit/cookie-export-state.json`。
