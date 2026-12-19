package credits

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/providers"
)

var (
	billingPattern  = regexp.MustCompile("^(?:billingAccounts/)?([A-Za-z0-9]{6}(?:-[A-Za-z0-9]{6}){2})$")
	currencyPattern = regexp.MustCompile("^[A-Z]{3}$")
	errCredit       = errors.New("google_credit_response_invalid")
)

func billingID(v any) string {
	m := billingPattern.FindStringSubmatch(str(v))
	if m == nil {
		return ""
	}
	return strings.ToUpper(m[1])
}

func money(v any) (string, int64) {
	a := list(v)
	if len(a) < 1 || len(a) > 3 || !currencyPattern.MatchString(str(a[0])) {
		return "", 0
	}
	var n [2]int
	for i, x := range a[1:] {
		if x != nil {
			k, ok := integer(x).(int)
			if !ok || k < 0 || k > 1e9 || i == 1 && k == 1e9 {
				return "", 0
			}
			n[i] = k
		}
	}
	return str(a[0]), int64(n[0])*1e9 + int64(n[1])
}

func validSeconds(v any) int {
	n, _ := integer(at(v, 0)).(int)
	if n <= 0 || n >= 253402300800 {
		return 0
	}
	return n
}

func NormalizeDeveloperCredits(raw any, id string, now time.Time) (Data, error) {
	account := billingID(id)
	if account == "" {
		return nil, errors.New("google_billing_binding_invalid")
	}
	rows := list(raw)
	if rows == nil || len(rows) > MaxGrants {
		return nil, errCredit
	}
	grants := []any{}
	seen := map[string]bool{}
	currency := ""
	// Sum whole units and fractional units separately to avoid overflowing
	// int64 with many grants at the allowed billion-unit maximum.
	var units, nanos int64
	for _, row := range rows {
		if len(list(row)) < 2 {
			return nil, errCredit
		}
		if integer(at(row, 0)) != 19 || integer(at(row, 1)) != 2 {
			continue
		}
		card := list(at(row, 9))
		if len(card) < 9 || integer(card[3]) == nil {
			return nil, errCredit
		}
		if integer(card[3]) != 2 {
			continue
		}
		m := list(card[6])
		if len(m) < 3 || billingID(m[2]) == "" {
			return nil, errCredit
		}
		if billingID(m[2]) != account {
			continue
		}
		expiry, key := validSeconds(card[1]), str(card[7])
		if expiry == 0 || key == "" || len(key) > 128 || seen[key] {
			return nil, errCredit
		}
		gc, g := money(m[0])
		rc, r := money(m[1])
		if gc == "" || gc != rc || currency != "" && currency != rc || r > g {
			return nil, errCredit
		}
		seen[key] = true
		currency = rc
		if int64(expiry) <= now.Unix() {
			continue
		}
		units += r / 1e9
		nanos += r % 1e9
		grants = append(grants, Data{
			"name":       "Google Developer Program monthly Cloud credit",
			"program_id": "google_developer_program_monthly_cloud_credit",
			"granted":    float64(g) / 1e9,
			"remaining":  float64(r) / 1e9,
			"expires_at": epoch(expiry),
			"granted_at": epoch(validSeconds(at(card, 16))),
		})
	}
	if len(seen) == 0 {
		return nil, errors.New("google_credit_binding_unverified")
	}
	return Data{"currency": currency, "promotional_balance": float64(units) + float64(nanos)/1e9, "grants": grants}, nil
}

var tiers = []string{"UNSPECIFIED", "ONE", "TWO", "NOT_PAID", "UNSUBSCRIBED_WITH_CREDITS", "ZERO", "EXEMPT", "GEMNOVA", "TIER1P5"}
var plans = map[int]string{1: "Pro", 2: "Ultra", 5: "Free", 8: "Pro+"}

