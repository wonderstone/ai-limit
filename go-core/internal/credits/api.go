package credits

import (
	"context"
	"errors"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/wonderstone/ai-limit/go-core/internal/providers"
)

const (
	Contract      = "api-credit/v1"
	CacheTTL      = 300 * time.Second
	RetryMin      = 60 * time.Second
	RetryMax      = 900 * time.Second
	BridgeTTL     = 600 * time.Second
	AuthBridgeTTL = RetryMax + 180*time.Second
)

var billingURLs = map[string]string{
	"openai": "https://platform.openai.com/settings/organization/billing/overview",
	"claude": "https://platform.claude.com/settings/billing",
	"google": "https://aistudio.google.com/billing",
}
var orgPattern = regexp.MustCompile("^[A-Za-z0-9._:-]{1,128}$")

// The full binding, including consent, is the cache key.
type Binding struct {
	Provider, Profile, Label, OrgID, OrgName string
	ReusePlatformSession                     bool
}

func (b Binding) configured() bool { return b.Profile != "" && b.OrgID != "" }

func ParseBinding(provider string, v any) (Binding, error) {
	b := Binding{Provider: provider}
	if billingURLs[provider] == "" {
		return b, errors.New("unsupported_provider")
	}
	if v == nil {
		return b, nil
	}
	d := obj(v)
	if d == nil {
		return b, errors.New("profile_config_invalid")
	}
	id := clean(d["organization_id"], 128)
	if id != "" && !orgPattern.MatchString(id) {
		return b, errors.New("organization_id_invalid")
	}
	b.OrgID = id
	b.OrgName = clean(d["organization_name"], 160)
	b.Profile = clean(d["profile"], 160)
	b.Label = clean(d["account"], 160)
	if b.Label == "" {
		b.Label = b.Profile
	}
	b.ReusePlatformSession = d["reuse_platform_session"] == true
	return b, nil
}

func configFile(path string, n int64) (Data, string) {
	f, e := os.Open(path)
	if os.IsNotExist(e) {
		return nil, ""
	}
	if e != nil {
		return nil, "profile_config_unreadable"
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, n+1))
	if e != nil {
		return nil, "profile_config_unreadable"
	}
	if int64(len(b)) > n {
		return nil, "profile_config_too_large"
	}
	var d Data
	if !utf8.Valid(b) || !decode(b, &d) || d == nil {
		return nil, "profile_config_invalid"
	}
	return d, ""
}

func base(b Binding, t time.Time, status, code, bound string) Data {
	source := "unverified"
	if b.Provider == "claude" {
		source = "platform.claude.com"
	}
	if bound == "" {
		bound = "unbound"
		if b.configured() {
			bound = "configured"
		}
	}
	return Data{
		"contract":              Contract,
		"provider":              b.Provider,
		"status":                status,
		"account_identity":      Data{"profile": value(b.Profile), "label": value(b.Label)},
		"organization_identity": Data{"id": value(b.OrgID), "name": value(b.OrgName)},
		"binding_status":        bound,
		"currency":              nil,
		"promotional_balance":   nil,
		"purchased_balance":     nil,
		"total":                 nil,
		"grants":                nil,
		"purchased_grants":      nil,
		"observed_at":           nil,
		"checked_at":            iso(t),
		"source_updated_at":     nil,
		"source":                source,
		"error_code":            value(code),
		"refresh_error_code":    nil,
		"next_grant_at":         nil,
		"usage_restrictions":    nil,
		"billing_url":           billingURLs[b.Provider],
	}
}

