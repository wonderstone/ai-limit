package engine

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/crypto"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

type browserFiles struct {
	home, dir string
	native    func(string) ([]providers.Session, bool)
}

// Keep the input schema separate from providers.Session. A file cannot
// choose a request destination, set CLIPath or opt into disk writes.
type browserSession struct {
	Profile   string    `json:"profile"`
	Cookie    string    `json:"cookie"`
	Token     string    `json:"token"`
	AccountID string    `json:"account_id"`
	OrgID     string    `json:"organization_id"`
	Expires   time.Time `json:"expires_at"`
}

func (b browserFiles) sessions(host string) []providers.Session {
	s, _ := b.lookup(host)
	return s
}

// An explicit empty, invalid or expired input must not silently switch
// accounts by falling through to a menu bar reading.
func (b browserFiles) lookup(host string) ([]providers.Session, bool) {
	now := time.Now()
	for _, dir := range []string{b.dir, filepath.Join(b.home, ".cache", "ai-limit")} {
		var records map[string]json.RawMessage
		err := store.ReadJSON(filepath.Join(dir, "browser-sessions.json"), 1<<20, &records)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || records == nil {
			return nil, true
		}
		raw, ok := records[host]
		if !ok {
			continue
		}
		var list []browserSession
		if json.Unmarshal(raw, &list) != nil {
			return nil, true
		}
		var sessions []providers.Session
		for _, v := range list {
			if !v.Expires.IsZero() && !v.Expires.After(now) {
				continue
			}
			s := providers.Session{Profile: v.Profile, Cookie: v.Cookie, AccountID: v.AccountID, OrgID: v.OrgID}
			switch host {
			case "chatgpt.com", "platform.openai.com":
				s.Token = v.Token
			case "www.runninghub.ai", "www.runninghub.cn", "runninghub.ai", "runninghub.cn":
				s.SiteToken = v.Token
			}
			if usable(host, s) {
				sessions = append(sessions, s)
			}
		}
		return sessions, true
	}
	if sessions, configured := b.exports(host, now); configured {
		return sessions, true
	}
	if b.native != nil {
		return b.native(host)
	}
	return nil, false
}

// Chrome persists unquoted JSON in cookies such as g_state and
// anthropic-consent-preferences, which Go's strict net/http.ParseCookie rejects.
func parseBrowserCookies(raw string) (map[string]string, bool) {
	if strings.ContainsAny(raw, "\r\n\x00") {
		return nil, false
	}
	cookies := make(map[string]string)
	for part := range strings.SplitSeq(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, value, found := strings.Cut(part, "=")
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if !found || key == "" || value == "" {
			continue
		}
		if _, exists := cookies[key]; !exists {
			cookies[key] = value
		}
	}
	return cookies, true
}

func usable(host string, s providers.Session) bool {
	if strings.ContainsAny(s.Cookie+s.Token+s.SiteToken, "\r\n\x00") {
		return false
	}
	if host == "platform.openai.com" {
		return s.Token != "" && s.OrgID != ""
	}
	if host == "chatgpt.com" && s.Token != "" || s.SiteToken != "" {
		return true
	}
	names, ok := parseBrowserCookies(s.Cookie)
	if !ok {
		return false
	}
	switch host {
	case "claude.ai":
		return names["sessionKey"] != "" && names["lastActiveOrg"] != ""
	case "platform.claude.com":
		return names["sessionKey"] != ""
	case "chatgpt.com":
		for name := range names {
			if strings.HasPrefix(name, "__Secure-next-auth.session-token") {
				return true
			}
		}
		return false
	case "dash.cloudflare.com":
		return names["vses2"] != ""
	case "grok.com":
		return names["sso"] != "" || names["sso-rw"] != ""
	case "gemini.google.com":
		return names["SID"] != "" || names["__Secure-1PSID"] != "" || names["__Secure-3PSID"] != ""
	default:
		return len(names) > 0
	}
}

// Read existing ai-limit export-cookies jobs. Never run the exporter or
// look at the browser's own cookie database. Each job is one profile.
func (b browserFiles) exports(host string, now time.Time) ([]providers.Session, bool) {
	var cfg struct {
		crypto.CookiePolicy
		OutputDirs []string `json:"output_dirs"`
		Schedule   struct {
			Jobs []struct{ Profile, Domain, Out string } `json:"jobs"`
		} `json:"schedule"`
	}
	if err := store.ReadJSON(filepath.Join(b.dir, "cookie-export.json"), 128<<10, &cfg); err != nil {
		return nil, !errors.Is(err, os.ErrNotExist)
	}
	configured := false
	var sessions []providers.Session
	for _, job := range cfg.Schedule.Jobs {
		domain := strings.TrimLeft(strings.ToLower(strings.TrimSpace(job.Domain)), ".")
		if domain != host && !strings.HasSuffix(host, "."+domain) {
			continue
		}
		configured = true
		if _, err := cfg.RuleFor(job.Profile, domain); err != nil {
			continue
		}
		path := b.exportPath(job.Out, cfg.OutputDirs)
		if path == "" {
			continue
		}
		raw, err := store.Read(path, 1<<20)
		if err != nil {
			continue
		}
		jar := netscape(raw, host, now)
		selected, err := cfg.Select(job.Profile, domain, jar, now)
		if err != nil {
			continue
		}
		profile := strings.TrimSpace(job.Profile)
		if !strings.Contains(profile, "/") {
			profile = "Chrome/" + profile
		}
		req := http.Request{Header: http.Header{}}
		for i := range selected {
			req.AddCookie(&selected[i])
		}
		s := providers.Session{Profile: profile, Cookie: req.Header.Get("Cookie")}
		if usable(host, s) {
			sessions = append(sessions, s)
		}
	}
	return sessions, configured
}

func (b browserFiles) exportPath(out string, dirs []string) string {
	expand := func(s string) string {
		if rel, ok := strings.CutPrefix(s, "~/"); ok {
			return filepath.Join(b.home, rel)
		}
		return s
	}
	out = expand(out)
	name := filepath.Base(out)
	if !filepath.IsAbs(out) || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".prev") || strings.HasSuffix(name, ".tmp") {
		return ""
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(out))
	if err != nil {
		return ""
	}
	for _, dir := range dirs {
		root, err := filepath.EvalSymlinks(expand(dir))
		if err != nil || !filepath.IsAbs(root) {
			continue
		}
		if rel, err := filepath.Rel(root, parent); err == nil && filepath.IsLocal(rel) {
			return filepath.Join(parent, name)
		}
	}
	return ""
}

// Collectors send a Cookie header to multiple paths on the same origin.
// Only root-path cookies scoped to that host may enter this header.
func netscape(raw []byte, host string, now time.Time) []*http.Cookie {
	var jar []*http.Cookie
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimPrefix(strings.TrimSuffix(line, "\r"), "#HttpOnly_")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 7 || f[2] != "/" {
			continue
		}
		domain := strings.ToLower(strings.TrimPrefix(f[0], "."))
		if domain != host && !(f[1] == "TRUE" && strings.HasSuffix(host, "."+domain)) {
			continue
		}
		expires, err := strconv.ParseInt(f[4], 10, 64)
		if err != nil || expires != 0 && expires <= now.Unix() {
			continue
		}
		c := &http.Cookie{Domain: f[0], Path: "/", Secure: f[3] == "TRUE", Name: f[5], Value: f[6]}
		if c.Valid() == nil {
			jar = append(jar, c)
		}
	}
	return jar
}
