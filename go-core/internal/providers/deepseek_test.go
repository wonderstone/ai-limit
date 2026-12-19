package providers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Run the actual http.Client with a recorder transport. This lets every test
// inspect the production host, path and deadline without opening a socket.
type quotaTransport struct{ http.Handler }

func (h quotaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Result(), nil
}
func quotaClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	return &Client{HTTP: &http.Client{Transport: quotaTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("missing deadline")
		}
		if r.URL.Scheme != "https" {
			t.Error("insecure endpoint")
		}
		handler(w, r)
	})}}, Now: func() time.Time { return time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC) }}
}
func quotaError(t *testing.T, err error, auth bool) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Auth != auth || strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("unsafe or misclassified error %v", err)
	}
}

func TestDeepSeekBalance(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.String() != "https://api.deepseek.com/user/balance" ||
			r.Header.Get("Authorization") != "Bearer key" || r.Header.Get("Accept") != "application/json" || r.UserAgent() != UserAgent {
			t.Error("bad request")
		}
		io.WriteString(w, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"23.4500"}]}`)
	})
	d, err := c.DeepSeek(t.Context(), Session{Token: " key "})
	if err != nil || obj(arr(d["balance_infos"])[0])["total_balance"] != "23.4500" {
		t.Fatalf("%v %v", d, err)
	}
}

func TestCollectorsMissingCredentials(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("unexpected request") })
	for _, read := range []func(context.Context, Session) (Data, error){c.DeepSeek, c.Venice, c.Copilot, c.Grok, c.Cloudflare, c.RunningHub} {
		_, err := read(t.Context(), Session{})
		quotaError(t, err, true)
	}
}

func TestCollectorsAuthRedaction(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "sentinel", 403) })
	for _, read := range []func(context.Context, Session) (Data, error){c.DeepSeek, c.Venice, c.Copilot, c.Grok, c.Cloudflare, c.RunningHub} {
		_, err := read(t.Context(), Session{Cookie: "sso=sentinel; vses2=sentinel", Token: "sentinel"})
		quotaError(t, err, true)
	}
}
