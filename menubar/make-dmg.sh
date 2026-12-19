#!/usr/bin/env bash
# Package the signed native app and its bundled Go backend into a DMG.
set -euo pipefail
cd "$(dirname "$0")"

BUNDLE=dist/ai-limit.app
if [[ ! -d "$BUNDLE" ]]; then
  echo "Missing $BUNDLE. Run ./build_app.sh first." >&2
  exit 1
fi
./sign_app.sh "$BUNDLE" "$@"

VERSION=$(plutil -extract CFBundleShortVersionString raw "$BUNDLE/Contents/Info.plist")
DMG_OUT="dist/ai-limit-${VERSION}.dmg"
STAGE=$(mktemp -d -t ai-limit-dmg)
trap 'rm -rf "$STAGE"' EXIT

ditto "$BUNDLE" "$STAGE/ai-limit.app"
ln -s /Applications "$STAGE/Applications"
hdiutil create -volname ai-limit -srcfolder "$STAGE" -ov -format UDZO "$DMG_OUT" >/dev/null
echo "Built $DMG_OUT"

echo "Drag ai-limit.app to Applications. To install the paired Go daemon and CLI at the same time, use the install.sh release installer."