func savedPage(b Binding, dir string, now time.Time) Data {
	d, code := configFile(filepath.Join(dir, "page-openai.json"), 4096)
	if d == nil && code == "" {
		return nil
	}
	invalid := base(b, now, "error", "page_reading_invalid", "")
	p := obj(d["reading"])
	t := instant(p["observed_at"])
	acct := strings.TrimSpace(str(p["account"]))
	_, asString := p["total"].(string)
	if p["format"] != "ai-limit.page/v1" ||
		p["provider"] != "openai" ||
		p["source"] != billingURLs["openai"] ||
		p["currency"] != "USD" ||
		number(p["total"]) == nil ||
		asString ||
		math.Abs(num(p["total"])) > 1e10 ||
		t.IsZero() ||
		t.After(now.Add(5*time.Second)) ||
		acct == "" ||
		utf8.RuneCountInString(acct) > 160 ||
		list(d["binding"]) == nil {
		return invalid
	}
	if p["next_expiry"] != nil {
		if _, e := time.Parse(time.DateOnly, str(p["next_expiry"])); e != nil {
			return invalid
		}
	}
	if !reflect.DeepEqual(list(d["binding"]), []any{value(b.Profile), value(b.OrgID), value(b.OrgName)}) {
		return base(b, now, "error", "account_mismatch", "")
	}
	r := base(b, now, "ok", "", "bound")
	if now.Sub(t) >= CacheTTL {
		r["status"] = "stale"
	}
	maps.Copy(r, Data{
		"total":         number(p["total"]),
		"currency":      "USD",
		"observed_at":   p["observed_at"],
		"next_expiry":   p["next_expiry"],
		"page_snapshot": true,
		"cache_hit":     true,
		"source":        p["source"],
	})
	return r
}

// APIBalances reads configuration and the optional imported OpenAI reading.
// Sessions are indexed by provider, each bound to its configured profile.
func (c *Client) APIBalances(ctx context.Context, dir string, sessions map[string]Session, force bool) map[string]Data {
	return c.APIBalancesWithSnapshots(ctx, dir, sessions, force, nil)
}

