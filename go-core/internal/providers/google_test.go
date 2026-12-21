package providers

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// A recorder keeps these provider tests offline even in sandboxes without bind().
type googleTestTransport struct{ http.HandlerFunc }

func (tr googleTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	rr := httptest.NewRecorder()
	tr.ServeHTTP(rr, r)
	return rr.Result(), nil
}

func googleTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	return &Client{Now: func() time.Time { return time.Unix(1800000000, 0) }, HTTP: &http.Client{Transport: googleTestTransport{func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Context().Deadline(); !ok {
			t.Fatal("missing deadline")
		}
		h(w, r)
	}}}}
}

func TestGoogleCloudRefreshRetry(t *testing.T) {
	for _, preemptive := range []bool{true, false} {
		t.Run(fmt.Sprintf("expired_%t", preemptive), func(t *testing.T) {
			refreshes, requests := 0, 0
			c := googleTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.Header.Get("User-Agent") != UserAgent {
					t.Fatal("unexpected HTTP request")
				}
				switch r.URL.String() {
				case googleTokenURL:
					refreshes++
					if r.FormValue("grant_type") != "refresh_token" || r.FormValue("client_id") != "fixture-id" || r.FormValue("client_secret") != "fixture-secret" || r.FormValue("refresh_token") != "fixture-refresh" || r.Header.Get("Authorization") != "" {
						t.Fatal("refresh contract")
					}
					io.WriteString(w, `{"access_token":"fresh","expires_in":3600}`)
				case googleQuotaURL:
					requests++
					raw, _ := io.ReadAll(r.Body)
					if string(raw) != `{"project":"default-cli-project"}` || r.Header.Get("Content-Type") != "application/json" {
						t.Fatal("project contract")
					}
					if r.Header.Get("Authorization") == "Bearer old" && !preemptive {
						w.WriteHeader(401)
						return
					}
					if r.Header.Get("Authorization") != "Bearer fresh" {
						t.Fatal("wrong bearer")
					}
					io.WriteString(w, `{"buckets":[
                        {"modelId":"unknown","remainingFraction":"bogus"},
                        {"modelId":"gemini-2.5-flash","remainingFraction":"0.125","resetTime":"2027-03-02"},
                        {"modelId":"gemini-2.5-pro","remainingAmount":"212","remainingFraction":1.2,"resetTime":"2027-03-01"}]}`)
				default:
					t.Fatal("wrong endpoint")
				}
			})
			s := Session{Token: "old", ClientID: "fixture-id", ClientSecret: "fixture-secret", RefreshToken: "fixture-refresh"}
			if preemptive {
				s.Expiry = c.now().Add(time.Minute)
			}
			d, err := c.GoogleCloudQuota(t.Context(), s)
			if err != nil || refreshes != 1 || requests != map[bool]int{true: 1, false: 2}[preemptive] {
				t.Fatalf("retry mismatch %v", err)
			}
			primary, summary := obj(d["primary"]), obj(d["summary"])
			if primary["model_id"] != "gemini-2.5-pro" || primary["remaining_amount"] != int64(212) || primary["remaining_percent"] != 100 || summary["remaining_percent"] != 12 || summary["reset_time"] != "2027-03-01" {
				t.Fatalf("normalization %v", d)
			}
		})
	}
}

