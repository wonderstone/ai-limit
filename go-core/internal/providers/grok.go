package providers

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	GrokCreditsURL = "https://grok.com/grok_api_v2.GrokBuildBilling/GetGrokCreditsConfig"
	GrokUsageURL   = "https://grok.com/?_s=usage"
)

// Grok uses a profile-bound page reading when supplied. An invalid or
// expired reading must not silently switch the user to another account.
func (c *Client) Grok(ctx context.Context, s Session) (Data, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.Snapshot != nil {
		return c.grokSnapshot(s)
	}
	if cookieValue(s.Cookie, "sso") == "" && cookieValue(s.Cookie, "sso-rw") == "" {
		if s.Profile != "" {
			return nil, fail("grok_profile_unavailable", true)
		}
		return nil, fail("grok_session_unavailable", true)
	}
	headers := browserHeaders("https://grok.com", "/?_s=usage", s.Cookie)
	headers["Content-Type"] = "application/grpc-web+proto"
	headers["Accept"] = headers["Content-Type"]
	headers["X-Grpc-Web"] = "1"
	headers["X-User-Agent"] = "connect-es/2.1.1"
	// The unary request carries one empty, uncompressed data frame.
	body, h, err := c.requestHeaders(ctx, "POST", GrokCreditsURL, headers, make([]byte, 5), 1<<20)
	if err != nil {
		return nil, err
	}
	if status := h.Get("Grpc-Status"); status != "" {
		if err := grokStatus(status); err != nil {
			return nil, err
		}
	}
	msg, err := grokFrame(body)
	if err != nil {
		return nil, err
	}
	return normalizeGrok(msg)
}

func (c *Client) grokSnapshot(s Session) (Data, error) {
	r := s.Snapshot
	account := strings.TrimSpace(str(r["account"]))
	observed, oe := time.Parse(time.RFC3339, str(r["observed_at"]))
	reset, re := time.Parse(time.RFC3339, str(r["reset_time"]))
	now := c.now()
	used, ok := number(r["used_percent"])
	_, text := r["used_percent"].(string)
	if s.Profile == "" || s.Binding != s.Profile || r["format"] != "ai-limit.page/v1" || r["provider"] != "grok" || r["source"] != GrokUsageURL ||
		account == "" || utf8.RuneCountInString(account) > 160 || !ok || text || used < 0 || used > 100 ||
		oe != nil || re != nil || observed.After(now.Add(5*time.Second)) || !reset.After(observed) || reset.Sub(observed) > 8*24*time.Hour || !reset.After(now) {
		return nil, fail("grok_snapshot_unavailable", false)
	}
	return Data{"source": GrokUsageURL, "page_snapshot": true, "observed_at": r["observed_at"], "reset_time": r["reset_time"],
		"summary": Data{"window": "weekly", "remaining_percent": 100 - used, "used_percent": used, "reset_time": r["reset_time"]}}, nil
}

// Never expose grpc-message, which can echo authentication data.
func grokStatus(s string) error {
	code, err := strconv.ParseUint(strings.TrimSpace(s), 10, 16)
	if err != nil {
		return fail("grok_invalid_grpc_status", false)
	}
	switch code {
	case 0:
		return nil
	case 7, 16:
		return fail("grok_session_expired", true)
	case 9:
		return fail("grok_missing_supergrok_pool", false)
	default:
		return fail("grok_grpc_"+strconv.FormatUint(code, 10), false)
	}
}

func grokFrame(b []byte) ([]byte, error) {
	var msg []byte
	for len(b) > 0 {
		if len(b) < 5 {
			return nil, fail("grok_truncated_frame", false)
		}
		flag, size := b[0], int(binary.BigEndian.Uint32(b[1:5]))
		b = b[5:]
		if size < 0 || size > len(b) {
			return nil, fail("grok_truncated_frame", false)
		}
		data := b[:size]
		b = b[size:]
		if flag&0x80 != 0 {
			for line := range bytes.SplitSeq(data, []byte{'\n'}) {
				key, v, found := bytes.Cut(line, []byte{':'})
				if found && bytes.EqualFold(key, []byte("grpc-status")) {
					if err := grokStatus(string(v)); err != nil {
						return nil, err
					}
				}
			}
		} else if flag != 0 {
			return nil, fail("grok_unsupported_compression", false)
		} else if msg == nil {
			msg = data
		}
	}
	if msg == nil {
		return nil, fail("grok_missing_frame", false)
	}
	return msg, nil
}

var grokProducts = map[uint64][2]string{
	1: {"api", "API"}, 2: {"build", "Build"}, 3: {"plugins", "Plugins"}, 4: {"chat", "Chat"},
	5: {"imagine", "Imagine"}, 6: {"voice", "Voice"}, 7: {"app_builder", "App Builder"},
	8: {"tasks", "Tasks"}, 9: {"grok_bot", "Grok Bot"},
}

