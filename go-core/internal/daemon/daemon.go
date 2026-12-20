// Package daemon owns a single refresh loop and threshold transitions.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

const Interval = 120 * time.Second

var ErrRunning = errors.New("another daemon instance is already running")

type Lock struct {
	file *os.File
	pid  string
}

func Acquire(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
		}
	}()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrRunning
		}
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, store.ErrInvalid
	}
	b, err := store.Read(path, 128)
	if err != nil {
		return nil, err
	}
	prior, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if prior > 0 && prior != os.Getpid() {
		if e := syscall.Kill(prior, 0); e == nil || errors.Is(e, syscall.EPERM) {
			return nil, ErrRunning
		}
	}
	pid := strconv.Itoa(os.Getpid()) + "\n"
	if err = f.Truncate(0); err != nil {
		return nil, err
	}
	if _, err = f.WriteString(pid); err != nil {
		return nil, err
	}
	ok = true
	return &Lock{file: f, pid: pid}, nil
}
func (l *Lock) Close() error {
	path := l.file.Name()
	original, e := l.file.Stat()
	current, err := os.Lstat(path)
	if e == nil && err == nil && os.SameFile(original, current) {
		if b, err := store.Read(path, 128); err == nil && string(b) == l.pid {
			_ = os.Remove(path)
		}
	}
	return l.file.Close()
}

type Source interface {
	Quota(context.Context, bool, bool) model.Quota
}
type Runner struct {
	Home     string
	Source   Source
	Notify   func(context.Context, string, string)
	Interval time.Duration
}

func Notify(ctx context.Context, title, body string) {
	if runtime.GOOS != "darwin" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	const script = `on run argv
 display notification (item 2 of argv) with title (item 1 of argv) sound name "default"
end run`
	_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, "--", title, body).Run()
}
func (r Runner) log(msg string) {
	line := fmt.Sprintf("[%s] %s\n", time.Now().Format(time.DateTime), msg)
	fmt.Print(line)
	f, err := os.OpenFile(filepath.Join(r.Home, ".ai-limit-daemon.log"), os.O_APPEND|os.O_WRONLY|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err == nil {
		defer f.Close()
		if st, e := f.Stat(); e == nil && st.Mode().IsRegular() {
			_, _ = f.WriteString(line)
		}
	}
}
func (r Runner) Run(ctx context.Context) error {
	lock, err := Acquire(filepath.Join(r.Home, ".ai-limit-daemon.pid"))
	if err != nil {
		return err
	}
	defer lock.Close()
	if r.Interval <= 0 {
		r.Interval = Interval
	}
	r.log("ai-limit daemon started")
	for ctx.Err() == nil {
		if err := r.Check(ctx); err != nil && ctx.Err() == nil {
			r.log("check failed")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(r.Interval):
		}
	}
	return nil
}

// primaryBalance prefers a positive CNY, then USD, then other balance. ok is false
// when no parseable amount was reported, so a missing list is never read as
// an explicit zero.
func primaryBalance(items any) (best any, ok bool) {
	rank := 100
	for _, v := range model.List(items) {
		m := model.Obj(v)
		n, valid := model.Amount(m["total_balance"])
		if !valid {
			continue
		}
		score := 9
		switch m["currency"] {
		case "CNY":
			score = 0
		case "USD":
			score = 1
		}
		if n <= 0 {
			score += 10
		}
		if score < rank {
			best = m["total_balance"]
			rank = score
		}
	}
	return best, rank < 100
}
func (r Runner) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	path := filepath.Join(r.Home, ".ai-limit-daemon-state.json")
	var prev model.DaemonState
	if store.ReadJSON(path, 64<<10, &prev) != nil {
		prev = model.DaemonState{}
	}
	q := r.Source.Quota(ctx, false, true)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	state := model.DaemonState{TS: time.Now().Format("2006-01-02T15:04:05.000000")}
	alert := func(title, body string) {
		if r.Notify != nil {
			r.Notify(ctx, title, body)
		}
	}
	var parts []string
	for _, name := range []string{"claude", "codex", "deepseek", "google"} {
		p := q.Providers[name]
		// A skipped tick keeps the last known value, so a one-tick flicker
		// cannot reset the threshold baseline and re-fire alerts on recovery.
		keep := func() { carry(&state, prev, name) }
		if p == nil || p["stale"] == true || p["cache_stale"] == true || model.Truth(p["error"]) {
			keep()
			continue
		}
		if name == "deepseek" {
			// DeepSeek reports is_available=false exactly when the balance is
			// exhausted, so availability cannot gate this check. Only an
			// explicitly reported amount may replace the baseline; a missing
			// or unparseable balance list keeps the previous reading.
			best, reported := primaryBalance(p["balances"])
			if !reported {
				keep()
				continue
			}
			state.DeepSeek = best
			balance, _ := model.Amount(best)
			old, has := model.Amount(prev.DeepSeek)
			if balance <= 0 && (!has || old > 0) {
				alert("DeepSeek 余额不足", "余额已用尽，请充值")
				r.log("CRITICAL: DeepSeek balance = 0")
			}
			parts = append(parts, fmt.Sprintf("DS=%g", balance))
			continue
		}
		if p["available"] != true {
			keep()
			continue
		}
		label, window, unit := "Claude", "5h", "5 小时内"
		field, old := &state.Claude, prev.Claude
		value := p["5h_left"]
		metric := ""
		switch name {
		case "codex":
			if p["source"] != "web" {
				keep()
				continue
			}
			label = "CodeX"
			field, old = &state.Codex, prev.Codex
		case "google":
			label, window, unit = "Google", "daily", "日额度"
			value, metric = googleRemaining(p)
			field, old = &state.Google, googleBaseline(prev, metric)
		}
		n, ok := model.Number(value)
		if !ok {
			keep()
			continue
		}
		if name == "google" {
			state.GoogleMetric = metric
		} else {
			n = math.RoundToEven(n)
		}
		*field = &n
		parts = append(parts, fmt.Sprintf("%s=%g%%", label, n))
		if n <= 10 && (old == nil || *old > 10) {
			alert("⚠️ "+label+" 额度严重不足", fmt.Sprintf("%s仅剩 %g%%，请留意用量", unit, n))
			r.log(fmt.Sprintf("CRITICAL: %s %s remaining = %g%%", label, window, n))
		} else if n <= 20 && (old == nil || *old > 20) {
			alert(label+" 额度偏低", fmt.Sprintf("%s剩余 %g%%", unit, n))
			r.log(fmt.Sprintf("WARN: %s %s remaining = %g%%", label, window, n))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "no data")
	}
	r.log(strings.Join(parts, " | "))
	return store.WriteJSON(path, state)
}

