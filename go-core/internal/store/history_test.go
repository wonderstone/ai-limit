package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

// writeAt writes a file under a t.TempDir tree and pins its modification time.
func writeAt(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func tokenCount(ts time.Time, used float64) string {
	b, _ := json.Marshal(row{"type": "event_msg", "timestamp": model.ISO(ts),
		"payload": row{"type": "token_count", "rate_limits": row{"primary": row{"used_percent": used}}}})
	return string(b)
}

func usedPercent(limits model.Object) any { return model.Obj(limits["primary"])["used_percent"] }

func TestLatestCodexPicksNewestQuotaEvent(t *testing.T) {
	home := t.TempDir()
	now := time.Now().Truncate(time.Second)
	sessions := filepath.Join(home, ".codex", "sessions")

	old := strings.Join([]string{
		tokenCount(now.Add(-3*time.Hour), 10),
		`{"type":"response_item","payload":{"type":"message","content":"hello"}}`,
	}, "\n") + "\n"
	writeAt(t, filepath.Join(sessions, "2026", "12", "21", "old.jsonl"), old, now.Add(-2*time.Hour))

	newest := strings.Join([]string{
		tokenCount(now.Add(-time.Hour), 40),
		`{"type":"event_msg","timestamp":"` + model.ISO(now) + `","payload":{"type":"token_count","rate_limits":{}}}`, // empty limits ignored
		`{"type":"turn_context","timestamp":"` + model.ISO(now) + `","payload":{"type":"token_count","rate_limits":{"x":1}}}`,
		`{"token_count" corrupt line`,
		`{"type":"event_msg","timestamp":"bad","payload":{"type":"token_count","rate_limits":{"x":1}}}`,
		tokenCount(now.Add(-30*time.Minute), 55),
	}, "\n") // no trailing newline on the last event
	writeAt(t, filepath.Join(sessions, "2026", "12", "22", "new.jsonl"), newest, now)

	// Ignored: wrong suffix, and a symlink to a valid session.
	writeAt(t, filepath.Join(sessions, "notes.json"), tokenCount(now, 99)+"\n", now)
	if err := os.Symlink(filepath.Join(sessions, "2026", "12", "22", "new.jsonl"), filepath.Join(sessions, "link.jsonl")); err != nil {
		t.Fatal(err)
	}

	ts, limits, err := LatestCodex(t.Context(), home)
	if err != nil || !ts.Equal(now.Add(-30*time.Minute)) || usedPercent(limits) != 55.0 {
		t.Fatalf("latest=%v limits=%v err=%v", ts, limits, err)
	}
}

func TestLatestCodexEscapedFieldsAndOrdering(t *testing.T) {
	home := t.TempDir()
	now := time.Now().Truncate(time.Second)
	sessions := filepath.Join(home, ".codex", "sessions")
	// A writer may escape characters; the cheap pre-filter must not drop it.
	escaped := `{"type":"event_msg","timestamp":"` + model.ISO(now.Add(-time.Hour)) +
		`","payload":{"type":"\u0074oken_count","rate_limits":{"primary":{"used_percent":21}}}}` + "\n"
	writeAt(t, filepath.Join(sessions, "a.jsonl"), escaped, now)
	// Modified before the newest observation: an append-only log cannot hold
	// a newer event, so it is not read even though its content claims one.
	writeAt(t, filepath.Join(sessions, "b.jsonl"), tokenCount(now, 99)+"\n", now.Add(-2*time.Hour))

	ts, limits, err := LatestCodex(t.Context(), home)
	if err != nil || !ts.Equal(now.Add(-time.Hour)) || usedPercent(limits) != 21.0 {
		t.Fatalf("latest=%v limits=%v err=%v", ts, limits, err)
	}
}

func TestLatestCodexEmptyMissingAndCanceled(t *testing.T) {
	home := t.TempDir()
	if ts, limits, err := LatestCodex(t.Context(), home); err != nil || !ts.IsZero() || limits != nil {
		t.Fatalf("missing sessions dir: %v %v %v", ts, limits, err)
	}
	sessions := filepath.Join(home, ".codex", "sessions")
	writeAt(t, filepath.Join(sessions, "empty.jsonl"), "", time.Now())
	writeAt(t, filepath.Join(sessions, "chat.jsonl"), `{"type":"response_item"}`+"\n", time.Now())
	if ts, limits, err := LatestCodex(t.Context(), home); err != nil || !ts.IsZero() || limits != nil {
		t.Fatalf("no quota events: %v %v %v", ts, limits, err)
	}
	writeAt(t, filepath.Join(sessions, "q.jsonl"), tokenCount(time.Now(), 1)+"\n", time.Now())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, limits, err := LatestCodex(ctx, home); err == nil || limits != nil {
		t.Fatalf("canceled scan: %v %v", limits, err)
	}
}

func TestCodexTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	content := "aaaa\nbbbb\ncccc\n"
	writeAt(t, path, content, time.Now())

	buf, lines := codexTail(path, 1<<20, nil)
	if string(buf) != content || string(lines) != content {
		t.Fatalf("whole file: %q %q", buf, lines)
	}
	// A bounded tail drops the partial first line.
	buf, lines = codexTail(path, 7, buf)
	if string(buf) != "b\ncccc\n" || string(lines) != "cccc\n" {
		t.Fatalf("bounded tail: %q %q", buf, lines)
	}
	// A tail that starts exactly on a line boundary still drops one line,
	// because the reader cannot know it is complete.
	_, lines = codexTail(path, 5, nil)
	if string(lines) != "" {
		t.Fatalf("boundary tail: %q", lines)
	}
	// The read buffer is reused when it is large enough.
	reuse := make([]byte, 0, 64)
	buf, _ = codexTail(path, 64, reuse)
	if &buf[:1][0] != &reuse[:1][0] {
		t.Fatal("buffer not reused")
	}

	if err := os.Symlink(path, filepath.Join(dir, "link.jsonl")); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{"missing": filepath.Join(dir, "none.jsonl"), "symlink": filepath.Join(dir, "link.jsonl"), "directory": dir} {
		buf, lines := codexTail(p, 64, []byte("stale"))
		if len(buf) != 0 || lines != nil {
			t.Errorf("%s: %q %q", name, buf, lines)
		}
	}
}

