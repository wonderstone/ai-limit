#!/usr/bin/env bash
# Preserve the Apple Team designated requirement used by the installed bundle.
set -euo pipefail
export LC_ALL=C

MENUBAR="$(cd "$(dirname "$0")" && pwd)"
APP=
BUNDLE_ID=com.zhuchenxi.ai-limit
TEAM_ID=${AI_LIMIT_TEAM_ID:-N86HJH9M97}
IDENTITY=${AI_LIMIT_SIGN_IDENTITY:-}
ALLOW_ADHOC=0

usage() {
  echo "Usage: $0 [PATH/ai-limit.app] [--team-id TEAM] [--identity IDENTITY] [--allow-adhoc]" >&2
  exit 2
}
die() { echo "Sign ai-limit.app: $*" >&2; exit 1; }

while (( $# )); do
  case "$1" in
    --team-id) (( $# >= 2 )) || usage; TEAM_ID="$2"; shift 2 ;;
    --identity) (( $# >= 2 )) || usage; IDENTITY="$2"; shift 2 ;;
    --allow-adhoc) ALLOW_ADHOC=1; shift ;;
    --*) usage ;;
    *) [[ -z "$APP" ]] || usage; APP="$1"; shift ;;
  esac
done
APP=${APP:-"$MENUBAR/dist/ai-limit.app"}
[[ "$TEAM_ID" =~ ^[A-Z0-9]{10}$ ]] || die "invalid Apple Team ID"
[[ -d "$APP" && "$APP" == *.app && ! -L "$APP" ]] || die "expected an app bundle at $APP"
PLIST="$APP/Contents/Info.plist"
[[ "$(plutil -extract CFBundleIdentifier raw "$PLIST")" == "$BUNDLE_ID" ]] ||
  die "unexpected bundle ID"
[[ "$(plutil -extract CFBundleExecutable raw "$PLIST")" == ai-limit &&
   -x "$APP/Contents/MacOS/ai-limit" ]] || die "unexpected executable"

find_team_identity() {
  local identities certs hash subject
  identities=$(security find-identity -v -p codesigning) || return 1
  certs=$(security find-certificate -a -Z -c 'Apple Development' -p 2>/dev/null || true)
  certs+=$'\n'$(security find-certificate -a -Z -c 'Developer ID Application' -p 2>/dev/null || true)
  while IFS= read -r hash; do
    subject=$(printf '%s\n' "$certs" | awk -v hash="$hash" '
      /^SHA-1 hash:/ { wanted = toupper($3) == hash; next }
      wanted && /^-----BEGIN CERTIFICATE-----/ { pem = 1 }
      pem { print }
      pem && /^-----END CERTIFICATE-----/ { exit }
    ' | openssl x509 -noout -subject -nameopt RFC2253 2>/dev/null) || continue
    if [[ "$subject" =~ (^|[,=])OU=${TEAM_ID}(,|$) ]]; then
      printf '%s\n' "$hash"
      return 0
    fi
  done < <(printf '%s\n' "$identities" | awk '
    /"(Apple Development:|Developer ID Application:)/ && length($2) == 40 && $2 ~ /^[a-fA-F0-9]+$/ {
      print toupper($2)
    }
  ')
  return 1
}

REQ_ARGS=()
if [[ "$IDENTITY" == '-' ]]; then
  (( ALLOW_ADHOC )) || die "pass --allow-adhoc to use an ad-hoc identity"
elif [[ -z "$IDENTITY" ]]; then
  if ! IDENTITY=$(find_team_identity); then
    (( ALLOW_ADHOC )) || die "no available Apple signing identity for Team $TEAM_ID"
    IDENTITY=-
    echo "Using ad-hoc signing because Team $TEAM_ID has no available identity." >&2
  fi
fi

if [[ "$IDENTITY" != '-' ]]; then
  REQUIREMENT="identifier \"$BUNDLE_ID\" and anchor apple generic and certificate leaf[subject.OU] = \"$TEAM_ID\""
  REQ_ARGS=(--requirements "=designated => $REQUIREMENT")
fi

for helper in "$APP/Contents/Helpers/"*; do
  [[ -e "$helper" ]] || continue
  [[ -f "$helper" && ! -L "$helper" ]] || die "unexpected helper at $helper"
  codesign --force --sign "$IDENTITY" --timestamp=none "$helper"
done
codesign --force --sign "$IDENTITY" --timestamp=none ${REQ_ARGS[@]+"${REQ_ARGS[@]}"} "$APP"
codesign --verify --deep --strict "$APP"

if [[ "$IDENTITY" != '-' ]]; then
  codesign --verify --strict -R "=$REQUIREMENT" "$APP"
  # Strict validation also evaluates the bundle's embedded designated
  # requirement explicitly and rejects a requirement pinned to a cdhash.
  ACTUAL=$(codesign --display -r- "$APP" 2>&1)
  [[ "$ACTUAL" == *"designated => identifier \"$BUNDLE_ID\" and anchor apple generic and certificate leaf[subject.OU] = "* &&
     "$ACTUAL" != *cdhash* ]] || die "unexpected designated requirement"
  echo "Signed $APP with Apple Team $TEAM_ID"
else
  echo "Signed $APP ad hoc"
fi
