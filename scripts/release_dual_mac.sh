#!/usr/bin/env bash
# Build the Go backend and the Team-signed menu bar app for AirM4 and Mac mini.
# Automatically cleans temporary py2app build/dist directories and verifies live
# /health + codesign strict parity on both hosts.
#
# Usage:
#   ./scripts/release_dual_mac.sh [--no-push] [--mini-host mac@mac-mini.local]
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
MINI_HOST="mac@mac-mini.local"
DO_PUSH=1
# Keep 0 unzipped menubar/dist-* copies: extra .app bundles inside the repo
# register as duplicate ai-limit.app entries in macOS LaunchServices/Spotlight.
# Any rollback can be rebuilt cleanly from git in ~35s via this script.
KEEP_ROLLBACK_BUILDS=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --no-push) DO_PUSH=0; shift ;;
    --mini-host) MINI_HOST="$2"; shift 2 ;;
    *) echo "Usage: $0 [--no-push] [--mini-host user@host]" >&2; exit 2 ;;
  esac
done

cd "$REPO_ROOT"

if [[ -n "$(git status --porcelain --untracked-files=no)" ]]; then
  echo "error: tracked working tree is dirty; commit changes before releasing." >&2
  exit 1
fi

AIR_VENV_PY="$REPO_ROOT/.venv/bin/python"
SIGN_PY="${AI_LIMIT_SIGN_PYTHON:-$AIR_VENV_PY}"
[[ -x "$AIR_VENV_PY" ]] || { echo "error: missing $AIR_VENV_PY" >&2; exit 1; }

VERSION=$("$AIR_VENV_PY" -c "from ai_limit.version import __version__; print(__version__)")
BUILD=$("$AIR_VENV_PY" -c "from ai_limit.version import __build_version__; print(__build_version__)")
HEAD_SHA=$(git rev-parse --short HEAD)
echo "==> Releasing ai-limit ${VERSION} (${BUILD}) @ ${HEAD_SHA}"

echo "==> 1. Running full unit + API test suites"
(cd go-core && go vet ./... && go test -race -count=1 ./...)
"$AIR_VENV_PY" -m unittest discover -s . -p 'test_*.py'
"$AIR_VENV_PY" -m unittest ai_limit/api_server_test.py

GO_STAGE=$(mktemp -d -t ai-limit-go-release)
BUILD_LOG=$(mktemp -t ai-limit-py2app.XXXXXX.log)
trap 'rm -rf "$GO_STAGE" "$REPO_ROOT/menubar/build" "$REPO_ROOT/menubar/dist" "$BUILD_LOG"' EXIT
(
  cd go-core
  for cmd in ai-limit ai-limitd; do
    for arch in arm64 amd64; do
      CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -trimpath -o "$GO_STAGE/$cmd-$arch" "./cmd/$cmd"
    done
    lipo -create "$GO_STAGE/$cmd-arm64" "$GO_STAGE/$cmd-amd64" -output "$GO_STAGE/$cmd"
    codesign --force --sign - "$GO_STAGE/$cmd"
    codesign --verify --strict "$GO_STAGE/$cmd"
  done
)

if [[ "$DO_PUSH" -eq 1 ]]; then
  echo "==> 2. Pushing main to origin"
  git push origin main
fi

echo "==> 3. Building & Team-signing ai-limit.app on AirM4"
cd "$REPO_ROOT/menubar"
rm -rf build dist
"$AIR_VENV_PY" setup.py py2app >"$BUILD_LOG" 2>&1
"$SIGN_PY" sign_app.py dist/ai-limit.app
codesign --verify --deep --strict dist/ai-limit.app

echo "==> 4. Deploying Team-signed app & LaunchAgent on AirM4"
pkill -f '/Applications/ai-limit.app/Contents/MacOS/ai-limit' || true
sleep 1
rm -rf /Applications/ai-limit.app
ditto dist/ai-limit.app /Applications/ai-limit.app
codesign --verify --deep --strict /Applications/ai-limit.app
open -a /Applications/ai-limit.app
cd "$REPO_ROOT"
mkdir -p "$HOME/.local/bin"
for cmd in ai-limit ai-limitd; do
  install -m 0755 "$GO_STAGE/$cmd" "$HOME/.local/bin/$cmd.new"
  mv -f "$HOME/.local/bin/$cmd.new" "$HOME/.local/bin/$cmd"
done
./install-api-agent.sh