func TestGoogleCloudAuthFailureRedaction(t *testing.T) {
	c := googleTestClient(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "do-not-echo", 400) })
	_, err := c.RefreshGoogle(t.Context(), Session{RefreshToken: "do-not-echo", ClientID: "id", ClientSecret: "do-not-echo"})
	var e *Error
	if !errors.As(err, &e) || !e.Auth || e.Status != 400 || strings.Contains(err.Error(), "do-not-echo") {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestGoogleDegradedView(t *testing.T) {
	c := googleTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"buckets":[{"modelId":"gemini-2.5-pro","remainingFraction":0.7}]}`)
	})
	d, err := c.Google(t.Context(), Session{Token: "fixture"})
	if err != nil || len(arr(d["legacy_google_buckets"])) != 1 || len(arr(d["degraded_reasons"])) != 2 || len(arr(d["buckets"])) != 4 || len(arr(d["quota_groups"])) != 2 || obj(d["summary"])["quota_state"] != "unavailable" || obj(d["summary"])["remaining_percent"] != nil {
		t.Fatalf("unexpected legacy view %v %v", d, err)
	}
}

func TestGoogleAntigravitySidecar(t *testing.T) {
	c := googleTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.String() != "https://127.0.0.1:9090"+agyService || r.Header.Get("x-codeium-csrf-token") != "fixture" || r.Header.Get("Content-Type") != "application/grpc-web+json" || r.Header.Get("x-grpc-web") != "1" || r.Header.Get("Referer") != "https://127.0.0.1:9090/sidecars?settingsOpen=true&settingsScreen=Models" {
			t.Fatal("wrong sidecar headers")
		}
		if raw[0] != 0 || int(binary.BigEndian.Uint32(raw[1:])) != len(raw)-5 || string(raw[5:]) != `{"forceRefresh":true}` {
			t.Fatal("force refresh frame")
		}
		payload := []byte(`{"response":{"groups":[{"displayName":"C","buckets":[
            {"displayName":"A","remainingFraction":0,"disabled":true,"resetTime":"2027-01-01"},
            {"displayName":"B","remainingFraction":0,"resetTime":"2027-01-03"},
            {"displayName":"C","remainingFraction":0.0,"resetTime":"2027-01-02","bucketId":"42"},
            {"displayName":"D","remainingFraction":0}
        ]}]}}`)
		w.Write(append(binary.BigEndian.AppendUint32([]byte{0}, uint32(len(payload))), payload...))
	})
	d, err := c.Google(t.Context(), Session{BaseURL: "https://localhost:9090", CSRF: "fixture"})
	if err != nil || obj(d["summary"])["remaining_percent"] != 0 || obj(d["primary"])["display_name"] != "B" || obj(d["antigravity"])["bucket_id"] != "42" {
		t.Fatalf("sidecar result %v %v", d, err)
	}
}
func TestGoogleAntigravityInvalidFrame(t *testing.T) {
	c := googleTestClient(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte{0, 255, 255, 255, 255, '{', '}'}) })
	if _, err := c.Antigravity(t.Context(), Session{BaseURL: "https://localhost:9090", CSRF: "secret"}); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("frame length validation %v", err)
	}
}

const agyTestScreen = `Models & Quota
GEMINI MODELS
Weekly Limit Remaining 88%
Weekly Limit Remaining 62.50% Refreshes in 5d 12h 5m
Five Hour Limit Remaining 99.78% Quota available
CLAUDE AND GPT MODELS
Weekly Limit Remaining 0.00% Refreshes in 4d 14h
`
const agyTestDisabled = "Disabled: You have hit your weekly limit, the 5-hour limit does not currently apply."

func TestGoogleAntigravityScreen(t *testing.T) {
	now := time.Unix(1800000000, 0)
	if d, err := parseAgyScreen(cleanAgy(agyTestScreen), now); err != nil || agyComplete(d) {
		t.Fatal("partial screen treated as complete")
	}
	d, err := parseAgyScreen(cleanAgy("\x1b[H"+agyTestScreen+"\r"+agyTestDisabled+"\x1b[0m"), now)
	if err != nil || !agyComplete(d) {
		t.Fatalf("complete screen rejected %v", err)
	}
	b := arr(d["buckets"])
	if obj(b[0])["remaining_percent"] != 62 || obj(b[0])["reset_time"] != iso(now.Add(132*time.Hour+5*time.Minute)) || obj(b[1])["reset_time"] != nil || obj(b[2])["remaining_percent"] != 0 || obj(b[3])["disabled"] != true || obj(b[3])["remaining_percent"] != nil {
		t.Fatalf("invalid buckets %v", b)
	}
	if obj(d["antigravity"])["model_label"] != "Claude and GPT models / Weekly Limit" {
		t.Fatal("missing exhausted banner")
	}
}

func TestGoogleAntigravityCache(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1800000000, 0)
	c := &Client{Now: func() time.Time { return now }}
	d, _ := parseAgyScreen(cleanAgy(agyTestScreen+agyTestDisabled), now)
	c.saveGoogleCache(dir, agyCache, d)
	now = now.Add(300 * time.Second)
	got, err := c.Antigravity(t.Context(), Session{CacheDir: dir})
	if err != nil || !agyComplete(got) {
		t.Fatalf("cache boundary %v", err)
	}
	now = now.Add(time.Second)
	if _, err := c.Antigravity(t.Context(), Session{CacheDir: dir}); err == nil {
		t.Fatal("expired cache accepted")
	}
}

func TestGoogleAntigravityLogs(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.Local)
	path := filepath.Join(dir, "cli-20261220_fixture.log")
	log := `Propagating selected model override to backend: label="Model"
I1220 01:00:00.123 RESOURCE_EXHAUSTED (code 429): Individual quota reached. Resets in 1h
ERROR: logging before google.Init: E1220 14:59:59.000000 RESOURCE_EXHAUSTED (code 429): Individual quota reached. Resets in 1h2m3s
I1220 14:59:59.000001 RESOURCE_EXHAUSTED (code 429): Resource has been exhausted. Resets in 4h`
	if err := os.WriteFile(path, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	d := latestAgyLimit(t.Context(), dir, now)
	if d["model_label"] != "Model" || d["reset_in"] != "1h2m3s" || d["reset_time"] != iso(now.Add(time.Hour+2*time.Minute+2*time.Second)) {
		t.Fatalf("invalid event %v", d)
	}
	if latestAgyLimit(t.Context(), dir, now.Add(2*time.Hour)) != nil {
		t.Fatal("expired event accepted")
	}
}

func geminiBatchText(t *testing.T, payload string) string {
	t.Helper()
	chunk, err := json.Marshal([]any{[]any{"wrb.fr", "jSf9Qc", payload}, []any{"di", 1}})
	if err != nil {
		t.Fatal(err)
	}
	return ")]}'\n\n1234\ninvalid\n" + string(chunk) + "\n"
}

func TestGeminiTierGuard(t *testing.T) {
	for tier, status := range map[string]string{"1": "inactive", "2": "active", "3": "active", "4": "active", "6": "active", "true": "unknown", `"2"`: "unknown", "null": "unknown", "99": "unknown", "2.0": "unknown"} {
		t.Run(tier, func(t *testing.T) {
			body := geminiBatchText(t, `[`+tier+`,[[600,0.125,1,[[1792448010,0]]],[5000,0,3,null],[600,1.2,2,null]],true]`)
			d, err := parseGeminiUsage(parseGeminiBatch([]byte(body)))
			if err != nil {
				t.Fatal(err)
			}
			d = guardGemini(d)
			b := arr(d["buckets"])
			if len(b) != 2 || d["subscription_status"] != status || d["available"] != (status == "active") || obj(b[0])["reset_time"] != time.Unix(1792448010, 0).UTC().Format(time.RFC3339) || obj(b[0])["used_percent"] != 12 {
				t.Fatalf("tier mismatch %v", d)
			}
			if status == "active" {
				if obj(b[0])["remaining_percent"] != 88 || obj(d["summary"])["remaining_percent"] != 0 || obj(d["primary"])["window"] != "weekly" {
					t.Fatalf("wrong percentages %v", d)
				}
			} else if obj(d["summary"])["remaining_percent"] != nil || obj(b[0])["remaining_percent"] != nil || obj(d["primary"])["remaining_percent"] != nil {
				t.Fatal("exposed unverified quota")
			}
		})
	}
}

const geminiTestPage = `{"cfb2h":"version","FdrFJe":"session","SNlM0e":"secret-at"}`

func TestGeminiUsageAndCache(t *testing.T) {
	t.Setenv("AI_LIMIT_GEMINI_APP_CACHE_TTL_SEC", "120")
	t.Setenv("AI_LIMIT_GEMINI_APP_CACHE_STALE_SEC", "1800")
	now := time.Unix(1800000000, 0)
	calls := 0
	c := googleTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 2 {
			http.Error(w, "secret-at", 503)
			return
		}
		if r.Method == "GET" && r.URL.String() == geminiPage && r.Header.Get("Cookie") == "SID=fixture" {
			w.Header().Set("Set-Cookie", "SID=rotated; Path=/; Secure")
			io.WriteString(w, geminiTestPage)
			return
		}
		q := r.URL.Query()
		if r.URL.Path != "/_/BardChatUi/data/batchexecute" || q.Get("rpcids") != "jSf9Qc" || q.Get("bl") != "version" || q.Get("f.sid") != "session" || q.Get("source-path") != "/usage" || q.Get("rt") != "c" || r.FormValue("at") != "secret-at" || r.FormValue("f.req") != `[[["jSf9Qc","[]",null,"generic"]]]` || r.Header.Get("X-Same-Domain") != "1" || r.Header.Get("Cookie") != "SID=rotated" {
			t.Fatal("usage request contract")
		}
		io.WriteString(w, geminiBatchText(t, `[2,[[600,0.25,1,[[1792448010,0]]]]]`))
	})
	c.Now = func() time.Time { return now }
	s := Session{CacheDir: t.TempDir(), Cookie: "SID=fixture"}
	d, err := c.Gemini(t.Context(), s)
	if err != nil || obj(d["summary"])["remaining_percent"] != 75 || calls != 2 {
		t.Fatalf("live %v %v", d, err)
	}
	now = now.Add(120 * time.Second)
	d, err = c.Gemini(t.Context(), s)
	if err != nil || d["cache_stale"] != false || calls != 2 || d["cache_age_seconds"] != 120 {
		t.Fatalf("cache %v %v", d, err)
	}
	s.Force = true
	d, err = c.Gemini(t.Context(), s)
	if err != nil || d["cache_stale"] != true || calls != 3 {
		t.Fatalf("force refresh fallback %v %v", d, err)
	}
	now = now.Add(1681 * time.Second)
	if _, err = c.Gemini(t.Context(), s); err == nil || strings.Contains(err.Error(), "secret-at") {
		t.Fatal("expired cache accepted or secret leaked")
	}
}

func TestGeminiLegacyRPC(t *testing.T) {
	calls := 0
	c := googleTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method == "GET" {
			io.WriteString(w, geminiTestPage)
			return
		}
		if r.URL.Query().Get("rpcids") == "jSf9Qc" {
			io.WriteString(w, geminiBatchText(t, `[2,[]]`))
			return
		}
		io.WriteString(w, geminiBatchText(t, `[{"quotaInfo":{"L7c":"80","Cfa":123,"Hna":200}},["id","Gemini Flash","Description",null,null,null,null,null,null,null,null,null,null,null,null,"Flash"]]`))
	})
	d, err := c.Gemini(t.Context(), Session{Cookie: "__Secure-3PSID=test"})
	if err != nil || calls != 8 || d["available"] != false || obj(d["summary"])["remaining_percent"] != nil || len(arr(d["models"])) != 1 || len(arr(d["buckets"])) != 1 {
		t.Fatalf("fallback %v %v", d, err)
	}
}

func TestGeminiCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (&Client{}).Gemini(ctx, Session{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// agyOrigin guards the live sidecar path (agySidecar). These cases were
// previously covered through the retired AntigravityOrigin discovery helper.
func TestGoogleAntigravityOriginFilter(t *testing.T) {
	for raw, want := range map[string]string{
		"https://example.org:443/sidecars":             "",
		"http://127.0.0.1:9090":                        "",
		"https://user@127.0.0.1:9090":                  "",
		"https://127.0.0.1:0":                          "",
		"https://127.0.0.1:8989/app":                   "https://127.0.0.1:8989",
		"https://localhost:9090/sidecars?token=secret": "https://127.0.0.1:9090",
	} {
		if got := agyOrigin(raw); got != want {
			t.Errorf("agyOrigin(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestGeminiUnverifiedCachedEntitlement(t *testing.T) {
	now := time.Unix(1800000000, 0)
	c := &Client{Now: func() time.Time { return now }}
	dir := t.TempDir()
	c.saveGoogleCache(dir, geminiCache, Data{"available": true, "summary": Data{"remaining_percent": 100}, "primary": Data{"remaining_percent": 100}, "buckets": []any{Data{"remaining_percent": 100}}})
	d, err := c.Gemini(t.Context(), Session{CacheDir: dir})
	if err != nil || d["available"] != false || obj(d["summary"])["remaining_percent"] != nil || obj(d["primary"])["remaining_percent"] != nil || obj(arr(d["buckets"])[0])["remaining_percent"] != nil {
		t.Fatalf("unverified cache %v %v", d, err)
	}
	now = now.Add(-time.Second)
	if data, _ := c.readGoogleCache(dir, geminiCache, 120); data != nil {
		t.Fatal("future cache accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, geminiCache), []byte(`{"schema_version":1,"cached_at":1799999999,"data":{"available":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if data, _ := c.readGoogleCache(dir, geminiCache, 120); data != nil {
		t.Fatal("legacy schema accepted")
	}
}

func TestGoogleSessionFiles(t *testing.T) {
	fs := fstest.MapFS{
		".gemini/oauth_creds.json":                         {Data: []byte(`{"access_token":" example ","refresh_token":"refresh","expiry_date":"1800000000123"}`)},
		".gemini/config/projects/default-cli-project.json": {Data: []byte(`{"id":" project "}`)},
	}
	s, err := ResolveGoogleSession(fs, "id", "secret")
	if err != nil || s.Token != "example" || s.RefreshToken != "refresh" || s.Expiry.UnixMilli() != 1800000000123 || s.ProjectID != "project" {
		t.Fatal("unexpected session")
	}
	delete(fs, ".gemini/config/projects/default-cli-project.json")
	if s, err = ResolveGoogleSession(fs, "id", "secret"); err != nil || s.ProjectID != "default-cli-project" {
		t.Fatal("wrong default project")
	}
	fs[".gemini/oauth_creds.json"].Data = []byte("secret-invalid-json")
	var e *Error
	if _, err = ResolveGoogleSession(fs, "id", "secret"); !errors.As(err, &e) || e.Auth || strings.Contains(err.Error(), "secret") {
		t.Fatal("malformed credentials classification")
	}
	if _, err = ResolveGoogleSession(nil, "id", "secret"); !errors.As(err, &e) || !e.Auth {
		t.Fatal("missing credentials classification")
	}
}
