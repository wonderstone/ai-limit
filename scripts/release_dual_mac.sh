#!/usr/bin/env bash
# Build on AirM4, then deploy the same signed app and Go commands to both Macs.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
MINI_HOST=mac@mac-mini.local
DO_PUSH=1

usage() {
  echo "Usage: $0 [--no-push] [--mini-host user@host]" >&2
  exit 2
}
while (( $# )); do
  case "$1" in
    --no-push) DO_PUSH=0; shift ;;
    --mini-host) (( $# >= 2 )) || usage; MINI_HOST="$2"; shift 2 ;;
    *) usage ;;
  esac
done

cd "$REPO_ROOT"
[[ "$(git branch --show-current)" == main ]] || {
  echo "Release from main. To build a feature branch locally, run menubar/build_app.sh." >&2
  exit 1
}
[[ -z "$(git status --porcelain --untracked-files=no)" ]] || {
  echo "Commit tracked changes before releasing." >&2
  exit 1
}

echo "==> Running rule-chain gate (ai-limit-gate)"
(cd go-core && go run ./cmd/ai-limit-gate --repo "$REPO_ROOT")

echo "==> Testing Go and Swift"
(cd go-core && go vet ./... && go test -race -count=1 ./...)
# Swift 6 compiles with zero warnings; keep it that way (strict concurrency, deprecations).
swift test --package-path menubar --arch arm64 -Xswiftc -warnings-as-errors

RELEASE_STAGE=$(mktemp -d -t ai-limit-release)
trap 'rm -rf "$RELEASE_STAGE"' EXIT
APP="$RELEASE_STAGE/ai-limit.app"
echo "==> Building the Team-signed app and Go commands"
./menubar/build_app.sh --output "$APP"
SIGNATURE=$(codesign --display --verbose=4 "$APP" 2>&1)
[[ "$SIGNATURE" =~ TeamIdentifier=[A-Z0-9]{10} ]] || {
  echo "Deployment requires a Team-signed app." >&2
  exit 1
}
VERSION=$(plutil -extract CFBundleShortVersionString raw "$APP/Contents/Info.plist")
BUILD=$(plutil -extract CFBundleVersion raw "$APP/Contents/Info.plist")
HEAD_SHA=$(git rev-parse HEAD)

# Install from the verified archive on both hosts, with the same health check.
# Internal: every location is an explicit argument; only deploy() below calls it in a release.
_deploy_app() (
  set -euo pipefail
  local app="$1" installed="$2" stage_root="$3" health_url="$4" poll_sleep="$5" retry_sleep="$6"
  local attempt health expected_version expected_build open_err
  local proc_pattern='^/Applications/ai-limit\.app/Contents/MacOS/ai-limit($| )'
  codesign --verify --deep --strict "$app"
  lipo "$app/Contents/MacOS/ai-limit" -verify_arch "$(uname -m)"
  local app_stage
  app_stage=$(mktemp -d "$stage_root/.ai-limit-release.XXXXXX")
  trap 'if [[ -n "$app_stage" ]]; then rm -rf "$app_stage"; fi' EXIT
  ditto "$app" "$app_stage/ai-limit.app"
  codesign --verify --deep --strict "$app_stage/ai-limit.app"

  "$app/Contents/Resources/install-api-agent.sh" --bundled

  pkill -f "$proc_pattern" || true
  # Let the old app finish shutting down; LaunchServices returns -600 while it lingers.
  for ((attempt = 0; attempt < 30; attempt++)); do
    pgrep -f "$proc_pattern" >/dev/null 2>&1 || break
    sleep "$poll_sleep"
  done
  if (( attempt >= 30 )); then
    echo "The old ai-limit is still running after 3s; installing anyway." >&2
  fi
  if [[ -e "$installed" ]]; then
    mv "$installed" "$app_stage/previous.app"
  fi
  if ! mv "$app_stage/ai-limit.app" "$installed"; then
    if [[ -e "$app_stage/previous.app" ]] && ! mv "$app_stage/previous.app" "$installed"; then
      echo "Could not restore the previous app. Its backup is at $app_stage/previous.app." >&2
      app_stage=
    fi
    exit 1
  fi
  codesign --verify --deep --strict "$installed"
  for ((attempt = 1; ; attempt++)); do
    if open_err=$(open -a "$installed" 2>&1); then
      break
    fi
    if (( attempt >= 2 )); then
      echo "Could not launch $installed after $attempt attempts: $open_err" >&2
      exit 1
    fi
    echo "open -a failed (attempt $attempt), retrying: $open_err" >&2
    sleep "$retry_sleep"
  done

  expected_version=$(plutil -extract CFBundleShortVersionString raw "$installed/Contents/Info.plist")
  expected_build=$(plutil -extract CFBundleVersion raw "$installed/Contents/Info.plist")
  for ((attempt = 0; attempt < 20; attempt++)); do
    if health=$(curl --max-time 2 -fsS -- "$health_url" 2>/dev/null) &&
      [[ "$(printf '%s' "$health" | plutil -extract status raw - 2>/dev/null)" == ready &&
         "$(printf '%s' "$health" | plutil -extract version raw - 2>/dev/null)" == "$expected_version" &&
         "$(printf '%s' "$health" | plutil -extract build raw - 2>/dev/null)" == "$expected_build" ]]; then
      printf '%s\n' "$health"
      exit 0
    fi
    sleep 1
  done
  echo "The installed ai-limitd did not report ready at $expected_version ($expected_build)." >&2
  exit 1
)

# Production entry point for both AirM4 and the Mini: target, staging and health URL are fixed.
deploy() {
  _deploy_app "$1" "/Applications/ai-limit.app" "/Applications" "http://127.0.0.1:17655/health" "0.1" "1"
}

if (( DO_PUSH )); then
  echo "==> Pushing main and syncing the Mini checkout"
  git push origin main
  ssh "$MINI_HOST" "bash -se -- $HEAD_SHA" <<'REMOTE_SYNC'
set -euo pipefail
cd ~/Desktop/ai-limit
test "$(git branch --show-current)" = main
test -z "$(git status --porcelain --untracked-files=no)"
git pull --ff-only origin main
test "$(git rev-parse HEAD)" = "$1"
REMOTE_SYNC
fi

echo "==> Installing and checking /health on AirM4"
deploy "$APP"

echo "==> Installing and checking /health on $MINI_HOST"
{
  printf '#!/usr/bin/env bash\n'
  declare -f _deploy_app deploy
  printf 'deploy "$1"\n'
} > "$RELEASE_STAGE/deploy.sh"
COPYFILE_DISABLE=1 tar -czf - -C "$RELEASE_STAGE" ai-limit.app deploy.sh |
  ssh "$MINI_HOST" 'bash -c '"'"'
    set -euo pipefail
    stage=$(mktemp -d -t ai-limit-release)
    trap "rm -rf \"$stage\"" EXIT
    tar -C "$stage" -xzf -
    bash "$stage/deploy.sh" "$stage/ai-limit.app"
  '"'"
echo "RELEASE_DUAL_MAC_OK ($VERSION / $BUILD @ ${HEAD_SHA:0:7})"
