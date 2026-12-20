package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	modelPath  = "go-core/internal/model/model.go"
	clientPath = "go-core/internal/providers/client.go"
)

func writeFile(t *testing.T, root, name, contents string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	// Git hooks can export the caller's index and worktree to child processes.
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY"} {
		if value, ok := os.LookupEnv(key); ok {
			t.Setenv(key, value)
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	root := t.TempDir()
	git(t, root, "init", "-q")
	writeFile(t, root, modelPath, "package model\nconst (\n Version = \"1.2.3\"\n Build = \"42\"\n)\n")
	writeFile(t, root, clientPath, "package providers\nconst UserAgent = \"ai-limit/1.2.3\"\n")
	writeFile(t, root, "browser/page-refresh/read.js", "")
	writeFile(t, root, "go-core/cmd/ai-limit-gate/main.go", "package main\n// ops-console")
	writeFile(t, root, "go-core/sample_test.go", "package sample\n// ops_console")
	writeFile(t, root, "install.sh", "  # lipo -verify_arch\nlipo \"$bin\" -verify_arch arm64 # avoid lipo -verify_arch\n")
	git(t, root, "add", "-f", ".")
	return root
}

// Assert the exit status and the complete list so an unrelated failure cannot
// accidentally make a negative test pass.
func verify(t *testing.T, root string, count int, failure string, flags ...string) {
	t.Helper()
	var out, stderr bytes.Buffer
	code := run(append([]string{"--repo", root, "--json"}, flags...), &out, &stderr)
	var result report
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("invalid summary: %v, stdout %q, stderr %q", err, out.String(), stderr.String())
	}
	wantCode := 0
	if failure != "" {
		wantCode = 1
	}
	if code != wantCode || result.Passed != (failure == "") || len(result.Checks) != count {
		t.Fatalf("exit %d, want %d with %q failing: %s", code, wantCode, failure, out.String())
	}
	var failed []string
	for _, c := range result.Checks {
		if !c.Passed {
			if c.Error == "" {
				t.Fatalf("missing diagnostic for %s", c.Name)
			}
			failed = append(failed, c.Name)
		}
	}
	if strings.Join(failed, ",") != failure {
		t.Fatalf("want failure %q: %s", failure, out.String())
	}
}

func TestPass(t *testing.T) {
	root := fixture(t)
	writeFile(t, root, "untracked.py", "")
	verify(t, root, 5, "")
	t.Chdir(filepath.Join(root, "go-core"))
	var out bytes.Buffer
	if code := run(nil, &out, &out); code != 0 || strings.Count(out.String(), "PASS ") != 5 {
		t.Fatalf("default invocation: exit %d: %s", code, out.String())
	}
}

func TestTrackedFiles(t *testing.T) {
	for _, name := range []string{"a.py", "nested/a.pyc", "a.rb", "line\nbreak.pl", "go-core/a.js", "menubar/sub/a.js"} {
		t.Run(name, func(t *testing.T) {
			root := fixture(t)
			writeFile(t, root, name, "")
			git(t, root, "add", "-f", "--", name)
			verify(t, root, 5, "zero_python_and_non_core")
		})
	}
}

func TestMissingGit(t *testing.T) {
	root := fixture(t)
	t.Setenv("PATH", t.TempDir())
	if err := trackedFiles(root); err == nil {
		t.Fatal("missing git must fail closed")
	}
}

func TestReadonlyBoundary(t *testing.T) {
	for _, ref := range []string{"ops_console", "ops-console"} {
		t.Run(ref, func(t *testing.T) {
			root := fixture(t)
			writeFile(t, root, "go-core/internal/extra.go", "package internal\n// "+ref)
			verify(t, root, 5, "readonly_boundary")
		})
	}
}

func TestVersionParity(t *testing.T) {
	for _, tc := range []struct{ name, path, source string }{
		{"missing version", modelPath, "const Build = \"42\" // Version = \"1.2.3\""},
		{"missing build", modelPath, "const Version = \"1.2.3\""},
		{"invalid build", modelPath, "const Version, Build = \"1.2.3\", \"42a\""},
		{"invalid version", modelPath, "const Version, Build = \"1.2\", \"42\""},
		{"duplicate version", modelPath, "const Version, Build = \"1.2.3\", \"42\"\nconst Version = \"1.2.3\""},
		{"invalid source", modelPath, "const ("},
		{"missing agent", clientPath, "// const UserAgent = \"ai-limit/1.2.3\""},
		{"mismatch", clientPath, "const UserAgent = \"ai-limit/1.2.4\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			writeFile(t, root, tc.path, "package example\n"+tc.source+"\n")
			verify(t, root, 5, "version_parity")
		})
	}
}

func TestShellSafety(t *testing.T) {
	for _, script := range []string{"scripts/release_dual_mac.sh", "menubar/build_app.sh", "install-api-agent.sh", "install.sh"} {
		t.Run(script, func(t *testing.T) {
			root := fixture(t)
			writeFile(t, root, script, "if true; then\n")
			verify(t, root, 5, "shell_script_safety")
			writeFile(t, root, script, "  /usr/bin/lipo\t-verify_arch arm64 \"$bin\"\n")
			verify(t, root, 5, "shell_script_safety")
			writeFile(t, root, script, "lipo \\\n  -verify_arch arm64 \"$bin\"\n")
			verify(t, root, 5, "shell_script_safety")
		})
	}
}

func TestPythonLeftovers(t *testing.T) {
	for _, dir := range []string{".venv", "ai_limit", "__pycache__", "menubar/__pycache__"} {
		t.Run(dir, func(t *testing.T) {
			root := fixture(t)
			if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
				t.Fatal(err)
			}
			verify(t, filepath.Join(root, "go-core"), 5, "python_leftovers")
			verify(t, root, 4, "", "--check-untracked-python=false")
			var out bytes.Buffer
			if code := run([]string{"--repo", root}, &out, &out); code != 1 || !strings.Contains(out.String(), "FAIL python_leftovers:") || !strings.Contains(out.String(), dir) {
				t.Fatalf("exit %d: %s", code, out.String())
			}
		})
	}
}
