package credits

import (
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/providers"
)

// Only authentication failures may advance GoogleFlow to the next browser
// profile; transient upstream failures stop immediately and stay non-auth.
func TestFlowAuthVersusTransientClassification(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		code    string
		auth    bool
		reasons []string
	}{
		{
			name:    "401 is sign-in and tries every profile",
			handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) },
			code:    "sign_in_required", auth: true, reasons: []string{"sign_in_required", "sign_in_required"},
		},
		{
			name:    "403 is sign-in",
			handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) },
			code:    "sign_in_required", auth: true, reasons: []string{"sign_in_required", "sign_in_required"},
		},
		{
			name: "interactive account redirect is sign-in",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "https://accounts.google.com/v3/signin?continue=synthetic")
				w.WriteHeader(302)
			},
			code: "sign_in_required", auth: true, reasons: []string{"sign_in_required", "sign_in_required"},
		},
		{
			name:    "503 is transient and stops",
			handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) },
			code:    "google_flow_request_failed", auth: false, reasons: []string{"upstream_error"},
		},
		{
			name:    "429 is transient and stops",
			handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429) },
			code:    "google_flow_request_failed", auth: false, reasons: []string{"upstream_error"},
		},
		{
			name:    "page without tokens stops",
			handler: func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `<html>synthetic</html>`) },
			code:    "google_flow_tokens_missing", auth: false, reasons: []string{"tokens_missing"},
		},
		{
			name: "rpc auth failure after page is sign-in",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					io.WriteString(w, googlePage)
					return
				}
				w.WriteHeader(401)
			},
			code: "sign_in_required", auth: true, reasons: []string{"sign_in_required", "sign_in_required"},
		},
		{
			name: "rpc 500 after page is transient",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					io.WriteString(w, googlePage)
					return
				}
				w.WriteHeader(500)
			},
			code: "google_flow_request_failed", auth: false, reasons: []string{"upstream_error"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := offline(t, tc.handler)
			c.Now = func() time.Time { return fixtureTime }
			sessions := []Session{{Profile: "A", Cookie: "SID=synthetic-a"}, {Profile: "B", Cookie: "SID=synthetic-b"}}
			_, d, err := c.GoogleFlow(t.Context(), sessions, "", false)
			var pe *providers.Error
			if !errors.As(err, &pe) || pe.Code != tc.code || pe.Auth != tc.auth {
				t.Fatalf("got %#v, want %s auth=%v", err, tc.code, tc.auth)
			}
			noSecrets(t, d)
			diag := list(d["profile_diagnostics"])
			if len(diag) != len(tc.reasons) {
				t.Fatalf("diagnostics %v, want reasons %v", diag, tc.reasons)
			}
			for i, want := range tc.reasons {
				if g := obj(diag[i]); g["reason"] != want || g["status"] != "skipped" {
					t.Errorf("diag %d = %v, want %s", i, g, want)
				}
			}
		})
	}
}

func TestFlowFallsThroughToSecondProfileOnAuth(t *testing.T) {
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		if sid, _ := r.Cookie("SID"); sid == nil || sid.Value != "synthetic-b" {
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" {
			io.WriteString(w, googlePage)
			return
		}
		batch(w, "nzlxg", []any{10, 1, 1, 2, 0, 10})
	})
	c.Now = func() time.Time { return fixtureTime }
	sessions := []Session{{Profile: "A", Cookie: "SID=synthetic-a"}, {Profile: "Empty"}, {Profile: "B", Cookie: "SID=synthetic-b"}}
	_, d, err := c.GoogleFlow(t.Context(), sessions, "", false)
	if err != nil || d["browser_profile"] != "B" {
		t.Fatal(d, err)
	}
	noSecrets(t, d)
	diag := list(d["profile_diagnostics"])
	want := [][2]string{{"A", "sign_in_required"}, {"Empty", "cookie_read_failed"}, {"B", "ok"}}
	if len(diag) != len(want) {
		t.Fatal(diag)
	}
	for i, w := range want {
		if g := obj(diag[i]); g["profile"] != w[0] || g["reason"] != w[1] {
			t.Errorf("diag %d = %v, want %v", i, g, w)
		}
	}
	// The preferred profile is tried first even when listed last.
	c2 := offline(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	_, d, _ = c2.GoogleFlow(t.Context(), sessions, "B", false)
	if diag := list(d["profile_diagnostics"]); len(diag) != 1 || obj(diag[0])["profile"] != "B" {
		t.Fatalf("preferred profile not first: %v", diag)
	}
}
