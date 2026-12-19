package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func TestCLI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("AI_LIMIT_LANG", "en")
	stamp := model.ISO(time.Now().Add(-time.Minute))
	for file, record := range map[string]row{
		".codex/sessions/1.jsonl":  {"type": "event_msg", "timestamp": stamp, "payload": row{"type": "token_count", "rate_limits": row{"primary": row{"used_percent": 21}, "secondary": row{"used_percent": 0}, "plan_type": "test_plan"}}},
		".claude/projects/1.jsonl": {"type": "assistant", "timestamp": stamp, "message": row{"model": "claude-test", "content": "SECRET", "usage": row{"input_tokens": 100, "cache_creation_input_tokens": 2, "cache_read_input_tokens": 300, "output_tokens": 2000}}},
	} {
		b, _ := json.Marshal(record)
		if e := store.AtomicWrite(filepath.Join(home, file), b); e != nil {
			t.Fatal(e)
		}
	}
	var buf bytes.Buffer
	invoke := func(args ...string) string {
		buf.Reset()
		if run(t.Context(), append([]string{"--local-only"}, args...), &buf, io.Discard, false) != 0 {
			t.Fatal("nonzero exit")
		}
		if strings.Contains(buf.String(), "SECRET") {
			t.Fatal("leaked transcript")
		}
		return buf.String()
	}
	out := invoke("--detail", "--days", "3")
	for _, s := range []string{"last 3 days", "claude-test", "Calls: 1", "Input:      402", "Total output: 2.0K", "Net input (non-cache): 102", "Test Plan", "left 79%", "API credits"} {
		if !strings.Contains(out, s) {
			t.Error("missing", s)
		}
	}
	t.Setenv("AI_LIMIT_LANG", "zh")
	if !strings.Contains(invoke("--all", "--days", "0"), "总输出: 2.0K") {
		t.Fatal("all flag")
	}
	var quota model.Quota
	if json.Unmarshal([]byte(invoke("--json")), &quota) != nil || quota.Module != model.Module || quota.Providers["codex"]["5h_left"] != 79.0 {
		t.Fatal("json")
	}
	if run(t.Context(), []string{"--days", "none"}, &buf, io.Discard, false) != 2 {
		t.Fatal("bad flags")
	}
}
func TestReset(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local)
	r := report{now: now}
	for n, label := range map[int]string{0: "today", 1: "tomorrow", 2: "2 days", 5: "next Mon", 20: "Jan 5"} {
		if s := r.reset(now.AddDate(0, 0, n)); !strings.HasPrefix(s, label) {
			t.Fatal(s)
		}
	}
}

// The plain text fixtures come from usage.py's render functions with the
// same synthetic collector data as the Python aggregate fixture.
func TestPythonTables(t *testing.T) {
	var q model.Quota
	raw, err := os.ReadFile("../../internal/server/testdata/quota.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	totals := map[string]*model.Tokens{
		"claude-beta":  {Input: 10, Output: 1234, CacheRead: 60, CacheCreate: 30, Calls: 1, Days: map[string]bool{"1": true}},
		"claude-alpha": {Input: 45, Output: 2000, Calls: 2, Days: map[string]bool{"1": true, "2": true}},
	}
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			b, e := os.ReadFile("testdata/" + lang + ".txt")
			if e != nil {
				t.Fatal(e)
			}
			var buf bytes.Buffer
			now := model.Time(q.ObservedAt)
			r := report{out: &buf, zh: lang == "zh", now: now}
			r.claude(totals, now, 7, true, q.Providers["claude"])
			r.credits(q.APICredits.Providers)
			r.codex(q.Providers["codex"])
			r.sep()
			r.print("")
			want := strings.Split(strings.ReplaceAll(string(b), "12-17 05:20 UTC", dt(now)), "\n")
			got := strings.Split(buf.String(), "\n")
			for i := range min(len(want), len(got)) {
				if want[i] != got[i] {
					t.Errorf("line %d: want %q, got %q", i+1, want[i], got[i])
				}
			}
			if len(want) != len(got) {
				t.Fatal("line count", len(want), len(got))
			}
		})
	}
}
