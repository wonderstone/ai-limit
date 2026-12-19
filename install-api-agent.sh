#!/bin/bash
# Install or remove the LaunchAgent that keeps the local quota API
# (ai-limitd, http://127.0.0.1:17655) running at login.
#
#   ./install-api-agent.sh            install (or reinstall) and start
#   ./install-api-agent.sh uninstall  stop and remove
#
# Build ./cmd/ai-limitd from go-core into ~/.local/bin before installing.
set -euo pipefail

LABEL="com.zhuchenxi.ai-limit-api"
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
LOG_DIR="$HOME/Library/Logs/ai-limit"
DAEMON="$HOME/.local/bin/ai-limitd"
DOMAIN="gui/$(id -u)"

case "${1:-}" in
  uninstall)
    launchctl bootout "$DOMAIN/$LABEL" 2>/dev/null || true
    rm -f "$PLIST"
    echo "removed $LABEL"
    exit 0
    ;;
  "") ;;
  *) echo "usage: $0 [uninstall]" >&2; exit 2 ;;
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
launchctl bootout "$DOMAIN/$LABEL" 2>/dev/null || true
mv -f "$STAGED_PLIST" "$PLIST"
launchctl bootstrap "$DOMAIN" "$PLIST"
echo "loaded $LABEL -> http://127.0.0.1:17655 (logs: $LOG_DIR)"
