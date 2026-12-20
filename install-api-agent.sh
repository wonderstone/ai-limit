#!/bin/bash
# Install or remove the LaunchAgent that keeps the local quota API
# (ai-limitd, http://127.0.0.1:17655) running at login.
#
#   ./install-api-agent.sh            install (or reinstall) and start
#   ./install-api-agent.sh --bundled  install both Go commands from the signed app
#   ./install-api-agent.sh uninstall  stop and remove
#
# For a source install, first build ./cmd/ai-limitd into ~/.local/bin.
set -euo pipefail

LABEL="com.zhuchenxi.ai-limit-api"
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
LOG_DIR="$HOME/Library/Logs/ai-limit"
DAEMON="$HOME/.local/bin/ai-limitd"
DOMAIN="gui/$(id -u)"

install_bundled_commands() (
  set -euo pipefail
  APP="$(cd "$(dirname "$0")/../.." && pwd)"
  [[ "$APP" == *.app ]] ||
    { echo "--bundled must run from ai-limit.app/Contents/Resources." >&2; exit 1; }
  TEAM_ID="${AI_LIMIT_TEAM_ID:-N86HJH9M97}"
  [[ "$TEAM_ID" =~ ^[A-Z0-9]{10}$ ]] || { echo "Invalid signing Team ID." >&2; exit 1; }
  REQUIREMENT="identifier \"com.zhuchenxi.ai-limit\" and anchor apple generic and certificate leaf[subject.OU] = \"$TEAM_ID\""
  codesign --verify --deep --strict -R "=$REQUIREMENT" "$APP"

  BIN_DIR="$HOME/.local/bin"
  mkdir -p "$BIN_DIR"
  BIN_STAGE="$(mktemp -d "$BIN_DIR/.ai-limit-install.XXXXXX")"
  trap 'rm -rf "$BIN_STAGE"' EXIT
  for command in ai-limit ai-limitd; do
    [[ ! -d "$BIN_DIR/$command" ]]
    src="$APP/Contents/Helpers/$command"
    lipo "$src" -verify_arch "$(uname -m)"
    install -m 0755 "$src" "$BIN_STAGE/$command"
  done
  for command in ai-limit ai-limitd; do
    mv -f "$BIN_STAGE/$command" "$BIN_DIR/$command"
  done
)

(( $# <= 1 )) || { echo "usage: $0 [--bundled|uninstall]" >&2; exit 2; }
case "${1:-}" in
  uninstall)
    launchctl bootout "$DOMAIN/$LABEL" 2>/dev/null || true
    rm -f "$PLIST"
    echo "removed $LABEL"
    exit 0
    ;;
  --bundled) install_bundled_commands ;;
  "") ;;
  *) echo "usage: $0 [--bundled|uninstall]" >&2; exit 2 ;;
esac

[[ -x "$DAEMON" ]] || { echo "Go daemon not found: $DAEMON" >&2; exit 1; }
mkdir -p "$LOG_DIR" "$(dirname "$PLIST")"
STAGED_PLIST=$(mktemp "${PLIST}.XXXXXX")
trap 'rm -f "$STAGED_PLIST"' EXIT

# Binds 127.0.0.1 only. Codex app-server fallback stays opt-in per request
# (?allow_app_server=1) because it can start a Codex usage window.
cat > "$STAGED_PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$LABEL</string>
  <key>ProgramArguments</key>
  <array>
    <string>$DAEMON</string>
    <string>--host</string>
    <string>127.0.0.1</string>
    <string>--port</string>
    <string>17655</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <!-- launchd's bare PATH hides agy/gh/gemini/copilot, which the Copilot and Google probes shell out to. -->
    <key>PATH</key><string>$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key>
  <dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>30</integer>
  <!-- Standard avoids macOS PRIO_DARWIN_BG (PRI=4T) CPU/IO throttling that starves /health and /v1/quota under high host load. -->
  <key>ProcessType</key><string>Standard</string>
  <key>StandardOutPath</key><string>$LOG_DIR/api-server.log</string>
  <key>StandardErrorPath</key><string>$LOG_DIR/api-server.err.log</string>
</dict>
</plist>
EOF

plutil -lint "$STAGED_PLIST" >/dev/null
if [[ -f "$PLIST" ]] && cmp -s "$STAGED_PLIST" "$PLIST" && launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1; then
  rm -f "$STAGED_PLIST"
  launchctl kickstart -k "$DOMAIN/$LABEL"
else
  launchctl bootout "$DOMAIN/$LABEL" 2>/dev/null || true
  for _ in $(seq 1 25); do
    launchctl print "$DOMAIN/$LABEL" >/dev/null 2>&1 || break
    sleep 0.2
  done
  mv -f "$STAGED_PLIST" "$PLIST"
  launchctl bootstrap "$DOMAIN" "$PLIST"
fi
echo "loaded $LABEL -> http://127.0.0.1:17655 (logs: $LOG_DIR)"