func ParseFlowCredits(parsed any) (Data, error) {
	invalid := &providers.Error{Code: "google_flow_response_invalid"}
	row := list(at(parsed, 0))
	if len(row) < 6 {
		return nil, invalid
	}
	total, ok := integer(row[0]).(int)
	if !ok || total < 0 {
		return nil, invalid
	}
	for _, x := range row[4:6] {
		if x != nil && (integer(x) == nil || num(x) < 0) {
			return nil, invalid
		}
	}
	top, sub := integer(row[4]), integer(row[5])
	if top == nil && sub == total {
		top = 0
	}
	var reset, tier, plan any
	if x := at(row, 6); x != nil {
		sec := validSeconds(x)
		if sec == 0 {
			return nil, invalid
		}
		reset = iso(time.Unix(int64(sec), 0))
	}
	if pay, ok := integer(row[1]).(int); ok && pay >= 0 && pay < len(tiers) {
		tier = "PAYGATE_TIER_" + tiers[pay]
		plan = value(plans[pay])
	}
	mode := "unknown"
	switch integer(row[2]) {
	case 8:
		mode = "daily"
	case 1, 2, 3, 9:
		mode = "subscription"
	}
	return Data{
		"source":               "flow.google.com RPC nzlxg",
		"plan":                 plan,
		"paygate_tier":         tier,
		"credit_mode":          mode,
		"service_tier":         integer(row[3]),
		"balance_total":        total,
		"subscription_credits": sub,
		"top_up_credits":       top,
		"monthly_allowance":    nil,
		"daily_remaining":      nil,
		"reset_at":             reset,
		"reset_time":           reset,
	}, nil
}

