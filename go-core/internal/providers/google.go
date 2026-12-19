package providers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	googleQuotaURL = "https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuota"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	geminiCache    = "gemini-app-usage.json"
	agyCache       = "antigravity-cli-usage.json"
	googleMaxBytes = 4 << 20
)

// Google prioritizes real Antigravity windows over the distinct Cloud Code model
// limits. Legacy values remain available to adapters under legacy_google_buckets.
func (c *Client) Google(ctx context.Context, s Session) (Data, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	data, reasons := c.antigravitySources(ctx, s)
	if data != nil {
		return data, nil
	}
	legacy, err := c.GoogleCloudQuota(ctx, s)
	if err != nil {
		return nil, err
	}
	limit := latestAgyLimit(ctx, s.LogDir, c.now())
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return degradedGoogle(legacy, limit, reasons), nil
}

// RefreshGoogle returns an updated session for the credential owner to persist.
// Credentials never enter the public usage response or quota cache.
func (c *Client) RefreshGoogle(ctx context.Context, s Session) (Session, error) {
	if strings.TrimSpace(s.RefreshToken) == "" {
		return Session{}, fail("google_refresh_missing", true)
	}
	if s.ClientID == "" || s.ClientSecret == "" {
		return Session{}, fail("google_client_config_missing", false)
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.RefreshToken}, "client_id": {s.ClientID}, "client_secret": {s.ClientSecret}}
	d, err := c.json(ctx, "POST", googleTokenURL, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
	if err != nil {
		var e *Error
		if errors.As(err, &e) && (e.Status == 400 || e.Status == 401 || e.Status == 403) {
			return Session{}, &Error{Code: "google_auth_expired", Status: e.Status, Auth: true}
		}
		return Session{}, err
	}
	s.Token = strings.TrimSpace(str(d["access_token"]))
	seconds, ok := number(d["expires_in"])
	if !ok || seconds <= 0 || seconds > float64(math.MaxInt64/int64(time.Second)) || s.Token == "" {
		return Session{}, fail("google_refresh_invalid", true)
	}
	s.Expiry = c.now().Add(time.Duration(seconds) * time.Second)
	return s, nil
}

// GoogleCloudQuota queries Cloud Code directly, refreshing one minute before
// expiry and retrying a rejected token once.
func (c *Client) GoogleCloudQuota(ctx context.Context, s Session) (Data, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if strings.TrimSpace(s.Token) == "" {
		return nil, fail("google_access_missing", true)
	}
	var err error
	if !s.Expiry.IsZero() && !c.now().Add(time.Minute).Before(s.Expiry) {
		if s, err = c.RefreshGoogle(ctx, s); err != nil {
			return nil, err
		}
	}
	project := cmp.Or(strings.TrimSpace(s.ProjectID), "default-cli-project")
	body, _ := json.Marshal(Data{"project": project})
	fetch := func() (Data, error) {
		return c.json(ctx, "POST", googleQuotaURL, map[string]string{
			"Authorization": "Bearer " + s.Token, "Content-Type": "application/json", "Accept": "application/json", "User-Agent": UserAgent,
		}, body)
	}
	data, err := fetch()
	var e *Error
	if errors.As(err, &e) && (e.Status == 401 || e.Status == 403) {
		if s, err = c.RefreshGoogle(ctx, s); err != nil {
			return nil, err
		}
		data, err = fetch()
	}
	if err != nil {
		return nil, err
	}
	return normalizeGoogleCloud(data), nil
}

var googleModels = []string{
	"gemini-2.5-pro", "gemini-2.5-flash", "gemini-3-pro-preview", "gemini-3-flash-preview",
	"gemini-3.1-pro-preview", "gemini-3.1-flash-lite", "gemini-3.1-flash-lite-preview", "gemini-2.5-flash-lite",
}

func googlePercent(raw any) (fraction, percent any) {
	if fraction, ok := number(raw); ok {
		return fraction, int(math.RoundToEven(max(0, min(100, fraction*100))))
	}
	return nil, nil
}

func normalizeGoogleCloud(d Data) Data {
	buckets := []any{}
	var primary, remaining, reset any
	for _, v := range arr(d["buckets"]) {
		raw := obj(v)
		fraction, pct := googlePercent(raw["remainingFraction"])
		var amount any
		if s, ok := raw["remainingAmount"].(string); ok {
			if i, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
				amount = i
			}
		} else if n, ok := number(raw["remainingAmount"]); ok {
			amount = int64(n)
		}
		bucket := Data{
			"model_id":           raw["modelId"],
			"remaining_amount":   amount,
			"remaining_fraction": fraction,
			"remaining_percent":  pct,
			"reset_time":         raw["resetTime"],
		}
		buckets = append(buckets, bucket)
		if pct != nil && (remaining == nil || pct.(int) < remaining.(int)) {
			remaining = pct
		}
		if r := str(raw["resetTime"]); r != "" && (reset == nil || r < str(reset)) {
			reset = r
		}
	}
	priority := func(v any) (int, float64, string) {
		b := obj(v)
		id := str(b["model_id"])
		i := slices.Index(googleModels, id)
		if i == -1 {
			i = len(googleModels)
		}
		f, ok := number(b["remaining_fraction"])
		if !ok {
			f = -1
		}
		return i, -f, id
	}
	slices.SortStableFunc(buckets, func(a, b any) int {
		ai, af, as := priority(a)
		bi, bf, bs := priority(b)
		return cmp.Or(cmp.Compare(ai, bi), cmp.Compare(af, bf), cmp.Compare(as, bs))
	})
	if len(buckets) > 0 {
		primary = buckets[0]
		if reset == nil {
			reset = obj(primary)["reset_time"]
		}
	}
	return Data{"source": "cloudcode-pa.googleapis.com v1internal:retrieveUserQuota", "primary": primary, "buckets": buckets,
		"summary": Data{"remaining_percent": remaining, "reset_time": reset, "bucket_count": len(buckets)}}
}

// The adapter supplies a private directory for one profile. Preserve the Python
// cache envelope and reject snapshots from the future or an older Gemini schema.
func (c *Client) readGoogleCache(dir, name string, ttl int) (Data, int) {
	if dir == "" {
		return nil, 0
	}
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, googleMaxBytes+1))
	var d Data
	if err != nil || len(raw) > googleMaxBytes || json.Unmarshal(raw, &d) != nil {
		return nil, 0
	}
	if name == geminiCache && d["schema_version"] != float64(2) {
		return nil, 0
	}
	saved, ok := number(d["cached_at"])
	age := float64(c.now().UnixNano())/1e9 - saved
	if !ok || age < 0 || age > float64(ttl) {
		return nil, 0
	}
	return obj(d["data"]), int(age)
}

func (c *Client) saveGoogleCache(dir, name string, data Data) {
	if dir == "" || os.MkdirAll(dir, 0700) != nil {
		return
	}
	d := Data{"cached_at": float64(c.now().UnixNano()) / 1e9, "data": data}
	if name == geminiCache {
		d["schema_version"] = 2
	}
	raw, err := json.Marshal(d)
	if err != nil || len(raw) > googleMaxBytes {
		return
	}
	f, err := os.CreateTemp(dir, ".quota-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if f.Close() == nil && err == nil {
		_ = os.Rename(f.Name(), filepath.Join(dir, name))
	}
}
