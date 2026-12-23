package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const releaseScript = "../../../scripts/release_dual_mac.sh"

// extractDeploy returns the deploy() definition from release_dual_mac.sh.
func extractDeploy(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(releaseScript)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	start := strings.Index(text, "\ndeploy() (\n")
	if start < 0 {
		t.Fatal("deploy() ( not found in release_dual_mac.sh")
	}
	end := strings.Index(text[start:], "\n)\n")
	if end < 0 {
		t.Fatal("end of deploy() not found in release_dual_mac.sh")
	}
	return text[start+1 : start+end+3]
}

// Every external command deploy() calls that could touch the real machine is stubbed.
var deployStubs = map[string]string{
	"codesign": `log codesign "$@"`,
	"lipo":     `log lipo "$@"`,
	"ditto":    `log ditto "$@"; /bin/cp -R "$1" "$2"`,
	"mv":       `log mv "$@"; exec /bin/mv "$@"`,
	"pkill":    `log pkill "$@"`,
	"pgrep": `log pgrep "$@"
n=$(bump pgrep)
[ "$n" -le "${STUB_PGREP_RUNNING:-0}" ]`,
	"open": `log open "$@"
n=$(bump open)
if [ "$n" -le "${STUB_OPEN_FAILS:-0}" ]; then
  echo "_LSOpenURLsWithCompletionHandler() failed for the application $2 with error -600." >&2
  exit 1
fi`,
	"sleep": `log sleep "$@"`,
	"curl":  `log curl "$@"; printf '{"status":"ready"}'`,
	"plutil": `case "$2" in
  CFBundleShortVersionString|version) echo 9.9.9 ;;
  CFBundleVersion|build) echo 42 ;;
  status) echo ready ;;
  *) exit 1 ;;
esac`,
	"kill": `log kill "$@"; exit 1`,
}

const stubPrelude = `#!/bin/bash
log() { printf '%s\n' "$*" >> "$STUB_LOG"; }
bump() { local f="$STUB_STATE/$1" n; n=$(/bin/cat "$f" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$f"; echo "$n"; }
`

type deployRun struct {
	err            error
	stdout, stderr string
	events         []string
	target         string
}

