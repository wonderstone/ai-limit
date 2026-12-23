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

const (
	releaseScript = "../../../scripts/release_dual_mac.sh"
	testHealthURL = "http://127.0.0.1:1/health"
)

func readReleaseScript(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(releaseScript)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// extractFunc returns one top-level function definition, from "\n<header>\n" through "\n<closer>\n".
func extractFunc(t *testing.T, text, header, closer string) string {
	t.Helper()
	start := strings.Index(text, "\n"+header+"\n")
	if start < 0 {
		t.Fatalf("%s not found in release_dual_mac.sh", header)
	}
	end := strings.Index(text[start:], "\n"+closer+"\n")
	if end < 0 {
		t.Fatalf("end of %s not found in release_dual_mac.sh", header)
	}
	return text[start+1 : start+end+len(closer)+2]
}

// extractDeploy returns the _deploy_app() and deploy() definitions from release_dual_mac.sh.
func extractDeploy(t *testing.T) (helper, entry string) {
	t.Helper()
	text := readReleaseScript(t)
	if strings.Contains(text, "AI_LIMIT_DEPLOY_") {
		t.Fatal("release_dual_mac.sh must not read AI_LIMIT_DEPLOY_* overrides")
	}
	return extractFunc(t, text, "_deploy_app() (", ")"), extractFunc(t, text, "deploy() {", "}")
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

	helper, entry := extractDeploy(t)
	writeFile(t, root, "deploy.fn", helper+"\n"+entry)
	// Mirror the Mac mini path: re-emit both functions with declare -f, then call the
	// internal helper directly with temp-dir arguments (the fixed deploy() is never run here).
	writeFile(t, root, "runner.sh", `set -euo pipefail
source "$1"
out="$2"
shift 2
{ printf '#!/usr/bin/env bash\n'; declare -f _deploy_app deploy; printf '_deploy_app "$@"\n'; } > "$out"
exec bash "$out" "$@"
`)

	cmd := exec.Command("/bin/bash", filepath.Join(root, "runner.sh"),
		filepath.Join(root, "deploy.fn"), filepath.Join(root, "deploy.sh"),
		app, target, apps, testHealthURL, "0.01", "0.02")
	cmd.Dir = root
	logPath := filepath.Join(root, "events.log")
	cmd.Env = []string{
		"PATH=" + stubs + ":/usr/bin:/bin",
		"HOME=" + root,
		"STUB_LOG=" + logPath,
		"STUB_STATE=" + state,
		"STUB_PGREP_RUNNING=" + pgrepRunning,
		"STUB_OPEN_FAILS=" + openFails,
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
	if r.count("curl --max-time 2 -fsS -- "+testHealthURL) == 0 {
		t.Fatalf("curl must receive the health URL after --: %q", r.events)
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

func TestReleaseScriptParses(t *testing.T) {
	if out, err := exec.Command("/bin/bash", "-n", releaseScript).CombinedOutput(); err != nil {
		t.Fatalf("bash -n release_dual_mac.sh: %v\n%s", err, out)
	}
}

func TestDeployDefaultsMatchProduction(t *testing.T) {
	text := readReleaseScript(t)
	if strings.Contains(text, "AI_LIMIT_DEPLOY_") {
		t.Fatal("release_dual_mac.sh must not read AI_LIMIT_DEPLOY_* overrides")
	}
	helper, entry := extractDeploy(t)
	wantCall := `_deploy_app "$1" "/Applications/ai-limit.app" "/Applications" "http://127.0.0.1:17655/health" "0.1" "1"`
	if body := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(entry, "deploy() {\n"), "}\n")); body != wantCall {
		t.Errorf("deploy() body = %q, want %q", body, wantCall)
	}
	for _, want := range []string{
		`local app="$1" installed="$2" stage_root="$3" health_url="$4" poll_sleep="$5" retry_sleep="$6"`,
		`curl --max-time 2 -fsS -- "$health_url"`,
		`'^/Applications/ai-limit\.app/Contents/MacOS/ai-limit($| )'`,
		`lipo "$app/Contents/MacOS/ai-limit" -verify_arch "$(uname -m)"`,
	} {
		if !strings.Contains(helper, want) {
			t.Errorf("_deploy_app() lost %s", want)
		}
	}
	for _, want := range []string{
		"\ndeploy \"$APP\"\n",
		"\n  declare -f _deploy_app deploy\n",
		"\n  printf 'deploy \"$1\"\\n'\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("release entry points lost %q", want)
		}
	}
}
