package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/engine"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

type ack struct {
	OK    bool            `json:"ok"`
	Pages map[string]bool `json:"pages"`
}

// fakeBridge records calls so the line protocol can be tested without any
// network probe, browser launch, or loopback listener.
type fakeBridge struct {
	inputs      []engine.MenuInput
	pageCalls   int
	refreshErr  []error
	pages       map[string]bool
	hadDeadline []bool
}

func (f *fakeBridge) RefreshPages(context.Context) map[string]bool {
	f.pageCalls++
	return f.pages
}

func (f *fakeBridge) Refresh(ctx context.Context, in engine.MenuInput) error {
	_, ok := ctx.Deadline()
	f.hadDeadline = append(f.hadDeadline, ok)
	f.inputs = append(f.inputs, in)
	if len(f.refreshErr) == 0 {
		return nil
	}
	err := f.refreshErr[0]
	f.refreshErr = f.refreshErr[1:]
	return err
}

func decodeAcks(t *testing.T, out []byte) []ack {
	t.Helper()
	var acks []ack
	d := json.NewDecoder(bytes.NewReader(out))
	for {
		var a ack
		if err := d.Decode(&a); errors.Is(err, io.EOF) {
			return acks
		} else if err != nil {
			t.Fatalf("bad reply stream %q: %v", out, err)
		}
		acks = append(acks, a)
	}
}

// isolatedConfig keeps every read and write under t.TempDir and never touches
// the real $HOME or XDG config directory.
func isolatedConfig(t *testing.T) engine.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	return engine.Config{Home: home, ConfigDir: filepath.Join(home, "xdg", "ai-limit")}
}

