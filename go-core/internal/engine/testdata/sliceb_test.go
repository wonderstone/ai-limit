// Run this optional integration test explicitly when both
// slices are present. It supplies fake transport responses and no credentials.
package engine_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/wonderstone/ai-limit/go-core/internal/credits"
	"github.com/wonderstone/ai-limit/go-core/internal/engine"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
)

type transport struct{}

func (transport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"12.50"}]}`)), Request: r}, nil
}
func TestSliceBMethods(t *testing.T) {
	httpClient := &http.Client{Transport: transport{}}
	u := &providers.Client{HTTP: httpClient}
	b := &credits.Client{HTTP: httpClient}
	cfg := engine.DefaultConfig()
	cfg.Home = t.TempDir()
	cfg.ConfigDir = cfg.Home
	reg := engine.LocalRegistry(cfg)
	reg.Providers["deepseek"] = engine.Bind("deepseek", u.DeepSeek, providers.Session{Token: "synthetic"})
	reg.Providers["codex"] = engine.BindCodex(u.CurrentCodex, nil, providers.CodexFallback{}, providers.CodexFallback{})
	reg.Providers["google_flow"] = engine.BindFlow(b.GoogleFlow, nil, "")
	reg.Credits = engine.BindCredits(b.APIBalances, cfg.ConfigDir, nil)
	for name, method := range map[string]func(context.Context, providers.Session) (model.Object, error){
		"claude": u.Claude, "google": u.Google, "grok": u.Grok, "gemini": u.Gemini, "venice": u.Venice, "runninghub": u.RunningHub, "cloudflare": u.Cloudflare, "copilot": u.Copilot,
	} {
		_ = engine.Bind(name, method, providers.Session{})
	}
	e := engine.New(cfg, reg)
	defer e.Close()
	q := e.Quota(t.Context(), false, true)
	if q.Providers["deepseek"]["available"] != true || len(q.APICredits.Providers) != 3 || q.Providers["google_flow"] != nil || q.Providers["codex"]["allow_app_server"] != false {
		t.Fatal("unexpected integrated response")
	}
}