echo "==> 5. Syncing repo & deploying Team-signed app on ${MINI_HOST}"
if [[ "$DO_PUSH" -eq 1 ]]; then
  ssh "$MINI_HOST" 'set -euo pipefail
    cd ~/Desktop/ai-limit
    git pull --ff-only origin main
    echo "MINI_HEAD=$(git rev-parse --short HEAD)"
  '
fi
COPYFILE_DISABLE=1 tar -czf - -C "$REPO_ROOT/menubar/dist" ai-limit.app \
  -C "$GO_STAGE" ai-limit ai-limitd -C "$REPO_ROOT" install-api-agent.sh | ssh "$MINI_HOST" 'set -euo pipefail
  STAGE_DIR="$(mktemp -d /private/tmp/gj-ai-limit-stage.XXXXXX)"
  trap "rm -rf \"$STAGE_DIR\"" EXIT
  tar -C "$STAGE_DIR" -xzf -
  pkill -f "/Applications/ai-limit.app/Contents/MacOS/ai-limit" || true
  sleep 1
  rm -rf /Applications/ai-limit.app
  ditto "$STAGE_DIR/ai-limit.app" /Applications/ai-limit.app
  codesign --verify --deep --strict /Applications/ai-limit.app
  open -a /Applications/ai-limit.app
  mkdir -p "$HOME/.local/bin"
  for cmd in ai-limit ai-limitd; do
    install -m 0755 "$STAGE_DIR/$cmd" "$HOME/.local/bin/$cmd.new"
    mv -f "$HOME/.local/bin/$cmd.new" "$HOME/.local/bin/$cmd"
  done
  "$STAGE_DIR/install-api-agent.sh"
'

echo "==> 6. Pruning untracked historical menubar/dist-* & build-* on AirM4 & ${MINI_HOST} (keep ${KEEP_ROLLBACK_BUILDS})"
prune_old_builds() {
  local repo="$1"
  local keep="$2"
  local dir="$repo/menubar"
  local idx=0
  while IFS= read -r entry; do
    [[ -n "$entry" ]] || continue
    local rel="${entry#"$repo"/}"
    if git -C "$repo" ls-files --error-unmatch "$rel" >/dev/null 2>&1; then
      continue
    fi
    idx=$((idx + 1))
    if [[ "$idx" -gt "$keep" ]]; then
      rm -rf "$entry"
    fi
  done < <(ls -1dt "$dir"/dist-* 2>/dev/null || true)
  for bdir in "$dir"/build-*; do
    [[ -e "$bdir" ]] || continue
    [[ "$(basename "$bdir")" == "build-icon" ]] && continue
    local rel="${bdir#"$repo"/}"
    if git -C "$repo" ls-files --error-unmatch "$rel" >/dev/null 2>&1; then
      continue
    fi
    rm -rf "$bdir"
  done
}
prune_old_builds "$REPO_ROOT" "$KEEP_ROLLBACK_BUILDS"
ssh "$MINI_HOST" "KEEP_ROLLBACK_BUILDS=${KEEP_ROLLBACK_BUILDS} bash -s" <<'REMOTE_PRUNE'
set -euo pipefail
repo="$HOME/Desktop/ai-limit"
dir="$repo/menubar"
idx=0
while IFS= read -r entry; do
  [[ -n "$entry" ]] || continue
  rel="${entry#"$repo"/}"
  if git -C "$repo" ls-files --error-unmatch "$rel" >/dev/null 2>&1; then
    continue
  fi
  idx=$((idx + 1))
  if [[ "$idx" -gt "$KEEP_ROLLBACK_BUILDS" ]]; then
    rm -rf "$entry"
  fi
done < <(ls -1dt "$dir"/dist-* 2>/dev/null || true)
for bdir in "$dir"/build-*; do
  [[ -e "$bdir" ]] || continue
  [[ "$(basename "$bdir")" == "build-icon" ]] && continue
  rel="${bdir#"$repo"/}"
  if git -C "$repo" ls-files --error-unmatch "$rel" >/dev/null 2>&1; then
    continue
  fi
  rm -rf "$bdir"
done
REMOTE_PRUNE

echo "==> 7. Verifying live /health parity on AirM4 & ${MINI_HOST}"
sleep 2
curl -fsS http://127.0.0.1:17655/health && echo ""
ssh "$MINI_HOST" 'curl -fsS http://127.0.0.1:17655/health && echo ""'
echo "RELEASE_DUAL_MAC_OK (${VERSION} / ${BUILD} @ ${HEAD_SHA})"
