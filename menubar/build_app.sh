#!/usr/bin/env bash
# Build and sign a native arm64 ai-limit.app. Run from any directory.
set -euo pipefail

MENUBAR="$(cd "$(dirname "$0")" && pwd)"
REPO="$(dirname "$MENUBAR")"
OUTPUT="$MENUBAR/dist/ai-limit.app"
SIGN_ARGS=()

usage() {
  echo "Usage: $0 [--output PATH/ai-limit.app] [--team-id TEAM] [--identity IDENTITY] [--allow-adhoc]" >&2
  exit 2
}
while (( $# )); do
  case "$1" in
    --output) (( $# >= 2 )) || usage; OUTPUT="$2"; shift 2 ;;
    --team-id|--identity) (( $# >= 2 )) || usage; SIGN_ARGS+=("$1" "$2"); shift 2 ;;
    --allow-adhoc) SIGN_ARGS+=("$1"); shift ;;
    *) usage ;;
  esac
done
[[ "$(uname -s)" == Darwin && "$(uname -m)" == arm64 ]] || {
  echo "Building ai-limit.app requires an Apple silicon Mac and Swift 6.2+." >&2
  exit 1
}
[[ "$(basename "$OUTPUT")" == ai-limit.app ]] || usage

VERSION=$(awk '$1 == "Version" && $2 == "=" {gsub(/"/, "", $3); print $3}' "$REPO/go-core/internal/model/model.go")
BUILD=$(awk '$1 == "Build" && $2 == "=" {gsub(/"/, "", $3); print $3}' "$REPO/go-core/internal/model/model.go")
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ && "$BUILD" =~ ^[0-9]+$ ]] || {
  echo "Invalid Go release version or build." >&2
  exit 1
}
mkdir -p "$(dirname "$OUTPUT")"
OUTPUT="$(cd "$(dirname "$OUTPUT")" && pwd)/ai-limit.app"
STAGE="$(mktemp -d "$(dirname "$OUTPUT")/.ai-limit-build.XXXXXX")"
trap 'if [[ -n "$STAGE" ]]; then rm -rf "$STAGE"; fi' EXIT
APP="$STAGE/ai-limit.app"
mkdir -p "$APP/Contents/"{MacOS,Helpers,Resources}

# Any compiler warning fails the build (Swift 6 zero-warning gate).
SWIFT_ARGS=(--package-path "$MENUBAR" --arch arm64 --configuration release -Xswiftc -warnings-as-errors)
swift build "${SWIFT_ARGS[@]}"
BIN_DIR=$(swift build "${SWIFT_ARGS[@]}" --show-bin-path)
install -m 0755 "$BIN_DIR/AILimit" "$APP/Contents/MacOS/ai-limit"
(
  cd "$REPO/go-core"
  for command in ai-limit ai-limitd ai-limit-menubar-bridge; do
    CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o "$APP/Contents/Helpers/$command" "./cmd/$command"
  done
)

install -m 0644 "$MENUBAR/Info.plist" "$APP/Contents/Info.plist"
plutil -insert CFBundleShortVersionString -string "$VERSION" "$APP/Contents/Info.plist"
plutil -insert CFBundleVersion -string "$BUILD" "$APP/Contents/Info.plist"
plutil -lint "$APP/Contents/Info.plist"
install -m 0644 "$MENUBAR/ai-limit.icns" "$APP/Contents/Resources/ai-limit.icns"
install -m 0755 "$REPO/install-api-agent.sh" "$APP/Contents/Resources/install-api-agent.sh"
ditto "$REPO/browser/page-refresh" "$APP/Contents/Resources/page-refresh"

for executable in "$APP/Contents/MacOS/ai-limit" "$APP/Contents/Helpers/"*; do
  [[ "$(lipo -archs "$executable")" == arm64 ]]
done
"$MENUBAR/sign_app.sh" "$APP" ${SIGN_ARGS[@]+"${SIGN_ARGS[@]}"}

# Keep the last good build if compilation or signing failed.
if [[ -e "$OUTPUT" || -L "$OUTPUT" ]]; then
  mv "$OUTPUT" "$STAGE/previous.app"
fi
if ! mv "$APP" "$OUTPUT"; then
  if [[ -e "$STAGE/previous.app" ]] && ! mv "$STAGE/previous.app" "$OUTPUT"; then
    echo "Could not restore the previous build. Its backup is at $STAGE/previous.app." >&2
    STAGE=
  fi
  exit 1
fi
echo "Built $OUTPUT ($VERSION / $BUILD)"