func assistant(ts time.Time, modelName string, in, out, create, read int64) string {
	b, _ := json.Marshal(row{"type": "assistant", "timestamp": model.ISO(ts), "message": row{
		"model": modelName, "content": "PRIVATE",
		"usage": row{"input_tokens": in, "output_tokens": out, "cache_creation_input_tokens": create, "cache_read_input_tokens": read},
	}})
	return string(b)
}

func TestClaudeUsageAggregates(t *testing.T) {
	home := t.TempDir()
	now := time.Now().Truncate(time.Second)
	since := now.Add(-48 * time.Hour)
	projects := filepath.Join(home, ".claude", "projects")
	day1, day2 := now.Add(-30*time.Hour), now.Add(-time.Hour)

	long := `{"type":"assistant","timestamp":"` + model.ISO(day2) + `","pad":"` + strings.Repeat("x", 200<<10) +
		`","message":{"model":"opus","usage":{"input_tokens":1000}}}`
	lines := []string{
		assistant(day1, "opus", 1, 2, 3, 4),
		assistant(day2, "opus", 10, 20, 30, 40),
		assistant(day2, "", 5, 5, 0, 0),
		`{"type":"user","timestamp":"` + model.ISO(day2) + `","message":{"usage":{"input_tokens":999}}}`,
		`{corrupt`,
		``,
		assistant(now.Add(-72*time.Hour), "opus", 999, 0, 0, 0),                        // before since
		`{"type":"assistant","message":{"model":"opus","usage":{"input_tokens":999}}}`, // no timestamp
		long,                                  // longer than the 64 KiB read buffer
		assistant(day2, "sonnet", 7, 0, 0, 0), // final line without newline
	}
	writeAt(t, filepath.Join(projects, "p1", "s.jsonl"), strings.Join(lines, "\n"), now)
	writeAt(t, filepath.Join(projects, "p2", "notes.txt"), assistant(day2, "opus", 999, 0, 0, 0)+"\n", now)
	// Not modified since the window opened: skipped without reading.
	writeAt(t, filepath.Join(projects, "p3", "old.jsonl"), assistant(day2, "opus", 999, 0, 0, 0)+"\n", since.Add(-time.Hour))

	got, err := ClaudeUsage(t.Context(), home, since)
	if err != nil {
		t.Fatal(err)
	}
	opus := got["opus"]
	if opus == nil || opus.Input != 1011 || opus.Output != 22 || opus.CacheCreate != 33 || opus.CacheRead != 44 || opus.Calls != 3 {
		t.Fatalf("opus totals %+v", opus)
	}
	d1, d2 := day1.Local().Format(time.DateOnly), day2.Local().Format(time.DateOnly)
	if !opus.Days[d1] || !opus.Days[d2] {
		t.Fatalf("opus days %v", opus.Days)
	}
	if u := got["unknown"]; u == nil || u.Input != 5 || u.Calls != 1 {
		t.Fatalf("unnamed model %+v", u)
	}
	if s := got["sonnet"]; s == nil || s.Input != 7 || s.Calls != 1 {
		t.Fatalf("unterminated final line %+v", s)
	}
	if len(got) != 3 {
		t.Fatalf("unexpected models %v", got)
	}
}

