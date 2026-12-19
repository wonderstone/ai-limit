package store

import (
	"bufio"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

// Decode only usage fields. Never retain session text or echo a malformed line.
type event struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Payload   struct {
		Type   string       `json:"type"`
		Limits model.Object `json:"rate_limits"`
	} `json:"payload"`
	Message struct {
		Model string `json:"model"`
		Usage struct {
			Input  int64 `json:"input_tokens"`
			Output int64 `json:"output_tokens"`
			Create int64 `json:"cache_creation_input_tokens"`
			Read   int64 `json:"cache_read_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

func scan(ctx context.Context, dir string, since time.Time, visit func(time.Time, event)) error {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.ModTime().Before(since) {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		s := bufio.NewReaderSize(f, 64<<10)
		var buf []byte
		for ctx.Err() == nil {
			part, err := s.ReadSlice('\n')
			if len(buf) <= 8<<20 {
				buf = append(buf, part...)
			}
			if err == bufio.ErrBufferFull {
				continue
			}
			var rec event
			if len(buf) <= 8<<20 && json.Unmarshal(buf, &rec) == nil {
				ts := model.Time(rec.Timestamp)
				if !ts.IsZero() && !ts.Before(since) {
					visit(ts, rec)
				}
			}
			if err != nil {
				break
			}
			buf = buf[:0]
		}
		return ctx.Err()
	})
	return ctx.Err()
}
func LatestCodex(ctx context.Context, home string) (time.Time, model.Object, error) {
	var ts time.Time
	var d model.Object
	err := scan(ctx, filepath.Join(home, ".codex", "sessions"), time.Time{}, func(t time.Time, r event) {
		if r.Type == "event_msg" && r.Payload.Type == "token_count" && len(r.Payload.Limits) > 0 && t.After(ts) {
			ts = t
			d = r.Payload.Limits
		}
	})
	return ts, d, err
}
func ClaudeUsage(ctx context.Context, home string, since time.Time) (map[string]*model.Tokens, error) {
	totals := map[string]*model.Tokens{}
	err := scan(ctx, filepath.Join(home, ".claude", "projects"), since, func(t time.Time, r event) {
		if r.Type != "assistant" {
			return
		}
		name := r.Message.Model
		if name == "" {
			name = "unknown"
		}
		v := totals[name]
		if v == nil {
			v = &model.Tokens{Days: map[string]bool{}}
			totals[name] = v
		}
		u := r.Message.Usage
		v.Input += u.Input
		v.Output += u.Output
		v.CacheCreate += u.Create
		v.CacheRead += u.Read
		v.Calls++
		v.Days[t.Local().Format(time.DateOnly)] = true
	})
	return totals, err
}
