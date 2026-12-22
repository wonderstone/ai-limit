package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/wonderstone/ai-limit/go-core/internal/credits"
	"github.com/wonderstone/ai-limit/go-core/internal/crypto"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

// This input is accepted only on the signed application's private child
// process pipe. It is never part of the HTTP API, cache, or command arguments.
type MenuInput struct {
	Force    bool          `json:"force"`
	Profiles []MenuProfile `json:"profiles"`
}
type MenuProfile struct {
	Profile string            `json:"profile"`
	Headers map[string]string `json:"headers"`
	Denied  bool              `json:"denied"`
	Flow    []struct {
		Domain, Path, Name, Value string
		Expires                   int64
		Secure, HTTPOnly          bool
	} `json:"flow"`
}

type MenuBridge struct {
	// refresh serializes Refresh: input is private per call and must never be
	// visible to another call's collectors, and publish is read-modify-write.
	refresh sync.Mutex
	input   MenuInput
	reg     Registry
	path    string
	pages   store.Pages
}

func NewMenuBridge(c Config) *MenuBridge {
	if c.ConfigDir == "" {
		c.ConfigDir = store.ConfigDir(c.Home)
	}
	path := c.WidgetPath
	if path == "" {
		path = filepath.Join(c.Home, ".ai-limit-menubar-cache.json")
	}
	b := &MenuBridge{path: path, pages: store.Pages{Dir: c.ConfigDir}}
	b.reg = liveRegistry(c, nil, b)
	return b
}

func profilePath(home, label string) string {
	browser, profile, ok := strings.Cut(label, "/")
	if !ok || browser != "Chrome" && browser != "Chrome Canary" {
		return ""
	}
	if profile != "Default" {
		n, ok := strings.CutPrefix(profile, "Profile ")
		if _, err := strconv.ParseUint(n, 10, 32); !ok || err != nil || strings.ContainsAny(n, "+-") {
			return ""
		}
	}
	return filepath.Join(home, "Library", "Application Support", "Google", browser, profile)
}

func readPlatformSession(ctx context.Context, home, label string) (providers.Session, bool) {
	profile := profilePath(home, label)
	if profile == "" {
		return providers.Session{}, false
	}
	for _, path := range []string{profile, filepath.Join(profile, "Local Storage")} {
		if st, err := os.Lstat(path); err != nil || !st.IsDir() {
			return providers.Session{}, false
		}
	}
	const prefix = "_https://platform.openai.com\x00\x01"
	auth, org := []byte(prefix+"oai-auth:onboard"), []byte(prefix+"oai/activeOrg")
	dir := filepath.Join(profile, "Local Storage", "leveldb")
	data, err := crypto.ReadSnapshot(ctx, dir, [][]byte{auth, org})
	if errors.Is(err, crypto.ErrChanged) {
		data, err = crypto.ReadSnapshot(ctx, dir, [][]byte{auth, org})
	}
	if err != nil {
		return providers.Session{}, false
	}
	var session struct{ AccessToken string }
	id := strings.Trim(chromiumString(data[string(org)]), "\"")
	if json.Unmarshal([]byte(chromiumString(data[string(auth)])), &session) != nil ||
		id == "" || session.AccessToken == "" || strings.ContainsAny(session.AccessToken, "\x00\r\n") {
		return providers.Session{}, false
	}
	return providers.Session{Profile: label, OrgID: id, Token: session.AccessToken}, true
}

func chromiumString(data []byte) string {
	if len(data) <= 1 || len(data) > 64<<10 {
		return ""
	}
	switch data[0] {
	case 0:
		if len(data)%2 != 1 {
			return ""
		}
		runes := make([]uint16, 0, len(data)/2)
		for i := 1; i < len(data); i += 2 {
			runes = append(runes, uint16(data[i])|uint16(data[i+1])<<8)
		}
		return string(utf16.Decode(runes))
	case 1:
		runes := make([]rune, 0, len(data)-1)
		for _, b := range data[1:] {
			runes = append(runes, rune(b))
		}
		return string(runes)
	}
	return ""
}