// APIBalancesWithSnapshots accepts quota records only for providers without
// an explicit session source. Imported readings and binding checks come first.
func (c *Client) APIBalancesWithSnapshots(ctx context.Context, dir string, sessions map[string]Session, force bool, snapshots map[string]Data) map[string]Data {
	if dir == "" {
		root := os.Getenv("XDG_CONFIG_HOME")
		if root == "" {
			home, _ := os.UserHomeDir()
			root = filepath.Join(home, ".config")
		}
		dir = filepath.Join(root, "ai-limit")
	}
	config, code := configFile(filepath.Join(dir, "api-credit-profiles.json"), 16384)
	out := map[string]Data{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range []string{"openai", "claude", "google"} {
		run := func() {
			b, e := ParseBinding(name, config[name])
			var r Data
			if code != "" {
				r = base(b, c.now(), "error", code, "invalid")
			} else if e != nil {
				r = base(b, c.now(), "error", e.Error(), "invalid")
			} else if name == "openai" {
				r = savedPage(b, dir, c.now())
			}
			if _, supplied := sessions[name]; r == nil && !supplied && !force && snapshots[name] != nil &&
				b.configured() && (name == "claude" || b.ReusePlatformSession) {
				now := c.now()
				r = boundSnapshot(base(b, now, "unknown", "", ""), snapshots[name], now)
			}
			if r == nil {
				r = c.Fetch(ctx, b, sessions[name], force)
			}
			mu.Lock()
			out[name] = r
			mu.Unlock()
		}
		if obj(config["google"])["reuse_platform_session"] == true {
			wg.Go(run)
		} else {
			run()
		}
	}
	wg.Wait()
	return out
}

type entry struct {
	success                  Data
	observed, checked, retry time.Time
	code                     string
	failures                 int
}
type flight struct {
	done    chan struct{}
	waiters int
	result  entry
}

func mismatch(code string) bool {
	return code == "account_mismatch" || code == "google_billing_binding_invalid" || code == "google_credit_binding_unverified"
}

func (e entry) view(b Binding, t time.Time) Data {
	if e.success == nil {
		bound := "configured"
		if mismatch(e.code) {
			bound = "mismatch"
		}
		return base(b, e.checked, "error", e.code, bound)
	}
	r := SpendableView(e.success, t)
	r["checked_at"] = iso(e.checked)
	if e.code != "" {
		if r["status"] == "unknown" {
			r["refresh_error_code"] = e.code
		} else {
			r["error_code"] = e.code
			r["status"] = "stale"
		}
	}
	return r
}

func (c *Client) touch(b Binding) {
	if i := slices.Index(c.order, b); i >= 0 {
		c.order = slices.Delete(c.order, i, i+1)
	}
	c.order = append(c.order, b)
	if len(c.order) > 3 {
		delete(c.cache, c.order[0])
		c.order = c.order[1:]
	}
}

// Fetch deduplicates concurrent reads even on force refresh. A successful
// fetch starts the TTL at completion, while checked_at dates the attempt.
func (c *Client) Fetch(ctx context.Context, b Binding, s Session, force bool) Data {
	start := c.now()
	if billingURLs[b.Provider] == "" {
		return base(b, start, "error", "unsupported_provider", "invalid")
	}
	if !b.configured() {
		return base(b, start, "unknown", "binding_required", "unbound")
	}
	if !orgPattern.MatchString(b.OrgID) {
		return base(b, start, "error", "organization_id_invalid", "invalid")
	}
	if b.Provider != "claude" && !b.ReusePlatformSession {
		bound := "configured"
		if b.Provider == "openai" {
			bound = "unverified"
		}
		return base(b, start, "unknown", "platform_session_permission_required", bound)
	}
	if s.Profile != "" && s.Profile != b.Profile || b.Provider == "openai" && s.OrgID != "" && s.OrgID != b.OrgID {
		c.mu.Lock()
		delete(c.cache, b)
		if i := slices.Index(c.order, b); i >= 0 {
			c.order = slices.Delete(c.order, i, i+1)
		}
		c.mu.Unlock()
		return base(b, start, "error", "account_mismatch", "mismatch")
	}
	ctx, cancel := c.deadline(ctx, 15*time.Second)
	defer cancel()
	c.mu.Lock()
	e, exists := c.cache[b]
	if exists {
		c.touch(b)
	}
	if !force && exists && ((e.code != "" && start.Before(e.retry)) || (e.code == "" && start.Sub(e.observed) < CacheTTL)) {
		c.mu.Unlock()
		r := e.view(b, start)
		if e.code == "" {
			r["cache_hit"] = true
		}
		return r
	}
	e.checked = start
	if f := c.inflight[b]; f != nil {
		if f.waiters >= 2 {
			c.mu.Unlock()
			e.code = "singleflight_capacity"
			return e.view(b, start)
		}
		f.waiters++
		c.mu.Unlock()
		select {
		case <-f.done:
			return f.result.view(b, c.now())
		case <-ctx.Done():
			c.mu.Lock()
			f.waiters--
			c.mu.Unlock()
			e.code = "singleflight_timeout"
			return e.view(b, c.now())
		}
	}
	if len(c.inflight) >= 3 {
		c.mu.Unlock()
		return base(b, start, "error", "singleflight_capacity", "configured")
	}
	if c.inflight == nil {
		c.inflight = map[Binding]*flight{}
	}
	f := &flight{done: make(chan struct{})}
	c.inflight[b] = f
	c.mu.Unlock()
	d, code := c.collect(ctx, b, s)
	end := c.now()
	if code == "" && copyMap(d) == nil {
		code = "fetch_failed"
	}
	if code == "" {
		r := base(b, start, "ok", "", "bound")
		maps.Copy(r, d)
		r["observed_at"] = end.UTC().Format(time.RFC3339Nano)
		if r["promotional_balance"] == nil && r["purchased_balance"] == nil && (b.Provider == "openai" || r["total"] == nil) {
			r["status"] = "unknown"
			r["error_code"] = "balance_unreported"
		}
		e = entry{success: r, checked: start, observed: end}
	} else {
		if mismatch(code) {
			e.success = nil
		}
		e.code = code
		e.retry = end.Add(min(RetryMin<<min(4, e.failures), RetryMax))
		e.failures++
	}
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[Binding]entry{}
	}
	c.cache[b] = e
	c.touch(b)
	f.result = e
	delete(c.inflight, b)
	close(f.done)
	c.mu.Unlock()
	return e.view(b, end)
}

