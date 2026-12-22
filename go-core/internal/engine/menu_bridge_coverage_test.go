package engine

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func TestDecodeMenuInput(t *testing.T) {
	in, err := DecodeMenuInput(strings.NewReader(`{"force":true,"profiles":[{"profile":"Chrome/Default","headers":{"grok.com":"sso=x"},"denied":true,
		"flow":[{"Domain":".google.com","Path":"/","Name":"SID","Value":"v","Expires":1,"Secure":true,"HTTPOnly":true}]}]}`))
	if err != nil || !in.Force || len(in.Profiles) != 1 || !in.Profiles[0].Denied ||
		in.Profiles[0].Headers["grok.com"] != "sso=x" || len(in.Profiles[0].Flow) != 1 || in.Profiles[0].Flow[0].Name != "SID" {
		t.Fatalf("valid input not decoded: %+v %v", in, err)
	}
	var many strings.Builder
	many.WriteString(`{"profiles":[`)
	for i := range 65 {
		if i > 0 {
			many.WriteByte(',')
		}
		many.WriteString(`{"profile":"Chrome/Default"}`)
	}
	many.WriteString(`]}`)
	for name, raw := range map[string]string{
		"empty":     "",
		"malformed": `{"force":`,
		"unknown":   `{"force":true,"token":"x"}`,
		"trailing":  `{"force":true} {"force":false}`,
		"garbage":   `{"force":true} x`,
		"wrongtype": `{"profiles":"Chrome/Default"}`,
		"oversized": many.String(),
	} {
		if in, err := DecodeMenuInput(strings.NewReader(raw)); err == nil || in.Force || in.Profiles != nil {
			t.Errorf("%s input accepted: %+v", name, in)
		}
	}
	if _, err := DecodeMenuInput(strings.NewReader(`{"force":true} {}`)); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("trailing document must be ErrInvalid, got %v", err)
	}
	if in, err := DecodeMenuInput(strings.NewReader(`{}` + "\n")); err != nil || in.Force || len(in.Profiles) != 0 {
		t.Fatal("empty object must decode to a zero input")
	}
}

