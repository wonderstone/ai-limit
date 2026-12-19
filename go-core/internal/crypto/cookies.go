package crypto

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// CookiePolicy validates cookies supplied by a trusted session owner. No
// domain or profile is enabled by default. Never log the returned cookies.
type CookiePolicy struct {
	Domains  []string              `json:"domains"`
	Profiles []string              `json:"profiles"`
	Rules    map[string]CookieRule `json:"domain_rules"`
}
type CookieRule struct {
	RequiredAny [][]string `json:"required_any"`
	MinCookies  int        `json:"min_cookies"`
}

// An omitted minimum defaults to one. Explicit zeros, nulls and booleans
// would weaken configured authentication requirements and are rejected.
func (r *CookieRule) UnmarshalJSON(raw []byte) error {
	var v struct {
		RequiredAny [][]string      `json:"required_any"`
		Minimum     json.RawMessage `json:"min_cookies"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return errors.New("config_unreadable")
	}
	count := 1
	if len(v.Minimum) > 0 {
		count = 0
		if json.Unmarshal(v.Minimum, &count) != nil || count < 1 {
			return errors.New("domain_has_no_auth_rule")
		}
	}
	*r = CookieRule{RequiredAny: v.RequiredAny, MinCookies: count}
	return nil
}

var profilePattern = regexp.MustCompile(`^Chrome( Canary)?/(Default|Profile [0-9]+)$`)

func normalizeProfile(s string) string {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "/") {
		return "Chrome/" + s
	}
	return s
}

func normalizeDomain(s string) string {
	return strings.TrimLeft(strings.ToLower(strings.TrimSpace(s)), ".")
}

// RuleFor checks the export allowlist before the caller opens a cookie file.
func (p CookiePolicy) RuleFor(profile, domain string) (CookieRule, error) {
	domain = normalizeDomain(domain)
	profile = normalizeProfile(profile)
	if domain == "" || !slices.ContainsFunc(p.Domains, func(s string) bool { return normalizeDomain(s) == domain }) {
		return CookieRule{}, errors.New("domain_not_allowlisted")
	}
	if !profilePattern.MatchString(profile) || !slices.ContainsFunc(p.Profiles, func(s string) bool { return normalizeProfile(s) == profile }) {
		return CookieRule{}, errors.New("profile_not_allowlisted")
	}
	var rule CookieRule
	ok := false
	for key, candidate := range p.Rules {
		if normalizeDomain(key) == domain {
			if ok {
				return CookieRule{}, errors.New("config_unreadable")
			}
			rule, ok = candidate, true
		}
	}
	if !ok && domain == "youtube.com" {
		rule = CookieRule{[][]string{{"__Secure-3PAPISID", "SAPISID"}, {"__Secure-3PSID", "SID"}}, 5}
	}
	invalid := errors.New("domain_has_no_auth_rule")
	if rule.MinCookies < 0 || len(rule.RequiredAny) == 0 {
		return CookieRule{}, invalid
	}
	for _, group := range rule.RequiredAny {
		if len(group) == 0 || slices.ContainsFunc(group, func(v string) bool { return strings.TrimSpace(v) == "" }) {
			return CookieRule{}, invalid
		}
	}
	return rule, nil
}

// Select enforces all required groups, ignoring expired entries and empty
// authentication values. The output retains the original host and path scopes.
func (p CookiePolicy) Select(profile, domain string, jar []*http.Cookie, now time.Time) ([]http.Cookie, error) {
	rule, err := p.RuleFor(profile, domain)
	if err != nil {
		return nil, err
	}
	domain = normalizeDomain(domain)
	var out []http.Cookie
	present := map[string]bool{}
	for _, c := range jar {
		if c == nil || c.Name == "" || c.MaxAge < 0 || !c.Expires.IsZero() && c.Expires.Before(now) {
			continue
		}
		host := normalizeDomain(c.Domain)
		if host != domain && !strings.HasSuffix(host, "."+domain) {
			continue
		}
		for _, s := range []string{c.Name, c.Value, c.Domain, c.Path} {
			if strings.ContainsAny(s, "\x00\t\n\r") {
				return nil, errors.New("cookie_field_has_control_char")
			}
		}
		if c.Value != "" {
			present[c.Name] = true
		}
		out = append(out, *c)
	}
	if len(out) == 0 {
		return nil, errors.New("jar_empty")
	}
	for _, group := range rule.RequiredAny {
		if !slices.ContainsFunc(group, func(s string) bool { return present[s] }) {
			return nil, errors.New("jar_missing_auth_cookies")
		}
	}
	if len(out) < rule.MinCookies {
		return nil, errors.New("jar_too_small")
	}
	return out, nil
}
