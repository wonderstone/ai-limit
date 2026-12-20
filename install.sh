#!/usr/bin/env bash
# ai-limit menubar app — 一键安装脚本
#
# 用法：
#   # 安装菜单栏 App（默认，含开机自启）
#   curl -fsSL https://raw.githubusercontent.com/zhuchenxi113/ai-limit/main/install.sh | bash
#
#   # 从当前仓库安装 Go 后台服务（先按 README 构建）
#   ./install.sh --daemon
#
#   # 卸载
#   curl -fsSL https://raw.githubusercontent.com/zhuchenxi113/ai-limit/main/install.sh | bash -s -- --uninstall
#
# 从 GitHub Releases 安装签名菜单栏 App 及配套 Go 后端。

set -euo pipefail

REPO="zhuchenxi113/ai-limit"
APP_NAME="ai-limit.app"
INSTALL_DIR="/Applications"
LAUNCH_AGENT_LABEL="com.zhuchenxi.ai-limit"
LAUNCH_AGENT_PLIST="$HOME/Library/LaunchAgents/${LAUNCH_AGENT_LABEL}.plist"
DAEMON_LABEL="com.zhuchenxi.ai-limit-daemon"
DAEMON_PLIST="$HOME/Library/LaunchAgents/${DAEMON_LABEL}.plist"
API_LABEL="com.zhuchenxi.ai-limit-api"
API_PLIST="$HOME/Library/LaunchAgents/${API_LABEL}.plist"
MODE="${1:-app}"   # app | daemon | uninstall

# ── 颜色输出 ────────────────────────────────────────────────────────────────
info()  { printf "  \033[34m•\033[0m %s\n" "$*"; }
ok()    { printf "  \033[32m✓\033[0m %s\n" "$*"; }
warn()  { printf "  \033[33m!\033[0m %s\n" "$*"; }
die()   { printf "\n\033[31merror:\033[0m %s\n" "$*" >&2; exit 1; }

# ── 环境检查 ─────────────────────────────────────────────────────────────────
[[ "$(uname -s)" == Darwin ]] || die "仅支持 macOS"

# ── 卸载模式 ─────────────────────────────────────────────────────────────────
if [[ "$MODE" == "--uninstall" ]]; then
  info "正在卸载 ai-limit…"

  # 停止运行中的进程
  pkill -x "ai-limit" 2>/dev/null && ok "已停止 ai-limit 进程" || info "无运行中进程"

  # 注销 LaunchAgent
  if launchctl print "gui/$(id -u)/${LAUNCH_AGENT_LABEL}" &>/dev/null; then
    launchctl bootout "gui/$(id -u)/${LAUNCH_AGENT_LABEL}" 2>/dev/null || true
    ok "已从 launchd 注销 ${LAUNCH_AGENT_LABEL}"
  fi

  # 删除 plist
  rm -f "$LAUNCH_AGENT_PLIST" && ok "已删除 LaunchAgent plist"

  # 删除 daemon plist
  if launchctl print "gui/$(id -u)/${DAEMON_LABEL}" &>/dev/null; then
    launchctl bootout "gui/$(id -u)/${DAEMON_LABEL}" 2>/dev/null || true
    ok "已从 launchd 注销 ${DAEMON_LABEL}"
  fi
  rm -f "$DAEMON_PLIST"

  if launchctl print "gui/$(id -u)/${API_LABEL}" &>/dev/null; then
    launchctl bootout "gui/$(id -u)/${API_LABEL}" 2>/dev/null || true
  fi
  rm -f "$API_PLIST"

  # 删除 App
  if [[ -d "${INSTALL_DIR}/${APP_NAME}" ]]; then
    rm -rf "${INSTALL_DIR}/${APP_NAME}"
    ok "已删除 ${INSTALL_DIR}/${APP_NAME}"
  fi

  # 清理数据文件
  rm -f "$HOME/.ai-limit-menubar.json" "$HOME/.ai-limit-menubar-cache.json" \
        "$HOME/.ai-limit-menubar.pid" "$HOME/.ai-limit-daemon.log" \
        "$HOME/.ai-limit-daemon-state.json" "$HOME/.ai-limit-daemon.pid" \
        "$HOME/.ai-limit-launchd.log"

  ok "卸载完成"
  exit 0
fi

# ── 守护进程模式 ─────────────────────────────────────────────────────────────
if [[ "$MODE" == "--daemon" ]]; then
  SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]:-./install.sh}")" && pwd)"
  API_INSTALLER="$SCRIPT_DIR/install-api-agent.sh"
  [[ -x "$API_INSTALLER" ]] || die "请从 ai-limit 仓库按 README 构建 Go 命令，再运行 ./install.sh --daemon"
  exec "$API_INSTALLER"
fi

# ── 菜单栏 App 模式（默认）───────────────────────────────────────────────────
[[ "$MODE" == app ]] || die "用法：$0 [--daemon|--uninstall]"

# ── 获取最新 Release 下载链接 ────────────────────────────────────────────────
info "查询最新版本…"
API_URL="https://api.github.com/repos/${REPO}/releases/latest"

if command -v curl &>/dev/null; then
  RELEASE_JSON=$(curl -fsSL "$API_URL")