func TestClaudeUsageSkipsOverlongLine(t *testing.T) {
	home := t.TempDir()
	now := time.Now().Truncate(time.Second)
	huge := `{"type":"assistant","timestamp":"` + model.ISO(now) + `","pad":"` + strings.Repeat("x", 8<<20) +
		`","message":{"model":"opus","usage":{"input_tokens":999}}}`
	content := huge + "\n" + assistant(now, "opus", 1, 0, 0, 0) + "\n"
	writeAt(t, filepath.Join(home, ".claude", "projects", "p", "s.jsonl"), content, now)
	got, err := ClaudeUsage(t.Context(), home, now.Add(-time.Hour))
	if err != nil || got["opus"] == nil || got["opus"].Input != 1 || got["opus"].Calls != 1 {
		t.Fatalf("line beyond 8 MiB was decoded or broke the scan: %+v %v", got["opus"], err)
	}
}

func TestClaudeUsageMissingAndCanceled(t *testing.T) {
	home := t.TempDir()
	got, err := ClaudeUsage(t.Context(), home, time.Time{})
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("missing projects: %v %v", got, err)
	}
	writeAt(t, filepath.Join(home, ".claude", "projects", "p", "s.jsonl"), assistant(time.Now(), "opus", 1, 0, 0, 0)+"\n", time.Now())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := ClaudeUsage(ctx, home, time.Time{}); err == nil || len(got) != 0 {
		t.Fatalf("canceled scan: %v %v", got, err)
	}
}

func TestScanVisitsOnlyWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Truncate(time.Second)
	writeAt(t, filepath.Join(dir, "a.jsonl"), strings.Join([]string{
		`{"type":"x","timestamp":"` + model.ISO(now.Add(-time.Hour)) + `"}`,
		`{"type":"y","timestamp":"` + model.ISO(now) + `"}`,
		`[1,2]`,
	}, "\n")+"\n", now)
	var seen []string
	if err := scan(t.Context(), dir, now, func(ts time.Time, e event) {
		if !ts.Equal(now) {
			t.Errorf("visited %v", ts)
		}
		seen = append(seen, e.Type)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(seen, ",") != "y" {
		t.Fatalf("visited %v", seen)
	}
}

func TestClaudeOrganizationTier(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	if ClaudeOrganizationTier(home, "org-1") != "" {
		t.Fatal("missing file")
	}
	writeAt(t, path, `{"oauthAccount":{"organizationUuid":"org-1","organizationRateLimitTier":"default_claude_max_20x"},"other":"PRIVATE"}`, time.Now())
	if v := ClaudeOrganizationTier(home, "org-1"); v != "default_claude_max_20x" {
		t.Fatal(v)
	}
	if ClaudeOrganizationTier(home, "org-2") != "" {
		t.Fatal("tier from a different organization")
	}
	if ClaudeOrganizationTier(home, "") != "" {
		t.Fatal("empty organization matched")
	}
	writeAt(t, path, `{"oauthAccount":{"organizationUuid":"","organizationRateLimitTier":"x"}}`, time.Now())
	if ClaudeOrganizationTier(home, "") != "" {
		t.Fatal("empty organization matched an empty file id")
	}
	writeAt(t, path, `{"oauthAccount":`, time.Now())
	if ClaudeOrganizationTier(home, "org-1") != "" {
		t.Fatal("corrupt config")
	}
	writeAt(t, path, `{"oauthAccount":{"organizationUuid":"org-1","organizationRateLimitTier":"x"},"pad":"`+strings.Repeat("x", 4<<20)+`"}`, time.Now())
	if ClaudeOrganizationTier(home, "org-1") != "" {
		t.Fatal("oversized config read")
	}
}

func TestConfigDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	if d := ConfigDir(home); d != filepath.Join(home, ".config", "ai-limit") {
		t.Fatal(d)
	}
	xdg := filepath.Join(home, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if d := ConfigDir(home); d != filepath.Join(xdg, "ai-limit") {
		t.Fatal(d)
	}
}