func (b *MenuBridge) sessions(host string) ([]providers.Session, bool) {
	var sessions []providers.Session
	for _, p := range b.input.Profiles {
		firefox := p.Profile == "Firefox" && (host == "chatgpt.com" || host == "grok.com")
		if !firefox && profilePath("/", p.Profile) == "" {
			continue
		}
		s := providers.Session{Profile: p.Profile, Cookie: p.Headers[host]}
		switch host {
		case "runninghub.ai", "www.runninghub.ai", "runninghub.cn", "www.runninghub.cn":
			if jar, ok := parseBrowserCookies(s.Cookie); ok && jar["Rh-Accesstoken"] != "" {
				s.SiteToken = jar["Rh-Accesstoken"]
			}
		case "flow.google.com":
			for _, c := range p.Flow {
				domain := strings.TrimPrefix(strings.ToLower(c.Domain), ".")
				switch domain {
				case "google.com", "flow.google.com", "accounts.google.com":
				default:
					continue
				}
				cookie := http.Cookie{Domain: c.Domain, Name: c.Name, Path: c.Path, Value: c.Value, Secure: c.Secure, HttpOnly: c.HTTPOnly}
				if c.Expires > 0 {
					cookie.Expires = time.Unix(c.Expires, 0)
				}
				if cookie.Valid() == nil {
					s.Cookies = append(s.Cookies, cookie)
				}
			}
			if len(s.Cookies) > 0 {
				sessions = append(sessions, s)
				continue
			}
		}
		if usable(host, s) {
			sessions = append(sessions, s)
		}
	}
	return sessions, len(sessions) > 0
}

func (b *MenuBridge) denied(profile string) bool {
	for _, p := range b.input.Profiles {
		if p.Profile == profile {
			return p.Denied
		}
	}
	return false
}

func (b *MenuBridge) deniedQuota(name string, prior row) bool {
	host := map[string]string{
		"claude": "claude.ai", "codex": "chatgpt.com", "gemini": "gemini.google.com",
		"google_flow": "flow.google.com", "grok": "grok.com", "cloudflare": "dash.cloudflare.com",
	}[name]
	if host == "" {
		return false
	}
	if name == "grok" {
		profile, err := b.pages.GrokProfile()
		if err != nil {
			return false
		}
		if profile != "" {
			return b.denied(profile) || b.denied("Chrome/"+profile)
		}
	}
	if name == "google_flow" && model.Text(prior["browser_profile"]) != "" {
		return b.denied(model.Text(prior["browser_profile"]))
	}
	if sessions, _ := b.sessions(host); len(sessions) > 0 {
		return false
	}
	for _, profile := range b.input.Profiles {
		if profile.Denied {
			return true
		}
	}
	return false
}

func (b *MenuBridge) RefreshPages(ctx context.Context) map[string]bool {
	return b.pages.Refresh(ctx, []string{"openai", "grok"})
}

// Refresh serializes browser snapshots per app instance while running the
// network probes concurrently. No cached row passes through the HTTP engine
// and back into this producer as a newly observed value.
func (b *MenuBridge) Refresh(ctx context.Context, in MenuInput) error {
	b.refresh.Lock()
	defer b.refresh.Unlock()
	b.input = in
	defer func() { b.input = MenuInput{} }()
	var wg sync.WaitGroup
	var mu sync.Mutex
	rows := model.Records{}
	var records model.Records
	for name, collector := range b.reg.Providers {
		if name == "llm_api" {
			continue // directly served by the daemon, without browser access
		}
		wg.Go(func() {
			p, err := collector.Collect(ctx, Options{})
			if err != nil || p == nil {
				return
			}
			mu.Lock()
			rows[name] = p
			mu.Unlock()
		})
	}
	wg.Go(func() {
		records, _ = b.reg.Credits.CollectCredits(ctx)
	})
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return b.publish(rows, records, time.Now())
}

