// Package model contains the public wire shapes. Object preserves the difference
// between absent and explicit null in provider-specific and sparse error records.
package model

import (
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	Module         = "ai-limit-local-api"
	Version        = "0.4.13"
	Build          = "406"
	CreditContract = "api-credit/v1"
	MaxGrants      = 256
)

type Object = map[string]any
type Records = map[string]Object

type WidgetBridge struct {
	Status         string   `json:"status"`
	Healthy        bool     `json:"healthy"`
	CacheFile      string   `json:"cache_file"`
	ObservedAt     *string  `json:"observed_at"`
	AgeSeconds     *float64 `json:"age_seconds"`
	TTLSeconds     float64  `json:"ttl_seconds"`
	FreshProviders []string `json:"fresh_providers"`
}
type Health struct {
	Module       string       `json:"module"`
	Status       string       `json:"status"`
	ObservedAt   string       `json:"observed_at"`
	Version      string       `json:"version"`
	Build        string       `json:"build"`
	WidgetBridge WidgetBridge `json:"widget_bridge"`
}
type Credits struct {
	Contract  string  `json:"contract"`
	Providers Records `json:"providers"`
}
type Quota struct {
	Module          string       `json:"module"`
	ObservedAt      string       `json:"observed_at"`
	GeneratedAt     string       `json:"generated_at"`
	CacheAgeSeconds float64      `json:"cache_age_seconds"`
	CacheHit        bool         `json:"cache_hit"`
	WidgetBridge    WidgetBridge `json:"widget_bridge"`
	Providers       Records      `json:"providers"`
	APICredits      Credits      `json:"api_credits"`
}
type DiskCache struct {
	CachedAt float64 `json:"cached_at"`
	Payload  Object  `json:"payload"`
}
type DaemonState struct {
	TS       string   `json:"ts"`
	Claude   *float64 `json:"claude_5h,omitempty"`
	Codex    *float64 `json:"codex_5h,omitempty"`
	DeepSeek any      `json:"deepseek_balance,omitempty"`
	Google   *float64 `json:"google_daily,omitempty"`
	// GoogleMetric names the source of Google ("gemini_models" or "summary"),
	// so a baseline from one metric never suppresses an alert on the other.
	GoogleMetric string `json:"google_metric,omitempty"`
}
type Tokens struct {
	Input       int64           `json:"input"`
	CacheCreate int64           `json:"cache_create"`
	CacheRead   int64           `json:"cache_read"`
	Output      int64           `json:"output"`
	Calls       int             `json:"calls"`
	Days        map[string]bool `json:"days"`
}

func Lang() string {
	for _, key := range []string{"AI_LIMIT_LANG", "LC_ALL", "LC_CTYPE", "LANG"} {
		if v := os.Getenv(key); v != "" {
			if strings.HasPrefix(strings.ToLower(v), "zh") {
				return "zh"
			}
			break
		}
	}
	return "en"
}
func Text(v any) string { s, _ := v.(string); return s }
func Obj(v any) Object  { m, _ := v.(Object); return m }
func List(v any) []any {
	switch a := v.(type) {
	case []any:
		return a
	case []Object:
		out := make([]any, len(a))
		for i, o := range a {
			out[i] = o
		}
		return out
	}
	return nil
}
func Number(v any) (float64, bool) {
	var n float64
	switch x := v.(type) {
	case float64:
		n = x
	case int:
		n = float64(x)
	case int64:
		n = float64(x)
	case json.Number:
		var err error
		n, err = x.Float64()
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	return n, !math.IsInf(n, 0) && !math.IsNaN(n)
}
func Amount(v any) (float64, bool) {
	if s, ok := v.(string); ok {
		n, e := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if e != nil {
			return 0, false
		}
		return Number(n)
	}
	return Number(v)
}
func Truth(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case Object:
		return len(x) > 0
	case []any:
		return len(x) > 0
	}
	n, ok := Number(v)
	return !ok || n != 0
}
func First(values ...any) any {
	for _, v := range values {
		if Truth(v) {
			return v
		}
	}
	return values[len(values)-1]
}
func Time(v any) time.Time { t, _ := time.Parse(time.RFC3339Nano, Text(v)); return t }
func ISO(t time.Time) string {
	if t.Nanosecond()/1000 == 0 {
		return t.UTC().Format(time.RFC3339)
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}
func Round(n float64, digits int) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(n, 'f', digits, 64), 64)
	return v
}
func Project(o Object, fields string) Object {
	r := Object{}
	for _, k := range strings.Fields(fields) {
		r[k] = o[k]
	}
	return r
}
func Clone[T any](v T) T {
	var dst T
	b, err := json.Marshal(v)
	if err == nil {
		_ = json.Unmarshal(b, &dst)
	}
	return dst
}