// Only the small GetGrokCreditsConfigResponse subset is needed. Decode the
// last scalar value for each field and preserve all repeated product usages.
type grokField struct {
	integer uint64
	raw     []byte
}
type grokFields map[uint64][]grokField

func (f grokFields) last(key uint64) grokField {
	if v := f[key]; len(v) > 0 {
		return v[len(v)-1]
	}
	return grokField{}
}

func (f grokFields) percent(key uint64) float64 {
	r := f.last(key).raw
	if len(r) != 4 {
		return 0
	}
	value := float64(math.Float32frombits(binary.LittleEndian.Uint32(r)))
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return max(0, value)
}

func grokDecode(b []byte) (grokFields, error) {
	out := grokFields{}
	bad := fail("grok_invalid_protobuf", false)
	for n := 0; len(b) > 0; n++ {
		k, w := binary.Uvarint(b)
		if w <= 0 || k>>3 == 0 || k>>3 >= (1<<29) || n >= 4096 {
			return nil, bad
		}
		b = b[w:]
		var f grokField
		var size uint64
		switch k & 7 {
		case 0:
			f.integer, w = binary.Uvarint(b)
			if w <= 0 {
				return nil, bad
			}
			b = b[w:]
		case 1:
			size = 8
		case 2:
			size, w = binary.Uvarint(b)
			if w <= 0 {
				return nil, bad
			}
			b = b[w:]
		case 5:
			size = 4
		default:
			return nil, bad
		}
		if size > uint64(len(b)) {
			return nil, bad
		}
		f.raw, b = b[:size], b[size:]
		out[k>>3] = append(out[k>>3], f)
	}
	return out, nil
}

// Cent and Timestamp messages both carry an int64 in field one.
func (f grokFields) positiveInt(key uint64) (int64, error) {
	fields, err := grokDecode(f.last(key).raw)
	return max(0, int64(fields.last(1).integer)), err
}

func (f grokFields) timestamp(key uint64) (any, error) {
	n, err := f.positiveInt(key)
	if err != nil || n == 0 {
		return nil, err
	}
	if n > 253402300799 {
		return nil, fail("grok_timestamp_range", false)
	}
	return time.Unix(n, 0).UTC().Format(time.RFC3339), nil
}

func normalizeGrok(msg []byte) (Data, error) {
	outer, err := grokDecode(msg)
	if err != nil {
		return nil, err
	}
	config, err := grokDecode(outer.last(1).raw)
	if err != nil {
		return nil, err
	}
	if config.last(11).integer == 0 {
		return nil, fail("grok_not_unified", false)
	}
	used := min(100, config.percent(1))
	display := int(math.Ceil(used))
	period, err := grokDecode(config.last(8).raw)
	if err != nil {
		return nil, err
	}
	window, label := "unspecified", "Usage"
	switch period.last(1).integer {
	case 1:
		window = "monthly"
	case 2:
		window, label = "weekly", "Weekly"
	}
	start, err := period.timestamp(2)
	if err != nil {
		return nil, err
	}
	reset, err := period.timestamp(3)
	if err != nil {
		return nil, err
	}
	end, err := config.timestamp(5)
	if err != nil {
		return nil, err
	}
	if reset == nil {
		reset = end
	}
	prepaid, err := config.positiveInt(12)
	if err != nil {
		return nil, err
	}
	capCents, err := config.positiveInt(2)
	if err != nil {
		return nil, err
	}
	onDemand, err := config.positiveInt(3)
	if err != nil {
		return nil, err
	}
	products := []Data{}
	for _, raw := range config[7] {
		item, err := grokDecode(raw.raw)
		if err != nil {
			return nil, err
		}
		id := item.last(1).integer
		p, ok := grokProducts[id]
		if !ok {
			p = [2]string{"product_" + strconv.FormatUint(id, 10), "Other"}
		}
		products = append(products, Data{"product": p[0], "display_name": p[1], "used_percent": decimalRound(item.percent(2), 2)})
	}
	sort.SliceStable(products, func(i, j int) bool { return num(products[i]["used_percent"]) > num(products[j]["used_percent"]) })
	primary := Data{"bucket_id": "supergrok_pool", "display_name": label, "window": window,
		"used_percent": display, "remaining_percent": 100 - display, "reset_time": reset}
	return Data{
		"source": "grok.com GrokBuildBilling/GetGrokCreditsConfig", "period_type": window,
		"period_start": start, "reset_time": reset, "billing_period_end": end,
		"primary": primary, "buckets": []Data{primary}, "products": products,
		"prepaid_balance_cents": prepaid, "on_demand_cap_cents": capCents, "on_demand_used_cents": onDemand,
		"summary": Data{"used_percent": display, "used_percent_exact": decimalRound(used, 2), "remaining_percent": 100 - display,
			"reset_time": reset, "window": window, "prepaid_balance_usd": float64(prepaid) / 100,
			"on_demand_enabled": capCents > 0, "product_count": len(products)},
	}, nil
}
