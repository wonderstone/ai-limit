package parity

import (
	"strings"
	"testing"
	"time"
)

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		name, a, b string
		match      bool
	}{
		{"clock", `{"checked_at":"2026-01-01T00:00:00Z"}`, `{"checked_at":"2026-01-01T00:00:01Z"}`, true},
		{"observed clock", `{"observed_at":"2026-01-01T00:00:00Z"}`, `{"observed_at":"2026-01-01T00:00:01Z"}`, true},
		{"drift", `{"observed_at":"2026-01-01T00:00:00Z"}`, `{"observed_at":"2026-01-01T00:00:02Z"}`, false},
		{"fetch clock", `{"fetched_at":"2026-01-01T00:00:00Z"}`, `{"fetched_at":"2026-01-01T01:00:01+01:00"}`, true},
		{"fetch drift", `{"fetched_at":"2026-01-01T00:00:00Z"}`, `{"fetched_at":"2026-01-01T00:00:01.001Z"}`, false},
		{"update clock", `{"updated_at":"2026-01-01T00:00:00.5Z"}`, `{"updated_at":"2026-01-01T00:00:01.5Z"}`, true},
		{"update drift", `{"updated_at":"2026-01-01T00:00:00Z"}`, `{"updated_at":"2026-01-01T00:00:02Z"}`, false},
		{"invalid clock", `{"updated_at":"yesterday"}`, `{"updated_at":"today"}`, false},
		{"source clock", `{"source_updated_at":"2026-01-01T00:00:00Z"}`, `{"source_updated_at":"2026-01-01T00:00:01Z"}`, false},
		{"reset", `{"reset_time":"2026-01-01T00:00:00Z"}`, `{"reset_time":"2026-01-01T00:00:01Z"}`, false},
		{"age", `{"cache":{"age_seconds":2.5}}`, `{"cache":{"age_seconds":3.5}}`, true},
		{"age drift", `{"cache":{"age_seconds":2.5}}`, `{"cache":{"age_seconds":3.501}}`, false},
		{"past exact boundary", `{"age_seconds":2}`, `{"age_seconds":3.00000000000000001}`, false},
		{"elapsed", `{"duration_ms":5}`, `{"duration_ms":1005}`, true},
		{"ttl", `{"ttl_seconds":5}`, `{"ttl_seconds":6}`, false},
		{"money", `{"total":0.1}`, `{"total":0.10000000000000001}`, false},
		{"integer", `9007199254740992`, `9007199254740993`, false},
		{"number", `1.0`, `1`, true},
		{"string", `"1"`, `1`, false},
		{"bool", `true`, `1`, false},
		{"missing", `{"x":null}`, `{}`, false},
		{"null", `null`, `[]`, false},
		{"providers", `{"providers":{"a":{}}}`, `{"providers":{"b":{}}}`, false},
		{"extra", `{}`, `{"total":null}`, false},
		{"array", `[0,1]`, `[1,0]`, false},
		{"trailing", `[]`, `[] {}`, false},
		{"private", `{"error":"SECRET"}`, `{"error":null}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := Compare([]byte(c.a), []byte(c.b), time.Second)
			if (err == nil) != c.match {
				t.Fatal("unexpected comparison", err)
			}
			if err != nil && strings.Contains(err.Error(), "SECRET") {
				t.Fatal("value leakage")
			}
		})
	}
}

func TestIgnoreCacheAge(t *testing.T) {
	options := Options{Tolerance: time.Second, IgnoreCacheAge: true}
	for _, c := range []struct {
		name, a, b string
		match      bool
	}{
		{"numeric ages", `{"cache_age_seconds":0,"cache":{"age_seconds":4.5}}`, `{"cache_age_seconds":90,"cache":{"age_seconds":120}}`, true},
		{"missing age", `{"age_seconds":10}`, `{}`, false},
		{"null age", `{"cache_age_seconds":10}`, `{"cache_age_seconds":null}`, false},
		{"numeric string", `{"age_seconds":10}`, `{"age_seconds":"10"}`, false},
		{"different strings", `{"age_seconds":"10"}`, `{"age_seconds":"90"}`, false},
		{"duration drift", `{"duration_seconds":1}`, `{"duration_seconds":3}`, false},
		{"timestamp drift", `{"observed_at":"2026-01-01T00:00:00Z"}`, `{"observed_at":"2026-01-01T00:00:02Z"}`, false},
		{"cache status", `{"cache":{"age_seconds":1,"status":"live"}}`, `{"cache":{"age_seconds":30,"status":"stale"}}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := CompareWithOptions([]byte(c.a), []byte(c.b), options)
			if (err == nil) != c.match {
				t.Fatal("unexpected comparison", err)
			}
		})
	}
}