// carry copies the previous reading of a skipped provider into state.
func carry(state *model.DaemonState, prev model.DaemonState, name string) {
	switch name {
	case "claude":
		state.Claude = prev.Claude
	case "codex":
		state.Codex = prev.Codex
	case "deepseek":
		state.DeepSeek = prev.DeepSeek
	case "google":
		state.Google = prev.Google
		state.GoogleMetric = prev.GoogleMetric
	}
}

const (
	googleGeminiMetric  = "gemini_models"
	googleSummaryMetric = "summary"
)

// googleBaseline returns the previous Google reading only when it measured the
// same metric. A legacy state without a metric is treated as a summary
// reading, so it may still seed a summary reading but never a Gemini Models reading:
// a 0 from the exhausted Claude and GPT group must not hide a Gemini alert.
func googleBaseline(prev model.DaemonState, metric string) *float64 {
	if prev.GoogleMetric == metric || prev.GoogleMetric == "" && metric == googleSummaryMetric {
		return prev.Google
	}
	return nil
}

const geminiGroup = "Gemini Models"

// googleRemaining prefers the Antigravity "Gemini Models" group, so an
// exhausted "Claude and GPT models" group waiting for reset does not raise a
// Google alert while Gemini still has quota. It takes the lowest enabled
// remaining_percent in that group and falls back to the overall summary only
// when the payload has no Gemini Models group or buckets at all. metric names
// which of the two sources produced the value.
func googleRemaining(p model.Object) (value any, metric string) {
	var buckets []any
	found := false
	for _, v := range model.List(p["groups"]) {
		g := model.Obj(v)
		if strings.TrimSpace(model.Text(g["display_name"])) == geminiGroup {
			found = true
			buckets = append(buckets, model.List(g["buckets"])...)
		}
	}
	if !found {
		for _, v := range model.List(p["buckets"]) {
			if b := model.Obj(v); strings.TrimSpace(model.Text(b["group_display_name"])) == geminiGroup {
				found = true
				buckets = append(buckets, b)
			}
		}
	}
	if !found {
		return model.Obj(p["summary"])["remaining_percent"], googleSummaryMetric
	}
	var lowest any
	low := math.Inf(1)
	for _, v := range buckets {
		b := model.Obj(v)
		if b["disabled"] == true {
			continue
		}
		if n, ok := model.Number(b["remaining_percent"]); ok && n < low {
			low, lowest = n, n
		}
	}
	return lowest, googleGeminiMetric
}