func (b *MenuBridge) publish(rows, records model.Records, now time.Time) error {
	previous := store.ReadWidget(b.path, now, 300*time.Second)
	out := row{"cached_at": float64(now.UnixMicro()) / 1e6}
	for _, name := range strings.Fields("claude codex deepseek venice runninghub cloudflare google gemini google_flow copilot grok") {
		p := rows[name]
		prior := obj(previous.Data[name])
		permission := p["available"] != true && classify(p) != "auth_expired" && b.deniedQuota(name, prior)
		switch {
		case permission || p == nil || transient(p):
			// Preserve a short-lived reading during a transport or permission
			// outage, with its original per-row time and never the new file clock.
			prior := model.Clone(prior)
			if prior != nil && prior["observed_at"] == nil && previous.Status.ObservedAt != nil {
				prior["observed_at"] = *previous.Status.ObservedAt
			}
			if store.Fresh(prior["observed_at"], now, 300*time.Second, 5*time.Second) {
				prior["bridge_error_class"] = "upstream_error"
				if permission {
					prior["bridge_error_class"] = "permission_denied"
				}
				out[name] = prior
			} else {
				out[name] = nil
			}
		default:
			out[name] = menuCacheRow(name, p)
		}
	}
	safe := model.Records{}
	priorCredits := obj(previous.Data["api_credits_v1"])
	for _, name := range []string{"claude", "google", "openai"} {
		if r := credits.BridgeEntry(records[name]); r != nil {
			safe[name] = r
		} else if r := keptCredit(records[name], obj(priorCredits[name]), now); r != nil {
			safe[name] = r
		}
	}
	out["api_credits_v1"] = safe
	if p := obj(out["claude"]); p != nil {
		p["api_credit"] = nil
		if r := safe["claude"]; r["status"] == "ok" && store.Fresh(r["observed_at"], now, store.CreditTTL, 5*time.Second) {
			p["api_credit"] = model.LegacyCredit(r, now)
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return err
	}
	if len(data) > store.WidgetLimit {
		return store.ErrTooLarge
	}
	return store.AtomicWrite(b.path, append(data, '\n'))
}

// keptCredit carries a fresh verified balance across a transient refresh
// failure of the same binding, so the daemon does not misread a slow upstream
// as a missing session. Auth failures never reach here: BridgeEntry already
// publishes them. Consent, configuration and identity changes drop the old
// balance, and the prior observed_at still ages it out after BridgeTTL.
func keptCredit(rec, prior row, now time.Time) row {
	p := credits.BridgeEntry(prior)
	if p == nil || p["status"] != "ok" || !store.Fresh(p["observed_at"], now, credits.BridgeTTL, 5*time.Second) {
		return nil
	}
	if rec == nil {
		return p
	}
	if rec["status"] != "error" && rec["status"] != "stale" || rec["error_code"] == "account_mismatch" {
		return nil
	}
	switch rec["binding_status"] {
	case "mismatch", "invalid", "unbound":
		return nil
	}
	for k, fields := range map[string][]string{"account_identity": {"profile", "label"}, "organization_identity": {"id", "name"}} {
		for _, f := range fields {
			if !reflect.DeepEqual(obj(rec[k])[f], obj(p[k])[f]) {
				return nil
			}
		}
	}
	return p
}

// Keep the existing widget consumer contract for fields named differently in
// normalized HTTP payloads.
func menuCacheRow(name string, p row) row {
	if p["available"] != true && p["error"] != nil {
		return model.Project(p, "provider available observed_at error error_code")
	}
	p = model.Clone(p)
	s := obj(p["summary"])
	switch name {
	case "cloudflare":
		p["source"] = "browser live"
	case "google":
		p["quota_groups"], p["quota_state"] = p["groups"], s["quota_state"]
		p["daily_left"], p["daily_reset"] = s["remaining_percent"], s["reset_time"]
	case "gemini", "grok":
		p["left"], p["used"], p["reset"] = s["remaining_percent"], s["used_percent"], s["reset_time"]
	case "copilot":
		p["left"], p["reset"] = p["remaining_percent"], p["reset_time"]
		if p["subscription_source"] == "copilot_plan" {
			p["reported_plan"] = p["plan"]
		} else {
			p["reported_plan"] = nil
		}
	}
	return p
}

func DecodeMenuInput(r io.Reader) (MenuInput, error) {
	var input MenuInput
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil {
		return MenuInput{}, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF || len(input.Profiles) > 64 {
		return MenuInput{}, store.ErrInvalid
	}
	return input, nil
}