func TestServeValidPayloadContract(t *testing.T) {
	f := &fakeBridge{pages: map[string]bool{"grok": true, "openai": false}}
	in := strings.Join([]string{
		`{"profiles":[{"profile":"Chrome/Default","headers":{"grok.com":"sso=x"}}]}`,
		`{"force":true,"profiles":[]}`,
		`{}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	serve(f, strings.NewReader(in), &out)
	acks := decodeAcks(t, out.Bytes())
	if len(acks) != 3 || len(f.inputs) != 3 {
		t.Fatalf("one reply per line: acks=%v inputs=%d", acks, len(f.inputs))
	}
	for i, a := range acks {
		if !a.OK {
			t.Errorf("line %d not acknowledged", i)
		}
	}
	if acks[0].Pages != nil || acks[2].Pages != nil {
		t.Error("pages reported without force")
	}
	if f.pageCalls != 1 || !acks[1].Pages["grok"] || acks[1].Pages["openai"] {
		t.Errorf("force refresh: calls=%d pages=%v", f.pageCalls, acks[1].Pages)
	}
	if p := f.inputs[0].Profiles; len(p) != 1 || p[0].Profile != "Chrome/Default" || p[0].Headers["grok.com"] != "sso=x" {
		t.Errorf("decoded input %+v", f.inputs[0])
	}
	if !f.inputs[1].Force {
		t.Error("force flag lost")
	}
	for i, ok := range f.hadDeadline {
		if !ok {
			t.Errorf("refresh %d ran without a deadline", i)
		}
	}
	// The reply never echoes account data from the request.
	if strings.Contains(out.String(), "sso=x") || strings.Contains(out.String(), "Chrome/Default") {
		t.Fatalf("reply leaked request data: %s", out.String())
	}
	// Wire shape: "pages" is omitted when empty.
	if first, _, _ := strings.Cut(out.String(), "\n"); first != `{"ok":true}` {
		t.Fatalf("reply shape %q", first)
	}
}

func TestServeMalformedLinesFailClosed(t *testing.T) {
	f := &fakeBridge{}
	lines := []string{
		`not json`,
		`{"force":true`,
		`{"unknown":1}`,
		`{"force":"yes"}`,
		`{} {}`,
		`{"profiles":[` + strings.Repeat(`{},`, 64) + `{}]}`, // 65 profiles > 64
		``,
		`{"force":true}`, // still served after the failures
	}
	var out bytes.Buffer
	serve(f, strings.NewReader(strings.Join(lines, "\n")), &out)
	acks := decodeAcks(t, out.Bytes())
	if len(acks) != len(lines) {
		t.Fatalf("got %d replies for %d lines", len(acks), len(lines))
	}
	for i, a := range acks[:len(lines)-1] {
		if a.OK || a.Pages != nil {
			t.Errorf("malformed line %d (%q) acknowledged: %+v", i, lines[i], a)
		}
	}
	if !acks[len(lines)-1].OK {
		t.Error("valid line after failures was rejected")
	}
	if len(f.inputs) != 1 || f.pageCalls != 1 {
		t.Fatalf("bridge driven by malformed input: refresh=%d pages=%d", len(f.inputs), f.pageCalls)
	}
}

func TestServeRefreshErrorPropagates(t *testing.T) {
	f := &fakeBridge{refreshErr: []error{context.DeadlineExceeded, nil}, pages: map[string]bool{"openai": true}}
	var out bytes.Buffer
	serve(f, strings.NewReader("{\"force\":true}\n{}\n"), &out)
	acks := decodeAcks(t, out.Bytes())
	if len(acks) != 2 || acks[0].OK || !acks[1].OK {
		t.Fatalf("error not reported per line: %+v", acks)
	}
	// Page outcomes are still reported when the quota refresh fails.
	if !acks[0].Pages["openai"] {
		t.Fatalf("page outcome dropped on refresh error: %+v", acks[0])
	}
}

func TestServeEmptyInput(t *testing.T) {
	f := &fakeBridge{}
	var out bytes.Buffer
	serve(f, strings.NewReader(""), &out)
	if out.Len() != 0 || len(f.inputs) != 0 || f.pageCalls != 0 {
		t.Fatalf("empty stdin produced work: %q", out.String())
	}
}

func TestServeOversizedLineStops(t *testing.T) {
	f := &fakeBridge{}
	huge := `{"profiles":[{"profile":"` + strings.Repeat("a", 2<<20) + `"}]}`
	var out bytes.Buffer
	serve(f, strings.NewReader("{}\n"+huge+"\n{}\n"), &out)
	acks := decodeAcks(t, out.Bytes())
	if len(acks) != 1 || !acks[0].OK || len(f.inputs) != 1 {
		t.Fatalf("line beyond the 2 MiB scanner bound was not refused: %+v", acks)
	}
}

type failWriter struct{ writes int }

func (w *failWriter) Write([]byte) (int, error) { w.writes++; return 0, errors.New("closed pipe") }

func TestServeStopsWhenReplyFails(t *testing.T) {
	f := &fakeBridge{}
	w := &failWriter{}
	serve(f, strings.NewReader("{}\n{}\n{}\n"), w)
	if w.writes != 1 || len(f.inputs) != 1 {
		t.Fatalf("kept serving after a broken reply pipe: writes=%d refreshes=%d", w.writes, len(f.inputs))
	}
}

// produce with the real bridge is only driven with inputs that never reach a
// network probe: malformed lines and an empty stream.
func TestProduceRealBridgeRejectsMalformed(t *testing.T) {
	cfg := isolatedConfig(t)
	var out bytes.Buffer
	produce(cfg, strings.NewReader("nope\n{\"x\":1}\n"), &out)
	acks := decodeAcks(t, out.Bytes())
	if len(acks) != 2 || acks[0].OK || acks[1].OK {
		t.Fatalf("real bridge acknowledged malformed input: %+v", acks)
	}
	if _, err := os.Stat(filepath.Join(cfg.Home, ".ai-limit-menubar-cache.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("malformed input published a widget cache")
	}
}

// The background producer may wait for slow billing endpoints, but never
// shortens a longer configured budget, and the line deadline covers it.
func TestBridgeConfigRaisesCreditsTimeout(t *testing.T) {
	if got := bridgeConfig(engine.DefaultConfig()).CreditsTimeout; got != 35*time.Second {
		t.Fatalf("default credits timeout = %v, want 35s", got)
	}
	if got := bridgeConfig(engine.Config{CreditsTimeout: 45 * time.Second}).CreditsTimeout; got != 45*time.Second {
		t.Fatalf("longer credits timeout lowered to %v", got)
	}
	if engine.DefaultConfig().CreditsTimeout != 7*time.Second {
		t.Fatal("daemon foreground credits budget changed")
	}
	if got := bridgeConfig(engine.DefaultConfig()).ProviderTimeout; got != 10*time.Second {
		t.Fatalf("default provider timeout = %v, want 10s", got)
	}
	if got := bridgeConfig(engine.Config{ProviderTimeout: 12 * time.Second}).ProviderTimeout; got != 12*time.Second {
		t.Fatalf("longer provider timeout lowered to %v", got)
	}
	if engine.DefaultConfig().ProviderTimeout != 5*time.Second {
		t.Fatal("daemon foreground provider budget changed")
	}
	if refreshTimeout < bridgeCreditsTimeout+4*time.Second || refreshTimeout >= 50*time.Second {
		t.Fatalf("refresh timeout %v does not fit between credits fetch and app timeout", refreshTimeout)
	}
}

func grokReading(t *testing.T) []byte {
	t.Helper()
	now := time.Now()
	used := 25.0
	b, err := json.Marshal(store.Reading{
		Format: store.PageFormat, Provider: "grok", Source: store.PageSource("grok"),
		Account: "acct", ObservedAt: model.ISO(now), Used: &used, Reset: model.ISO(now.Add(24 * time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRunImportPage(t *testing.T) {
	cfg := isolatedConfig(t)
	dir := store.ConfigDir(cfg.Home)
	if !strings.HasPrefix(dir, cfg.Home) {
		t.Fatalf("config dir escaped temp home: %s", dir)
	}
	importPage := func(stdin io.Reader) (int, string) {
		var stdout, stderr bytes.Buffer
		code := run(cfg, []string{"import-page"}, stdin, &stdout, &stderr)
		if stdout.Len() != 0 {
			t.Errorf("import-page wrote to stdout: %q", stdout.String())
		}
		return code, stderr.String()
	}

	// No Grok profile is configured yet: the reading is refused.
	if code, msg := importPage(bytes.NewReader(grokReading(t))); code != 1 || !strings.Contains(msg, "Grok Chrome profile") {
		t.Fatalf("unbound import: code=%d msg=%q", code, msg)
	}
	if err := store.AtomicWrite(filepath.Join(dir, "grok-chrome-profile"), []byte("Default\n")); err != nil {
		t.Fatal(err)
	}
	if code, msg := importPage(bytes.NewReader(grokReading(t))); code != 0 || msg != "" {
		t.Fatalf("valid import: code=%d msg=%q", code, msg)
	}
	saved, err := (&store.Pages{Dir: dir}).Load("grok")
	if err != nil || saved == nil || *saved.Reading.Used != 25 || saved.Binding[0] != "Default" {
		t.Fatalf("saved reading %+v / %v", saved, err)
	}

	for name, tc := range map[string]struct {
		stdin io.Reader
		want  string
	}{
		"empty":        {strings.NewReader(""), store.ErrInvalid.Error()},
		"malformed":    {strings.NewReader(`{"format":`), store.ErrInvalid.Error()},
		"not utf8":     {bytes.NewReader([]byte{'{', 0xff, '}'}), store.ErrInvalid.Error()},
		"oversized":    {bytes.NewReader(bytes.Repeat([]byte(" "), 4097)), store.ErrTooLarge.Error()},
		"wrong format": {strings.NewReader(`{"format":"x"}`), "Expected an ai-limit website reading"},
		"read error":   {io.MultiReader(strings.NewReader("{"), errReader{}), "stdin broke"},
	} {
		t.Run(name, func(t *testing.T) {
			code, msg := importPage(tc.stdin)
			if code != 1 || !strings.Contains(msg, tc.want) {
				t.Fatalf("code=%d msg=%q want %q", code, msg, tc.want)
			}
		})
	}
	// Refused imports never overwrite the bound reading.
	if s, err := (&store.Pages{Dir: dir}).Load("grok"); err != nil || s == nil || *s.Reading.Used != 25 {
		t.Fatalf("refused import replaced reading: %+v / %v", s, err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("stdin broke") }

func TestRunOversizedImportReadsAtMostLimit(t *testing.T) {
	cfg := isolatedConfig(t)
	src := &countingReader{}
	var stderr bytes.Buffer
	if code := run(cfg, []string{"import-page"}, src, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), store.ErrTooLarge.Error()) {
		t.Fatalf("unbounded stdin accepted: code=%d msg=%q", code, stderr.String())
	}
	if src.n != 4097 {
		t.Fatalf("read %d bytes from an endless stdin, want 4097", src.n)
	}
}

type countingReader struct{ n int }

func (c *countingReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	c.n += len(p)
	return len(p), nil
}

func TestRunArgumentsAndHome(t *testing.T) {
	cfg := isolatedConfig(t)
	var stdout, stderr bytes.Buffer
	if code := run(engine.Config{}, nil, strings.NewReader("{}\n"), &stdout, &stderr); code != 1 || stdout.Len() != 0 {
		t.Fatalf("empty home: code=%d", code)
	}
	for _, args := range [][]string{{"bogus"}, {"import-page", "extra"}, {"a", "b"}} {
		if code := run(cfg, args, strings.NewReader("{}\n"), &stdout, &stderr); code != 2 {
			t.Errorf("args %q: code=%d want 2", args, code)
		}
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("usage errors wrote output: %q %q", stdout.String(), stderr.String())
	}
	// No arguments runs the line producer; malformed lines never reach a probe.
	if code := run(cfg, nil, strings.NewReader("bad\n"), &stdout, &stderr); code != 0 || strings.TrimSpace(stdout.String()) != `{"ok":false}` {
		t.Fatalf("producer mode: code=%d out=%q", code, stdout.String())
	}
}
