package providers

import (
	"bufio"
	"context"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	agyANSI         = regexp.MustCompile(`(?:\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]|\x1b\[[0-?]*[ -/]*[@-~])`)
	agyDisabled     = regexp.MustCompile(`(?i)Disabled:\s+You have hit your weekly limit,\s+the 5-hour limit does not currently apply`)
	agyPct          = regexp.MustCompile(`(\d+(?:\.\d+)?)%`)
	agyRefresh      = regexp.MustCompile(`Refreshes in\s+((?:\d+\s*[dhms]\s*)+)`)
	agyDurationPart = regexp.MustCompile(`(\d+)\s*([dhms])`)
	agyYear         = regexp.MustCompile(`cli-(\d{4})\d{4}_`)
	agyEvent        = regexp.MustCompile(`(?:^|\s)[A-Z](\d{4} \d{2}:\d{2}:\d{2}\.\d{1,6})`)
	agyModel        = regexp.MustCompile(`Propagating selected model override to backend: label="([^"]+)"`)
	// A generic RESOURCE_EXHAUSTED can come from user-status cache refreshes.
	agyQuota = regexp.MustCompile(`RESOURCE_EXHAUSTED \(code 429\): Individual quota reached\..*?Resets in ((?:\d+h)?(?:\d+m)?(?:\d+s)?)`)
)

func cleanAgy(s string) string {
	return strings.Map(func(ch rune) rune {
		if ch == '\r' {
			return '\n'
		}
		if ch < ' ' && ch != '\n' && ch != '\t' {
			return -1
		}
		return ch
	}, agyANSI.ReplaceAllString(s, ""))
}

func agyDuration(s string) time.Duration {
	units := map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second}
	var d time.Duration
	for _, match := range agyDurationPart.FindAllStringSubmatch(s, -1) {
		n, err := strconv.ParseInt(match[1], 10, 64)
		unit := units[match[2]]
		if err != nil || n > int64((math.MaxInt64-d)/unit) {
			return 0
		}
		d += time.Duration(n) * unit
	}
	return d
}

// ParseAntigravityUsage handles full or partial TUI redraws. The live collector
// requires both groups and all four windows before using or caching a screen.
func ParseAntigravityUsage(text string, now time.Time) (Data, error) {
	return parseAgyScreen(cleanAgy(text), now)
}

func parseAgyScreen(clean string, now time.Time) (Data, error) {
	if !strings.Contains(strings.ToUpper(clean), "MODELS & QUOTA") {
		return nil, fail("agy_quota_missing", false)
	}
	groups := []any{}
	for i, group := range agyGroups {
		marker := regexp.MustCompile("(?i)" + regexp.QuoteMeta(group.name)).FindStringIndex(clean)
		if marker == nil {
			continue
		}
		section := clean[marker[0]:]
		if i+1 < len(agyGroups) {
			if next := regexp.MustCompile("(?i)" + regexp.QuoteMeta(agyGroups[i+1].name)).FindStringIndex(section); next != nil {
				section = section[:next[0]]
			}
		}
		var description any
		for line := range strings.SplitSeq(section, "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, "Models within this group:") {
				description = line
				break
			}
		}
		disabled := agyDisabled.FindStringIndex(section)
		buckets := []any{}
		for j, w := range agyWindows {
			start := strings.LastIndex(section, w.name)
			off := w.window == "5h" && disabled != nil
			if off {
				start = disabled[0]
			}
			if start < 0 {
				continue
			}
			body := section[start:]
			if next := strings.Index(body, agyWindows[1-j].name); next >= 0 {
				body = body[:next]
			}
			if w.window == "weekly" && disabled != nil && disabled[0] > start {
				body = body[:min(len(body), disabled[0]-start)]
			}
			var fraction, reset any
			if !off {
				if m := agyPct.FindStringSubmatch(body); m != nil {
					if v, err := strconv.ParseFloat(m[1], 64); err == nil {
						fraction = math.RoundToEven(v) / 100
					}
				}
				if m := agyRefresh.FindStringSubmatch(body); m != nil {
					if d := agyDuration(m[1]); d > 0 {
						reset = iso(now.Add(d))
					}
				}
			}
			buckets = append(buckets, Data{"bucketId": agyBucketID(group.name, w.window), "displayName": w.name, "description": strings.Join(strings.Fields(body), " "),
				"window": w.window, "remainingFraction": fraction, "resetTime": reset, "disabled": off})
		}
		groups = append(groups, Data{"displayName": group.name, "description": description, "buckets": buckets})
	}
	if len(groups) == 0 {
		return nil, fail("agy_groups_missing", false)
	}
	return normalizeAgy(Data{"groups": groups, "description": "Parsed from Antigravity CLI /usage."}, "agy /usage fallback"), nil
}

func agyComplete(data Data) bool {
	groups := arr(data["quota_groups"])
	if len(groups) != 2 {
		return false
	}
	for _, g := range groups {
		seen := map[string]bool{}
		for _, row := range arr(obj(g)["buckets"]) {
			b := obj(row)
			if b["remaining_percent"] == nil && b["disabled"] != true {
				return false
			}
			seen[str(b["window"])] = true
		}
		if len(seen) != 2 || !seen["weekly"] || !seen["5h"] {
			return false
		}
	}
	return true
}

func latestAgyLimit(ctx context.Context, dir string, now time.Time) Data {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	logs := []os.FileInfo{}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil
		}
		if !strings.HasPrefix(entry.Name(), "cli-") || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && now.Sub(info.ModTime()) <= 36*time.Hour {
			logs = append(logs, info)
		}
	}
	slices.SortFunc(logs, func(a, b os.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	var latest Data
	var newest time.Time
	for _, file := range logs[:min(60, len(logs))] {
		if ctx.Err() != nil {
			return nil
		}
		path := filepath.Join(dir, file.Name())
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		year := now.Format("2006")
		if m := agyYear.FindStringSubmatch(file.Name()); m != nil {
			year = m[1]
		}
		var model any
		// The most recent lines contain the latest event. Bound per-log IO.
		if file.Size() > googleMaxBytes {
			_, _ = f.Seek(-googleMaxBytes, io.SeekEnd)
		}
		sc := bufio.NewScanner(io.LimitReader(f, googleMaxBytes))
		sc.Buffer(nil, googleMaxBytes)
		for sc.Scan() && ctx.Err() == nil {
			line := sc.Text()
			if m := agyModel.FindStringSubmatch(line); m != nil {
				model = m[1]
			}
			quota := agyQuota.FindStringSubmatch(line)
			if quota == nil || quota[1] == "" {
				continue
			}
			stamp := agyEvent.FindStringSubmatch(line)
			if stamp == nil {
				continue
			}
			event, err := time.ParseInLocation("20060102 15:04:05.999999", year+stamp[1], now.Location())
			reset := event.Add(agyDuration(quota[1]))
			if err != nil || !event.After(newest) || !reset.After(now) {
				continue
			}
			newest = event
			latest = Data{"limited": true, "source": "antigravity-cli-log", "model_label": model, "reset_in": quota[1],
				"reset_time": iso(reset), "event_time": iso(event), "log_path": path}
		}
		f.Close()
	}
	return latest
}