func runDeploy(t *testing.T, pgrepRunning, openFails string) deployRun {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("deploy() targets macOS")
	}
	root := t.TempDir()
	stubs, state, apps := filepath.Join(root, "bin"), filepath.Join(root, "state"), filepath.Join(root, "Applications")
	for _, dir := range []string{stubs, state, apps} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range deployStubs {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(stubPrelude+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	app := filepath.Join(root, "build", "ai-limit.app")
	writeFile(t, app, "Contents/MacOS/ai-limit", "new\n")
	writeFile(t, app, "Contents/Info.plist", "plist\n")
	writeFile(t, app, "Contents/Resources/install-api-agent.sh", stubPrelude+`log install-api-agent "$@"`+"\n")
	if err := os.Chmod(filepath.Join(app, "Contents/Resources/install-api-agent.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(apps, "ai-limit.app")
	writeFile(t, target, "Contents/MacOS/ai-limit", "old\n")

	writeFile(t, root, "deploy.fn", extractDeploy(t))
	// Mirror the Mac mini path: re-emit deploy with declare -f and run it standalone.
	writeFile(t, root, "runner.sh", `set -euo pipefail
source "$1"
{ printf '#!/usr/bin/env bash\n'; declare -f deploy; printf 'deploy "$1"\n'; } > "$2"
exec bash "$2" "$3"
`)

	cmd := exec.Command("/bin/bash", filepath.Join(root, "runner.sh"),
		filepath.Join(root, "deploy.fn"), filepath.Join(root, "deploy.sh"), app)
	cmd.Dir = root
	logPath := filepath.Join(root, "events.log")
	cmd.Env = []string{
		"PATH=" + stubs + ":/usr/bin:/bin",
		"HOME=" + root,
		"STUB_LOG=" + logPath,
		"STUB_STATE=" + state,
		"STUB_PGREP_RUNNING=" + pgrepRunning,
		"STUB_OPEN_FAILS=" + openFails,
		"AI_LIMIT_DEPLOY_TARGET=" + target,
		"AI_LIMIT_DEPLOY_STAGE_DIR=" + apps,
		"AI_LIMIT_DEPLOY_HEALTH_URL=http://127.0.0.1:1/health",
		"AI_LIMIT_DEPLOY_POLL_SLEEP=0.01",
		"AI_LIMIT_DEPLOY_RETRY_SLEEP=0.02",
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	run := deployRun{err: cmd.Run(), stdout: stdout.String(), stderr: stderr.String(), target: target}
	if data, err := os.ReadFile(logPath); err == nil {
		run.events = strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	return run
}

func (r deployRun) count(prefix string) int {
	n := 0
	for _, e := range r.events {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}

func (r deployRun) index(prefix string, last bool) int {
	at := -1
	for i, e := range r.events {
		if strings.HasPrefix(e, prefix) {
			at = i
			if !last {
				break
			}
		}
	}
	return at
}

func (r deployRun) mustSucceed(t *testing.T) {
	t.Helper()
	if r.err != nil {
		t.Fatalf("deploy failed: %v\nstderr: %s\nevents: %q", r.err, r.stderr, r.events)
	}
	got, err := os.ReadFile(filepath.Join(r.target, "Contents/MacOS/ai-limit"))
	if err != nil || string(got) != "new\n" {
		t.Fatalf("installed app was not replaced: %q %v", got, err)
	}
	if !strings.Contains(r.stdout, `"ready"`) {
		t.Fatalf("health JSON missing from stdout: %q", r.stdout)
	}
	if r.count("kill ") != 0 {
		t.Fatalf("deploy must not kill -9: %q", r.events)
	}
}

func TestDeployWaitsForOldAppExit(t *testing.T) {
	r := runDeploy(t, "2", "0")
	r.mustSucceed(t)
	if n := r.count("pgrep -f "); n != 3 {
		t.Fatalf("pgrep calls = %d, want 3: %q", n, r.events)
	}
	if n := r.count("sleep 0.01"); n != 2 {
		t.Fatalf("poll sleeps = %d, want 2: %q", n, r.events)
	}
	if r.index("pkill -f ", false) > r.index("pgrep ", false) {
		t.Fatalf("pgrep ran before pkill: %q", r.events)
	}
	if r.index("mv ", false) < r.index("pgrep ", true) {
		t.Fatalf("app swapped before the old process exited: %q", r.events)
	}
	if r.count("open -a ") != 1 {
		t.Fatalf("open should run once: %q", r.events)
	}
}

func TestDeployProceedsAfterBoundedWait(t *testing.T) {
	r := runDeploy(t, "1000", "0")
	r.mustSucceed(t)
	if n := r.count("pgrep -f "); n != 30 {
		t.Fatalf("pgrep calls = %d, want 30: %q", n, r.events)
	}
	if !strings.Contains(r.stderr, "still running after 3s") {
		t.Fatalf("missing lingering-process warning: %q", r.stderr)
	}
}

func TestDeployRetriesOpenOnce(t *testing.T) {
	r := runDeploy(t, "0", "1")
	r.mustSucceed(t)
	if n := r.count("open -a " + r.target); n != 2 {
		t.Fatalf("open calls = %d, want 2: %q", n, r.events)
	}
	if r.count("sleep 0.02") != 1 {
		t.Fatalf("missing retry sleep: %q", r.events)
	}
	if !strings.Contains(r.stderr, "error -600") {
		t.Fatalf("first open failure should be reported: %q", r.stderr)
	}
}

func TestDeployFailsClosedWhenOpenKeepsFailing(t *testing.T) {
	r := runDeploy(t, "0", "2")
	var exitErr *exec.ExitError
	if !errors.As(r.err, &exitErr) || exitErr.ExitCode() == 0 {
		t.Fatalf("deploy should exit non-zero, got %v\nstderr: %s", r.err, r.stderr)
	}
	if n := r.count("open -a "); n != 2 {
		t.Fatalf("open calls = %d, want 2: %q", n, r.events)
	}
	if r.count("curl ") != 0 {
		t.Fatalf("health check must not run after a failed launch: %q", r.events)
	}
	if !strings.Contains(r.stderr, "after 2 attempts") || !strings.Contains(r.stderr, "error -600") {
		t.Fatalf("launch failure not reported loudly: %q", r.stderr)
	}
}

func TestDeployDefaultsMatchProduction(t *testing.T) {
	fn := extractDeploy(t)
	for _, want := range []string{
		`"${AI_LIMIT_DEPLOY_TARGET:-/Applications/ai-limit.app}"`,
		`"${AI_LIMIT_DEPLOY_STAGE_DIR:-/Applications}"`,
		`"${AI_LIMIT_DEPLOY_HEALTH_URL:-http://127.0.0.1:17655/health}"`,
		`"${AI_LIMIT_DEPLOY_POLL_SLEEP:-0.1}"`,
		`"${AI_LIMIT_DEPLOY_RETRY_SLEEP:-1}"`,
		`'^/Applications/ai-limit\.app/Contents/MacOS/ai-limit($| )'`,
		`lipo "$app/Contents/MacOS/ai-limit" -verify_arch "$(uname -m)"`,
	} {
		if !strings.Contains(fn, want) {
			t.Errorf("deploy() lost production default %s", want)
		}
	}
}
