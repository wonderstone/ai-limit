package store

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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
	type sessionFile struct {
		path     string
		modified time.Time
	}
	var files []sessionFile
	_ = filepath.WalkDir(filepath.Join(home, ".codex", "sessions"), func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && d.Type().IsRegular() && strings.HasSuffix(path, ".jsonl") {
			if info, err := d.Info(); err == nil {
				files = append(files, sessionFile{path, info.ModTime()})
			}
		}
		return nil
	})
	slices.SortStableFunc(files, func(a, b sessionFile) int { return b.modified.Compare(a.modified) })

	const tailLimit = 8<<20 + 1
	// Cap total IO even when recent sessions contain no quota events.
	remaining := 64 << 20
	var buf, lines []byte
	var latest time.Time
	var limits model.Object
	for _, file := range files {
		// An append-only session last written before this observation
		// cannot contain a newer quota event.
		if ctx.Err() != nil || remaining == 0 || file.modified.Before(latest) {
			break
		}
		buf, lines = codexTail(file.path, min(tailLimit, remaining), buf)
		remaining -= len(buf)
		for line := range bytes.SplitSeq(lines, []byte{'\n'}) {
			if ctx.Err() != nil {
				return latest, limits, ctx.Err()
			}
			// Most lines contain messages or tool output. Skip decoding
			// them. Also allow JSON with escaped field names or values.
			if !bytes.Contains(line, []byte(`"token_count"`)) && !bytes.Contains(line, []byte(`\u`)) {
				continue
			}
			var r event
			if json.Unmarshal(line, &r) == nil && r.Type == "event_msg" && r.Payload.Type == "token_count" && len(r.Payload.Limits) > 0 {
				if ts := model.Time(r.Timestamp); ts.After(latest) {
					latest, limits = ts, r.Payload.Limits
				}
			}
		}
	}
	return latest, limits, ctx.Err()
}

// codexTail returns the reused read buffer and the complete lines within it.
func codexTail(path string, limit int, buf []byte) ([]byte, []byte) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return buf[:0], nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return buf[:0], nil
	}
	size := min(info.Size(), int64(limit))
	if cap(buf) < int(size) {
		buf = make([]byte, size)
	}
	offset := info.Size() - size
	n, _ := f.ReadAt(buf[:size], offset)
	buf = buf[:n]
	if offset > 0 {
		_, lines, _ := bytes.Cut(buf, []byte{'\n'})
		return buf, lines
	}
	return buf, buf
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