func (c *Client) collect(ctx context.Context, b Binding, s Session) (Data, string) {
	switch b.Provider {
	case "openai":
		return c.openAI(ctx, b, s)
	case "google":
		if s.Cookie == "" {
			return nil, "google_credit_cookie_unavailable"
		}
		payload, err := c.googleRPC(ctx, s, false)
		if err != nil {
			return nil, err.Code
		}
		if len(payload) != 1 || len(list(payload[0])) != 1 {
			return nil, "google_credit_response_invalid"
		}
		d, e := NormalizeDeveloperCredits(at(payload[0], 0), b.OrgID, c.now())
		if e != nil {
			return nil, e.Error()
		}
		d["source"] = "me.developers.google.com/benefits"
		d["usage_restrictions"] = []string{"Google Developer Program monthly Cloud grants"}
		return d, ""
	case "claude":
		p := providers.Client{Now: c.Now, BaseURL: c.BaseURL, HTTP: c.HTTP, Timeout: c.Timeout}
		s.OrgID = b.OrgID
		s.Profile = b.Profile
		d, e := p.ClaudeCredits(ctx, s)
		if e != nil {
			var pe *providers.Error
			if errors.As(e, &pe) && (pe.Code == "account_mismatch" || pe.Code == "auth_unavailable") {
				return nil, pe.Code
			}
			return nil, "fetch_failed"
		}
		if d == nil {
			return nil, "auth_unavailable"
		}
		return normalizeClaude(d, b)
	}
	return nil, "unsupported_provider"
}

// Require both local active organization and server membership before
// reading grants. The exchanged session is only used on the grants endpoint.
func (c *Client) openAI(ctx context.Context, b Binding, s Session) (Data, string) {
	if s.Token == "" || len(s.Token) > 65536 || s.OrgID == "" {
		return nil, "platform_session_unavailable"
	}
	if s.OrgID != b.OrgID {
		return nil, "account_mismatch"
	}
	ctx, cancel := c.deadline(ctx, 5*time.Second)
	defer cancel()
	const root = "https://api.openai.com/v1/dashboard"
	const origin = "https://platform.openai.com"
	h := map[string]string{
		"Authorization": "Bearer " + s.Token,
		"Accept":        "application/json",
		"Origin":        origin,
		"Referer":       origin + "/",
		"Content-Type":  "application/json",
	}
	d, _, code := c.json(ctx, request{method: "POST", endpoint: root + "/onboarding/login", body: `{"app":"api"}`, headers: h})
	if code != "" {
		return nil, "platform_" + code
	}
	user := obj(d["user"])
	orgs := list(obj(user["orgs"])["data"])
	if orgs == nil || len(orgs) > 256 {
		return nil, "platform_response_invalid"
	}
	var org Data
	for _, v := range orgs {
		if obj(v)["id"] == b.OrgID {
			org = obj(v)
			break
		}
	}
	if org == nil {
		return nil, "account_mismatch"
	}
	name := str(org["title"])
	if name == "" {
		name = str(org["name"])
	}
	if b.OrgName != "" && name != "" && name != b.OrgName {
		return nil, "account_mismatch"
	}
	key := str(obj(user["session"])["sensitive_id"])
	if !strings.HasPrefix(key, "sess-") || len(key) > 65536 {
		return nil, "platform_session_unavailable"
	}
	delete(h, "Content-Type")
	h["Authorization"] = "Bearer " + key
	h["OpenAI-Organization"] = b.OrgID
	d, _, code = c.json(ctx, request{method: "GET", endpoint: root + "/billing/credit_grants", headers: h})
	if code != "" {
		return nil, "platform_" + code
	}
	r := NormalizeCreditGrants(d, c.now())
	r["source"] = "api.openai.com/v1/dashboard/billing/credit_grants"
	return r, ""
}