func pathMatch(path string, prefixes ...string) bool {
	for _, p := range prefixes {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func googleAccountRedirect(u *url.URL) (passive, interactive bool) {
	if u.Scheme != "https" || u.Host != "accounts.google.com" || u.User != nil {
		return
	}
	p := u.EscapedPath()
	low := strings.ToLower(p)
	for _, x := range []string{"%2e", "%2f", "%5c"} {
		if strings.Contains(low, x) {
			return
		}
	}
	for _, x := range strings.Split(p, "/") {
		if x == "." || x == ".." {
			return
		}
	}
	if pathMatch(low, "/signin", "/v3/signin", "/accountchooser", "/interactivelogin") {
		return false, true
	}
	if pathMatch(low, "/servicelogin") {
		for _, s := range u.Query()["passive"] {
			s = strings.TrimSpace(s)
			n, _ := strconv.ParseUint(s, 10, 64)
			if strings.EqualFold(s, "true") || n > 0 {
				return pathMatch(p, "/ServiceLogin"), false
			}
		}
		return false, true
	}
	return pathMatch(p, "/CheckCookie", "/PassiveLoginProber", "/SetOSID"), false
}

func parseBatch(raw []byte) []any {
	var out []any
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[") {
			continue
		}
		var rows []any
		if !decode([]byte(line), &rows) {
			continue
		}
		for _, row := range rows {
			if at(row, 0) != "wrb.fr" || at(row, 2) == nil {
				continue
			}
			x := at(row, 2)
			if s, ok := x.(string); ok {
				var parsed any
				if decode([]byte(s), &parsed) {
					x = parsed
				}
			}
			out = append(out, x)
		}
	}
	return out
}

// googleRPC uses a fresh, memory-only cookie jar per account. Raw Cookie
// headers remain host-only. Explicitly scoped Cookies can supply passive SSO.
func (c *Client) googleRPC(ctx context.Context, s Session, flow bool) ([]any, *providers.Error) {
	origin, path, route, rpc, lang := "https://me.developers.google.com", "/benefits", "/_/GoogleDeveloperProfile/data/batchexecute", "Ro0AYc", "en-US"
	if flow {
		origin, path, route, rpc, lang = "https://flow.google.com", "/", "/_/AiSandboxAngularFrontend/data/batchexecute", "nzlxg", "en-US,en;q=0.9"
	}
	page := origin + path
	u, _ := url.Parse(c.url(page))
	if u == nil || u.Host == "" {
		return nil, &providers.Error{Code: "google_request_failed"}
	}
	jar, _ := cookiejar.New(nil)
	for _, cookie := range (&http.Request{Header: http.Header{"Cookie": {s.Cookie}}}).Cookies() {
		cookie.Path = "/"
		jar.SetCookies(u, []*http.Cookie{cookie})
	}
	if flow {
		for _, cookie := range s.Cookies {
			target := *u
			switch strings.ToLower(cookie.Domain) {
			case ".google.com":
				// Only explicitly domain-scoped cookies may reach both hosts.
				if u.Hostname() != "flow.google.com" {
					continue
				}
			case "accounts.google.com", ".accounts.google.com":
				target.Host = "accounts.google.com"
				target.Scheme = "https"
				cookie.Domain = ""
			case "", "flow.google.com", ".flow.google.com":
				cookie.Domain = ""
			default:
				continue
			}
			if cookie.Valid() != nil {
				continue
			}
			jar.SetCookies(&target, []*http.Cookie{&cookie})
		}
		if len(jar.Cookies(u)) == 0 && len(jar.Cookies(&url.URL{Scheme: "https", Host: "accounts.google.com", Path: "/ServiceLogin"})) == 0 {
			return nil, &providers.Error{Code: "cookie_read_failed", Auth: true}
		}
	}
	h := map[string]string{"User-Agent": "Mozilla/5.0", "Accept-Language": lang}
	read := func(q request) ([]byte, *providers.Error) {
		q.limit = 2 << 20
		q.jar = jar
		q.headers = h
		interactive := false
		pageRead := q.method == "GET"
		if flow {
			q.redirect = func(req *http.Request, via []*http.Request) error {
				hops := 5
				if pageRead {
					hops = 8
				}
				if len(via) > hops || req.URL.User != nil {
					return http.ErrUseLastResponse
				}
				repeats := 0
				for _, prev := range via {
					if prev.URL.String() == req.URL.String() {
						repeats++
					}
				}
				if repeats >= 2 {
					return http.ErrUseLastResponse
				}
				if req.URL.Scheme == u.Scheme && req.URL.Host == u.Host {
					return nil
				}
				passive, auth := googleAccountRedirect(req.URL)
				interactive = auth
				if pageRead && passive && req.Method == "GET" && req.Body == nil && c.BaseURL == "" {
					return nil
				}
				return http.ErrUseLastResponse
			}
		}
		b, status, code := c.read(ctx, q)
		if code == "" {
			return b, nil
		}
		auth := interactive || code == "auth_expired"
		if flow {
			switch {
			case auth:
				code = "sign_in_required"
			case code == "redirect_refused":
				code = "google_flow_rpc_redirect"
				if pageRead {
					code = "google_flow_unexpected_redirect"
				}
			default:
				code = "google_flow_" + code
			}
		} else {
			switch code {
			case "auth_expired":
				code = "google_platform_auth_unavailable"
			case "redirect_refused":
				code = "google_redirect_refused"
			case "request_failed":
				code = "google_credit_fetch_failed"
			default:
				code = "google_credit_" + code
			}
		}
		return nil, &providers.Error{Code: code, Auth: auth, Status: status}
	}
	html, e := read(request{method: "GET", endpoint: page})
	if e != nil {
		return nil, e
	}
	params := map[string]string{}
	for _, k := range []string{"cfb2h", "FdrFJe", "SNlM0e"} {
		match := regexp.MustCompile(`"` + k + `":"([^"]+)"`).FindSubmatch(html)
		if match == nil {
			if flow {
				return nil, &providers.Error{Code: "google_flow_tokens_missing", Status: 200}
			}
			return nil, &providers.Error{Code: "google_platform_auth_unavailable", Auth: true}
		}
		params[k] = string(match[1])
	}
	query := url.Values{"rpcids": {rpc}, "source-path": {path}, "bl": {params["cfb2h"]}, "f.sid": {params["FdrFJe"]}, "hl": {"en-US"}, "rt": {"c"}}
	req, _ := json.Marshal([]any{[]any{[]any{rpc, "[]", nil, "generic"}}})
	data := url.Values{"f.req": {string(req)}, "at": {params["SNlM0e"]}}
	h["Origin"] = origin
	h["Referer"] = page
	h["X-Same-Domain"] = "1"
	h["Content-Type"] = "application/x-www-form-urlencoded"
	raw, e := read(request{method: "POST", endpoint: origin + route + "?" + query.Encode(), body: data.Encode()})
	if e != nil {
		return nil, e
	}
	return parseBatch(raw), nil
}

type flowSnapshot struct {
	key  [32]byte
	time time.Time
	data Data
}

// GoogleFlow shares one deadline across all candidate profiles. Only an
// authentication failure should move the request to another profile.
func (c *Client) GoogleFlow(ctx context.Context, sessions []Session, preferred string, force bool) (time.Time, Data, error) {
	sessions = slices.Clone(sessions)
	if preferred != "" {
		slices.SortStableFunc(sessions, func(a, b Session) int {
			if (a.Profile == preferred) == (b.Profile == preferred) {
				return 0
			}
			if a.Profile == preferred {
				return -1
			}
			return 1
		})
	}
	hash := sha256.New()
	for _, s := range sessions {
		if err := json.NewEncoder(hash).Encode([]any{s.Profile, s.Cookie, s.Cookies}); err != nil {
			return time.Time{}, nil, &providers.Error{Code: "cookie_read_failed", Auth: true}
		}
	}
	key := [32]byte(hash.Sum(nil))
	c.mu.Lock()
	cached := c.flow
	c.mu.Unlock()
	if !force && cached.key == key && c.now().Sub(cached.time) < 120*time.Second {
		return cached.time, copyMap(cached.data), nil
	}
	ctx, cancel := c.deadline(ctx, 10*time.Second)
	defer cancel()
	diag := []any{}
	last := &providers.Error{Code: "sign_in_required", Auth: true}
	for _, s := range sessions {
		profile := clean(s.Profile, 80)
		if ctx.Err() != nil {
			last = &providers.Error{Code: "google_flow_timeout"}
			break
		}
		if s.Cookie == "" && len(s.Cookies) == 0 {
			last = &providers.Error{Code: "cookie_read_failed", Auth: true}
		} else {
			payload, e := c.googleRPC(ctx, s, true)
			if e == nil {
				d, err := ParseFlowCredits(payload)
				if err != nil {
					return time.Time{}, Data{"profile_diagnostics": append(diag, Data{"profile": profile, "status": "skipped", "reason": "upstream_error"})}, err
				}
				d["browser_profile"] = profile
				d["profile_diagnostics"] = append(diag, Data{"profile": profile, "status": "ok", "reason": "ok"})
				observed := c.now()
				c.mu.Lock()
				c.flow = flowSnapshot{key, observed, d}
				c.mu.Unlock()
				return observed, copyMap(d), nil
			}
			last = e
		}
		reason := "upstream_error"
		switch last.Code {
		case "cookie_read_failed", "sign_in_required":
			reason = last.Code
		case "google_flow_timeout":
			reason = "timeout"
		case "google_flow_tokens_missing":
			reason = "tokens_missing"
		case "google_flow_unexpected_redirect", "google_flow_rpc_redirect":
			reason = "unexpected_redirect"
		}
		diag = append(diag, Data{"profile": profile, "status": "skipped", "reason": reason})
		if !last.Auth {
			break
		}
	}
	return time.Time{}, Data{"profile_diagnostics": diag}, last
}
