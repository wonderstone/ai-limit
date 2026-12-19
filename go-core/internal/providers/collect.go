package providers

import (
	"context"
	"errors"
	"strings"
)

// Collect dispatches one usage read. API billing and Google Flow are
// separate credits.Client methods, with different account bindings and TTLs.
func (c *Client) Collect(ctx context.Context, name string, s Session) (Data, error) {
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = c.deadline(ctx)
		defer cancel()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "claude":
		return c.Claude(ctx, s)
	case "claude-api":
		return c.ClaudeCredits(ctx, s)
	case "openai", "codex":
		return c.Codex(ctx, s)
	case "google":
		return c.Google(ctx, s)
	case "gemini", "gemini-app":
		return c.Gemini(ctx, s)
	case "antigravity":
		return c.Antigravity(ctx, s)
	case "deepseek":
		return c.DeepSeek(ctx, s)
	case "venice":
		return c.Venice(ctx, s)
	case "cursor":
		// This checkout tracks Cursor through the shared Grok Build pool.
		// Never forward Cursor's own credentials to a different origin.
		if s.Source != "grok" && s.Snapshot == nil {
			return nil, fail("grok_binding_required", false)
		}
		return c.Grok(ctx, s)
	case "grok":
		return c.Grok(ctx, s)
	case "github-copilot", "copilot":
		return c.Copilot(ctx, s)
	case "cloudflare":
		return c.Cloudflare(ctx, s)
	case "runninghub":
		return c.RunningHub(ctx, s)
	default:
		return nil, fail("unsupported_provider", false)
	}
}

// Profiles retries only rejected login sessions. All candidates share one
// deadline. A billing binding must use its own session, never this search.
func (c *Client) Profiles(ctx context.Context, name string, candidates []Session) (Data, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	switch name {
	case "cloudflare":
		return c.CloudflareProfiles(ctx, candidates)
	case "codex", "claude":
	default:
		return nil, fail("unsupported_profile_search", false)
	}
	var rejected error
	for _, s := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Ignore profiles containing only tracking cookies. NextAuth can
		// split one session across multiple numbered cookies.
		if name == "codex" && s.Token == "" && !hasChatGPTSession(s.Cookie) {
			continue
		}
		if name == "claude" && (cookieValue(s.Cookie, "lastActiveOrg") == "" || cookieValue(s.Cookie, "sessionKey") == "") {
			continue
		}
		d, e := c.Collect(ctx, name, s)
		if e == nil {
			return d, nil
		}
		var pe *Error
		if !errors.As(e, &pe) || !pe.Auth {
			return nil, e
		}
		if rejected == nil || name == "claude" {
			rejected = e
		}
	}
	if rejected == nil {
		rejected = fail("auth_unavailable", true)
	}
	return nil, rejected
}

func hasChatGPTSession(header string) bool {
	for part := range strings.SplitSeq(header, ";") {
		key, value, found := strings.Cut(strings.TrimSpace(part), "=")
		if found && value != "" && strings.HasPrefix(key, "__Secure-next-auth.session-token") {
			return true
		}
	}
	return false
}
