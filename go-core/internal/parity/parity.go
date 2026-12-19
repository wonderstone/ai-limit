// Package parity compares shadow responses without printing private values.
package parity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxBytes = 8 << 20

// Options controls which differences the comparison allows.
type Options struct {
	Tolerance      time.Duration
	IgnoreCacheAge bool // Ignore differences between numeric values of age_seconds or cache_age_seconds.
}

// Compare checks the entire JSON tree, including nulls, array order and
// provider membership. Only wall-clock observations and measured durations
// may drift. Reset times, expiry dates, configured TTLs and money are exact.
func Compare(reference, actual []byte, tolerance time.Duration) error {
	return CompareWithOptions(reference, actual, Options{Tolerance: tolerance})
}

// CompareWithOptions compares two JSON snapshots with the supplied options.
func CompareWithOptions(reference, actual []byte, options Options) error {
	if options.Tolerance < 0 {
		return errors.New("negative tolerance")
	}
	a, e := decode(reference)
	if e != nil {
		return fmt.Errorf("reference: %w", e)
	}
	b, e := decode(actual)
	if e != nil {
		return fmt.Errorf("response: %w", e)
	}
	return compare("$", "", a, b, options)
}
func decode(b []byte) (any, error) {
	if len(b) > MaxBytes || !utf8.Valid(b) {
		return nil, errors.New("invalid or oversized snapshot")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid JSON")
	}
	return v, nil
}
func compare(path, key string, a, b any, options Options) error {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			break
		}
		for _, k := range slices.Sorted(maps.Keys(x)) {
			v, ok := y[k]
			if !ok {
				return fmt.Errorf("%s.%s: missing key", path, k)
			}
			if err := compare(path+"."+k, k, x[k], v, options); err != nil {
				return err
			}
		}
		for _, k := range slices.Sorted(maps.Keys(y)) {
			if _, ok := x[k]; !ok {
				return fmt.Errorf("%s.%s: unexpected key", path, k)
			}
		}
		return nil
	case []any:
		y, ok := b.([]any)
		if !ok {
			break
		}
		if len(x) != len(y) {
			return fmt.Errorf("%s: different array length", path)
		}
		for i := range x {
			if err := compare(fmt.Sprintf("%s[%d]", path, i), "", x[i], y[i], options); err != nil {
				return err
			}
		}
		return nil
	case string:
		y, ok := b.(string)
		if !ok {
			break
		}
		if x == y {
			return nil
		}
		switch key {
		case "observed_at", "fetched_at", "updated_at", "generated_at", "checked_at", "points_expiry_observed_at", "cached_at":
			t, e := time.Parse(time.RFC3339Nano, x)
			u, f := time.Parse(time.RFC3339Nano, y)
			if e == nil && f == nil && t.Sub(u).Abs() <= options.Tolerance {
				return nil
			}
		}
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			break
		}
		if x == y {
			return nil
		}
		nx, valid := decimal(x)
		ny, validY := decimal(y)
		if valid && validY && nx.Cmp(ny) == 0 {
			return nil
		}
		var unit time.Duration
		switch key {
		case "age_seconds", "cache_age_seconds":
			if options.IgnoreCacheAge {
				return nil
			}
			unit = time.Second
		case "duration_seconds", "elapsed_seconds", "cached_at":
			unit = time.Second
		case "duration_ms", "elapsed_ms":
			unit = time.Millisecond
		case "hours_to_expire":
			unit = time.Hour
		}
		if valid && validY && unit > 0 && options.Tolerance > 0 {
			delta := new(big.Rat).Sub(nx, ny)
			if delta.Abs(delta).Cmp(big.NewRat(int64(options.Tolerance), int64(unit))) <= 0 {
				return nil
			}
		}
	default:
		if a == b {
			return nil
		}
	}
	return fmt.Errorf("%s: value or type mismatch (%T, %T)", path, a, b)
}
func decimal(n json.Number) (*big.Rat, bool) {
	s := n.String()
	if len(s) > 1024 {
		return nil, false
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 && len(s)-i > 6 {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}

// Check compares any JSON route using the supplied Go HTTP handler. It
// deliberately avoids a second listener and never follows redirects.
func Check(ctx context.Context, h http.Handler, path string, status int, reference []byte, tolerance time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1"+path, nil)
	if err != nil || !strings.HasPrefix(path, "/") {
		return errors.New("invalid shadow path")
	}
	req.RemoteAddr = "127.0.0.1:1"
	dst := &capture{headers: http.Header{}}
	h.ServeHTTP(dst, req)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if dst.status != status {
		return fmt.Errorf("HTTP status %d, want %d", dst.status, status)
	}
	if dst.oversize {
		return errors.New("oversized response")
	}
	return Compare(reference, dst.body.Bytes(), tolerance)
}

type capture struct {
	headers  http.Header
	status   int
	body     bytes.Buffer
	oversize bool
}

func (c *capture) Header() http.Header    { return c.headers }
func (c *capture) WriteHeader(status int) { c.status = status }
func (c *capture) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = 200
	}
	if len(b) > MaxBytes-c.body.Len() {
		c.oversize = true
		return 0, io.ErrShortWrite
	}
	return c.body.Write(b)
}