else
  die "未找到 curl，无法继续"
fi

VERSION=$(printf '%s' "$RELEASE_JSON" | grep '"tag_name"' | head -1 | sed 's/.*"tag_name": *"\([^"]*\)".*/\1/')
[[ -n "$VERSION" ]] || die "无法获取版本号，请检查网络或稍后重试"

DMG_URL=$(printf '%s' "$RELEASE_JSON" | grep '"browser_download_url"' | grep '\.dmg"' | head -1 | sed 's/.*"browser_download_url": *"\([^"]*\)".*/\1/')
[[ -n "$DMG_URL" ]] || die "Release ${VERSION} 中未找到 DMG 文件"

ok "最新版本：${VERSION}"

# ── 下载及验证签名 ─────────────────────────────────────────────────────────
TMP_DIR=$(mktemp -d -t ai-limit-install)
DMG_PATH="$TMP_DIR/ai-limit.dmg"
MOUNT_POINT="$TMP_DIR/mount"
APP_STAGE=
MOUNTED=0
cleanup() {
  if (( MOUNTED )); then
    hdiutil detach "$MOUNT_POINT" -quiet || true
  fi
  rm -rf "$TMP_DIR"
  if [[ -n "$APP_STAGE" ]]; then
    rm -rf "$APP_STAGE"
  fi
}
trap cleanup EXIT
info "下载 DMG（${DMG_URL##*/}）…"
curl -fsSL --progress-bar -o "$DMG_PATH" "$DMG_URL"
mkdir "$MOUNT_POINT"
hdiutil attach "$DMG_PATH" -nobrowse -readonly -noautoopen -mountpoint "$MOUNT_POINT" \
  >/dev/null 2>&1 || die "挂载失败"
MOUNTED=1

SRC="$MOUNT_POINT/$APP_NAME"
TARGET="$INSTALL_DIR/$APP_NAME"
[[ -d "$SRC" ]] || die "DMG 中未找到 $APP_NAME"
TEAM_ID="${AI_LIMIT_TEAM_ID:-N86HJH9M97}"
[[ "$TEAM_ID" =~ ^[A-Z0-9]{10}$ ]] || die "签名 Team ID 无效"
REQUIREMENT="identifier \"com.zhuchenxi.ai-limit\" and anchor apple generic and certificate leaf[subject.OU] = \"$TEAM_ID\""
codesign --verify --deep --strict -R "=$REQUIREMENT" "$SRC"
lipo "$SRC/Contents/MacOS/ai-limit" -verify_arch "$(uname -m)" || die "此版本不支持当前 Mac 架构"

APP_STAGE=$(mktemp -d "$INSTALL_DIR/.ai-limit-install.XXXXXX")
ditto "$SRC" "$APP_STAGE/$APP_NAME"
codesign --verify --deep --strict -R "=$REQUIREMENT" "$APP_STAGE/$APP_NAME"
if [[ -x "$APP_STAGE/$APP_NAME/Contents/Resources/install-api-agent.sh" ]]; then
  info "安装 Go 命令及本地额度服务…"
  "$APP_STAGE/$APP_NAME/Contents/Resources/install-api-agent.sh" --bundled
fi

UPGRADE=0
if [[ -d "$TARGET" ]]; then
  UPGRADE=1
  pkill -f '^/Applications/ai-limit\.app/Contents/MacOS/ai-limit($| )' 2>/dev/null || true
  mv "$TARGET" "$APP_STAGE/previous.app"
fi
if ! mv "$APP_STAGE/$APP_NAME" "$TARGET"; then
  if (( UPGRADE )) && ! mv "$APP_STAGE/previous.app" "$TARGET"; then
    backup="$APP_STAGE/previous.app"
    APP_STAGE=
    die "无法恢复旧版本。备份位于 $backup"
  fi
  die "无法安装 $TARGET"
fi
ok "ai-limit ${VERSION} 已安装到 $TARGET"

# ── 首次安装时注册开机自启 ──────────────────────────────────────────────────
if (( ! UPGRADE )) && [[ ! -e "$LAUNCH_AGENT_PLIST" ]]; then
  info "注册开机自启…"
  APP_EXEC="$TARGET/Contents/MacOS/ai-limit"
  mkdir -p "$(dirname "$LAUNCH_AGENT_PLIST")"
  cat > "$LAUNCH_AGENT_PLIST" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$LAUNCH_AGENT_LABEL</string>
  <key>ProgramArguments</key><array><string>$APP_EXEC</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><false/>
  <key>StandardOutPath</key><string>$HOME/.ai-limit-launchd.log</string>
  <key>StandardErrorPath</key><string>$HOME/.ai-limit-launchd.log</string>
</dict>
</plist>
PLIST
  launchctl enable "gui/$(id -u)/$LAUNCH_AGENT_LABEL"
  if launchctl bootstrap "gui/$(id -u)" "$LAUNCH_AGENT_PLIST"; then
    ok "已注册开机自启"
  else
    warn "开机自启注册失败，可在 App 设置中重试"
  fi
fi
open -a "$TARGET"
info "卸载: curl -fsSL https://raw.githubusercontent.com/zhuchenxi113/ai-limit/main/install.sh | bash -s -- --uninstall"
