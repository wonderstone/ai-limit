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
		{"drift", `{"observed_at":"2026-01-01T00:00:00Z"}`, `{"observed_at":"2026-01-01T00:00:02Z"}`, false},
		{"reset", `{"reset_time":"2026-01-01T00:00:00Z"}`, `{"reset_time":"2026-01-01T00:00:01Z"}`, false},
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