func TestChromiumString(t *testing.T) {
	utf16le := func(s string) []byte {
		b := []byte{0}
		for _, r := range utf16.Encode([]rune(s)) {
			b = binary.LittleEndian.AppendUint16(b, r)
		}
		return b
	}
	for name, tc := range map[string]struct {
		in   []byte
		want string
	}{
		"nil":         {nil, ""},
		"prefix only": {[]byte{1}, ""},
		"latin1":      {append([]byte{1}, "tok\xe9"...), "tok\u00e9"},
		"utf16":       {utf16le(`"org-é😀"`), `"org-é😀"`},
		"utf16 odd":   {[]byte{0, 'a'}, ""},
		"unknown tag": {[]byte{2, 'a', 'b'}, ""},
		"oversized":   {append([]byte{1}, bytes.Repeat([]byte("a"), 64<<10)...), ""},
		"max size":    {append([]byte{1}, bytes.Repeat([]byte("a"), 64<<10-1)...), strings.Repeat("a", 64<<10-1)},
	} {
		if got := chromiumString(tc.in); got != tc.want {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestProfilePath(t *testing.T) {
	for label, ok := range map[string]bool{
		"Chrome/Default": true, "Chrome Canary/Default": true, "Chrome/Profile 3": true,
		"Chrome": false, "Firefox/Default": false, "Chrome/Profile x": false, "Chrome/Profile -1": false,
		"Chrome/Profile +1": false, "Chrome/../Default": false, "Chrome/Profile 99999999999": false, "Chrome/Guest": false,
	} {
		if got := profilePath("/h", label); (got != "") != ok {
			t.Errorf("%s: got %q", label, got)
		}
	}
	if got := profilePath("/h", "Chrome Canary/Profile 2"); got != filepath.Join("/h", "Library", "Application Support", "Google", "Chrome Canary", "Profile 2") {
		t.Fatal(got)
	}
}

// writeLevelDB writes a minimal live LevelDB (CURRENT, MANIFEST, one log
// batch) that crypto.ReadSnapshot accepts.
func writeLevelDB(t *testing.T, dir string, kv [][2][]byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	fragment := func(b []byte) []byte {
		h := binary.LittleEndian.AppendUint16(make([]byte, 4), uint16(len(b)))
		return append(append(h, 1), b...)
	}
	batch := binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint64(nil, 1), uint32(len(kv)))
	for _, p := range kv {
		batch = append(batch, 1)
		batch = append(binary.AppendUvarint(batch, uint64(len(p[0]))), p[0]...)
		batch = append(binary.AppendUvarint(batch, uint64(len(p[1]))), p[1]...)
	}
	for name, data := range map[string][]byte{
		"CURRENT":         []byte("MANIFEST-000002\n"),
		"MANIFEST-000002": fragment([]byte{2, 3}), // log number 3, no tables
		"000003.log":      fragment(batch),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadPlatformSession(t *testing.T) {
	const prefix = "_https://platform.openai.com\x00\x01"
	auth, org := []byte(prefix+"oai-auth:onboard"), []byte(prefix+"oai/activeOrg")
	latin := func(s string) []byte { return append([]byte{1}, s...) }
	setup := func(t *testing.T, label string, kv [][2][]byte) string {
		home := t.TempDir()
		if kv != nil {
			writeLevelDB(t, filepath.Join(profilePath(home, label), "Local Storage", "leveldb"), kv)
		}
		return home
	}
	home := setup(t, "Chrome/Default", [][2][]byte{{auth, latin(`{"accessToken":"tok-1"}`)}, {org, latin(`"org-1"`)}})
	s, ok := readPlatformSession(t.Context(), home, "Chrome/Default")
	if !ok || s.Token != "tok-1" || s.OrgID != "org-1" || s.Profile != "Chrome/Default" {
		t.Fatalf("valid platform session not read: %+v", s)
	}
	if _, ok := readPlatformSession(t.Context(), home, "Chrome/Profile 1"); ok {
		t.Fatal("missing profile accepted")
	}
	if _, ok := readPlatformSession(t.Context(), home, "Firefox/Default"); ok {
		t.Fatal("non-Chrome label accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ok := readPlatformSession(ctx, home, "Chrome/Default"); ok {
		t.Fatal("cancelled read accepted")
	}
	for name, kv := range map[string][][2][]byte{
		"missing org":   {{auth, latin(`{"accessToken":"tok"}`)}},
		"empty token":   {{auth, latin(`{"accessToken":""}`)}, {org, latin(`"org"`)}},
		"control token": {{auth, latin(`{"accessToken":"tok\n"}`)}, {org, latin(`"org"`)}},
		"bad json":      {{auth, latin(`{accessToken`)}, {org, latin(`"org"`)}},
		"bad encoding":  {{auth, append([]byte{7}, `{"accessToken":"tok"}`...)}, {org, latin(`"org"`)}},
	} {
		if s, ok := readPlatformSession(t.Context(), setup(t, "Chrome/Default", kv), "Chrome/Default"); ok {
			t.Errorf("%s accepted: %+v", name, s)
		}
	}
	// A regular file where Local Storage should be, or a corrupt CURRENT.
	home = setup(t, "Chrome/Default", nil)
	profile := profilePath(home, "Chrome/Default")
	liveFile(t, filepath.Join(profile, "Local Storage"), "not a dir")
	if _, ok := readPlatformSession(t.Context(), home, "Chrome/Default"); ok {
		t.Fatal("non-directory Local Storage accepted")
	}
	home = setup(t, "Chrome Canary/Profile 2", [][2][]byte{{auth, latin(`{"accessToken":"tok"}`)}, {org, latin(`"org"`)}})
	liveFile(t, filepath.Join(profilePath(home, "Chrome Canary/Profile 2"), "Local Storage", "leveldb", "CURRENT"), "../MANIFEST-000002")
	if _, ok := readPlatformSession(t.Context(), home, "Chrome Canary/Profile 2"); ok {
		t.Fatal("corrupt CURRENT accepted")
	}
}

func TestMenuBridgeSessions(t *testing.T) {
	type cookie = struct {
		Domain, Path, Name, Value string
		Expires                   int64
		Secure, HTTPOnly          bool
	}
	b := &MenuBridge{input: MenuInput{Profiles: []MenuProfile{
		{Profile: "Firefox", Headers: map[string]string{"chatgpt.com": "__Secure-next-auth.session-token=x", "grok.com": "sso=f", "claude.ai": "sessionKey=a; lastActiveOrg=b"}},
		{Profile: "Safari/Default", Headers: map[string]string{"grok.com": "sso=s"}},
		{Profile: "Chrome/Default", Headers: map[string]string{"grok.com": "sso=c", "claude.ai": "sessionKey=a", "runninghub.cn": "other=1", "flow.google.com": "SID=h"},
			Flow: []cookie{
				{Domain: ".google.com", Path: "/", Name: "SID", Value: "v", Expires: time.Now().Add(time.Hour).Unix(), Secure: true, HTTPOnly: true},
				{Domain: "flow.google.com", Path: "/", Name: "OSID", Value: "o"},
				{Domain: "evil.example", Path: "/", Name: "SID", Value: "x"},
				{Domain: ".google.com", Path: "/", Name: "bad name", Value: "x"},
			}},
		{Profile: "Chrome/Profile 1", Headers: map[string]string{"flow.google.com": "SID=header"},
			Flow: []cookie{{Domain: "evil.example", Path: "/", Name: "SID", Value: "x"}}},
		{Profile: "Chrome/Profile 2", Headers: map[string]string{"grok.com": "sso=bad\r\n"}},
	}}}
	profiles := func(s []providers.Session) string {
		var out []string
		for _, v := range s {
			out = append(out, v.Profile)
		}
		return strings.Join(out, ",")
	}
	if s, ok := b.sessions("grok.com"); !ok || profiles(s) != "Firefox,Chrome/Default" {
		t.Fatalf("grok sessions: %v", profiles(s))
	}
	if s, ok := b.sessions("chatgpt.com"); !ok || profiles(s) != "Firefox" {
		t.Fatalf("chatgpt sessions: %v", profiles(s))
	}
	if s, ok := b.sessions("claude.ai"); ok || len(s) != 0 {
		t.Fatalf("Firefox or incomplete Claude cookies accepted: %v", profiles(s))
	}
	// Without Rh-Accesstoken the header stays a plain session; live.go only
	// promotes a non-empty SiteToken.
	if s, ok := b.sessions("runninghub.cn"); !ok || len(s) != 1 || s[0].SiteToken != "" {
		t.Fatal("RunningHub without access token gained a site token")
	}
	s, ok := b.sessions("flow.google.com")
	if !ok || profiles(s) != "Chrome/Default,Chrome/Profile 1" {
		t.Fatalf("flow sessions: %v", profiles(s))
	}
	if len(s[0].Cookies) != 2 || s[0].Cookies[0].Expires.IsZero() || !s[0].Cookies[1].Expires.IsZero() || !s[0].Cookies[0].HttpOnly {
		t.Fatalf("flow cookie allowlist: %+v", s[0].Cookies)
	}
	if len(s[1].Cookies) != 0 || s[1].Cookie != "SID=header" {
		t.Fatal("flow header fallback lost")
	}
	if s, ok := (&MenuBridge{}).sessions("grok.com"); ok || s != nil {
		t.Fatal("empty input produced sessions")
	}
	if b.denied("Chrome/Default") || b.denied("Chrome/Unknown") {
		t.Fatal("denied lookup")
	}
}

func TestMenuCacheRow(t *testing.T) {
	failed := row{"provider": "grok", "available": false, "observed_at": "t", "error": "e", "error_code": "c", "summary": row{"x": 1}, "cookie": "PRIVATE"}
	if p := menuCacheRow("grok", failed); len(p) != 5 || p["cookie"] != nil || p["summary"] != nil {
		t.Fatalf("failure row not projected: %v", p)
	}
	summary := row{"remaining_percent": 40.0, "used_percent": 60.0, "reset_time": "r", "quota_state": "live"}
	for name, check := range map[string]func(row) bool{
		"cloudflare": func(p row) bool { return p["source"] == "browser live" },
		"google": func(p row) bool {
			return p["quota_groups"] != nil && p["quota_state"] == "live" && p["daily_left"] == 40.0 && p["daily_reset"] == "r"
		},
		"gemini": func(p row) bool { return p["left"] == 40.0 && p["used"] == 60.0 && p["reset"] == "r" },
		"grok":   func(p row) bool { return p["left"] == 40.0 && p["used"] == 60.0 && p["reset"] == "r" },
		"codex":  func(p row) bool { return p["left"] == nil && p["source"] == "web" },
	} {
		in := row{"available": true, "source": "web", "summary": summary, "groups": []any{row{"id": "g"}}}
		if p := menuCacheRow(name, in); !check(p) {
			t.Errorf("%s widget row: %v", name, p)
		}
		if _, mutated := in["left"]; mutated || in["source"] != "web" {
			t.Errorf("%s mutated its input", name)
		}
	}
	plan := row{"available": true, "remaining_percent": 30.0, "reset_time": "r", "plan": "business", "subscription_source": "copilot_plan"}
	if p := menuCacheRow("copilot", plan); p["left"] != 30.0 || p["reset"] != "r" || p["reported_plan"] != "business" {
		t.Fatalf("copilot plan row: %v", p)
	}
	plan["subscription_source"] = "inferred"
	if p := menuCacheRow("copilot", plan); p["reported_plan"] != nil {
		t.Fatal("inferred Copilot plan reported")
	}
	// An unavailable row without an error keeps its fields.
	if p := menuCacheRow("cloudflare", row{"available": false, "note": "n"}); p["note"] != "n" || p["source"] != "browser live" {
		t.Fatal("unavailable row without error was projected")
	}
}

// stubBridge builds a bridge whose registry never touches the network,
// Chrome, the keychain or $HOME.
func stubBridge(t *testing.T, providers map[string]ProviderCollector, credits CreditsCollector) *MenuBridge {
	t.Helper()
	dir := t.TempDir()
	if credits == nil {
		credits = CreditsFunc(func(context.Context) (model.Records, error) { return nil, nil })
	}
	return &MenuBridge{path: filepath.Join(dir, "widget.json"), pages: store.Pages{Dir: dir}, reg: Registry{Providers: providers, Credits: credits}}
}

func TestMenuBridgeRefresh(t *testing.T) {
	observed := model.ISO(time.Now().Add(-time.Minute).Truncate(time.Second))
	var llm atomic.Bool
	var b *MenuBridge
	var sawForce, sawSession atomic.Bool
	b = stubBridge(t, map[string]ProviderCollector{
		"claude": ProviderFunc(func(context.Context, Options) (row, error) {
			return row{"source": "browser", "available": true, "observed_at": observed, "5h_left": 80, "7d_left": 60}, nil
		}),
		"grok": ProviderFunc(func(context.Context, Options) (row, error) {
			sawForce.Store(b.input.Force)
			s, ok := b.sessions("grok.com")
			sawSession.Store(ok && len(s) == 1 && s[0].Cookie == "sso=x")
			return row{"available": true, "observed_at": observed, "summary": row{"remaining_percent": 70.0}}, nil
		}),
		"codex":   ProviderFunc(func(context.Context, Options) (row, error) { return nil, errors.New("PRIVATE transport detail") }),
		"gemini":  ProviderFunc(func(context.Context, Options) (row, error) { return nil, nil }),
		"llm_api": ProviderFunc(func(context.Context, Options) (row, error) { llm.Store(true); return row{"available": true}, nil }),
	}, CreditsFunc(func(context.Context) (model.Records, error) {
		return model.Records{"claude": {"provider": "claude", "status": "ok", "observed_at": observed, "checked_at": observed,
			"contract": model.CreditContract, "total": 5, "currency": "USD"}}, nil
	}))
	in := MenuInput{Force: true, Profiles: []MenuProfile{{Profile: "Chrome/Default", Headers: map[string]string{"grok.com": "sso=x"}}}}
	if err := b.Refresh(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if llm.Load() {
		t.Fatal("bridge probed llm_api")
	}
	if !sawForce.Load() || !sawSession.Load() {
		t.Fatal("collectors did not see the private input")
	}
	if b.input.Force || b.input.Profiles != nil {
		t.Fatal("private input outlived Refresh")
	}
	raw, err := os.ReadFile(b.path)
	if err != nil || strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "sso=x") {
		t.Fatal("bridge cache missing or leaked private data")
	}
	w := store.ReadWidget(b.path, time.Now(), 300*time.Second)
	if obj(w.Data["claude"])["5h_left"] != 80.0 || obj(w.Data["grok"])["left"] != 70.0 || w.Data["codex"] != nil || w.Data["gemini"] != nil {
		t.Fatalf("published rows: %v", w.Data)
	}
	if obj(obj(w.Data["claude"])["api_credit"])["balance"] != 5.0 {
		t.Fatal("claude legacy credit missing")
	}

	// A transient outage keeps the prior short-lived reading with its clock.
	b.reg.Providers["claude"] = ProviderFunc(func(context.Context, Options) (row, error) {
		return failure("claude", "network timeout"), nil
	})
	if err := b.Refresh(t.Context(), MenuInput{}); err != nil {
		t.Fatal(err)
	}
	w = store.ReadWidget(b.path, time.Now(), 300*time.Second)
	if c := obj(w.Data["claude"]); c["observed_at"] != observed || c["bridge_error_class"] != "upstream_error" {
		t.Fatalf("transient outage did not preserve the reading: %v", c)
	}

	// A cancelled refresh publishes nothing.
	before, _ := os.ReadFile(b.path)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.Refresh(ctx, in); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled refresh: %v", err)
	}
	if after, _ := os.ReadFile(b.path); !bytes.Equal(before, after) {
		t.Fatal("cancelled refresh rewrote the cache")
	}
	// An unwritable cache path surfaces the write error.
	b.path = filepath.Join(b.path, "not-a-dir", "widget.json")
	if err := b.Refresh(t.Context(), MenuInput{}); err == nil {
		t.Fatal("unwritable cache path reported success")
	}
}

func TestMenuBridgeRefreshPagesWithoutBindings(t *testing.T) {
	c := liveConfig(t)
	b := NewMenuBridge(c)
	if b.path != filepath.Join(c.Home, ".ai-limit-menubar-cache.json") || b.pages.Dir != c.ConfigDir {
		t.Fatal("bridge paths")
	}
	c.ConfigDir, c.WidgetPath = "", filepath.Join(c.Home, "w.json")
	if b := NewMenuBridge(c); b.path != c.WidgetPath || b.pages.Dir != store.ConfigDir(c.Home) {
		t.Fatal("bridge defaults")
	}
	// No bound page sessions: no listener, no Chrome launch, empty outcome.
	start := time.Now()
	if got := b.RefreshPages(t.Context()); len(got) != 0 || time.Since(start) > 5*time.Second {
		t.Fatalf("unbound page refresh: %v", got)
	}
}
