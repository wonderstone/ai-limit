package crypto

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	ErrChanged   = errors.New("leveldb changed during read")
	manifestName = regexp.MustCompile(`^MANIFEST-[0-9]{6,}$`)
	logName      = regexp.MustCompile(`^[0-9]{6,}\.log$`)
)

// ReadSnapshot reads the latest live value for each requested user key from
// a small LevelDB directory. Compacted tables and superseded logs are ignored.
// Unlike ReadLog, this rejects partial results. CURRENT, the manifest and
// live data files must be stable for the entire read.
func ReadSnapshot(ctx context.Context, dir string, targets [][]byte) (map[string][]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return map[string][]byte{}, nil
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() {
		return nil, ErrLevelDB
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, ErrLevelDB
	}
	defer root.Close()
	stamps := map[string]os.FileInfo{}
	var size int64
	open := func(name string, limit int64) (*os.File, error) {
		st, e := root.Lstat(name)
		if e != nil || !st.Mode().IsRegular() {
			return nil, ErrChanged
		}
		size += st.Size()
		if st.Size() > limit || size > 64<<20 {
			return nil, ErrLevelDB
		}
		f, e := root.Open(name)
		if e != nil {
			return nil, ErrChanged
		}
		actual, e := f.Stat()
		if e != nil || !os.SameFile(st, actual) {
			f.Close()
			return nil, ErrChanged
		}
		stamps[name] = st
		return f, nil
	}
	current, e := open("CURRENT", 128)
	if e != nil {
		return nil, e
	}
	raw, e := io.ReadAll(io.LimitReader(current, 129))
	current.Close()
	name := strings.TrimSpace(string(raw))
	if e != nil || len(raw) > 128 || !manifestName.MatchString(name) {
		return nil, ErrLevelDB
	}
	manifest, e := open(name, 8<<20)
	if e != nil {
		return nil, e
	}
	tables := map[uint64]bool{}
	var logNumber *uint64
	var previous uint64
	damage, e := ReadManifest(ctx, manifest, func(v VersionEdit) error {
		if v.Comparator != "" && v.Comparator != "leveldb.BytewiseComparator" {
			return ErrLevelDB
		}
		for _, t := range v.Deleted {
			delete(tables, t.Number)
		}
		for _, t := range v.Added {
			tables[t.Number] = true
		}
		if len(tables) > 64 {
			return ErrLevelDB
		}
		if v.LogNumber != nil {
			logNumber = v.LogNumber
		}
		if v.PreviousLog != nil {
			previous = *v.PreviousLog
		}
		return nil
	})
	manifest.Close()
	if e != nil {
		return nil, e
	}
	if len(damage) > 0 || logNumber == nil {
		return nil, ErrLevelDB
	}
	folder, e := root.Open(".")
	if e != nil {
		return nil, ErrChanged
	}
	names, e := folder.Readdirnames(257)
	folder.Close()
	if e != nil && e != io.EOF || len(names) > 256 {
		return nil, ErrLevelDB
	}
	present := map[string]bool{}
	var files []string
	for _, name := range names {
		present[name] = true
		if !logName.MatchString(name) {
			continue
		}
		n, e := strconv.ParseUint(strings.TrimSuffix(name, ".log"), 10, 64)
		if e != nil {
			return nil, ErrLevelDB
		}
		if n >= *logNumber || n == previous {
			files = append(files, name)
		}
	}
	for n := range tables {
		prefix := fmt.Sprintf("%06d", n)
		a, b := prefix+".ldb", prefix+".sst"
		if present[a] == present[b] {
			return nil, ErrChanged
		}
		if present[a] {
			files = append(files, a)
		} else {
			files = append(files, b)
		}
	}
	if len(files) > 64 {
		return nil, ErrLevelDB
	}
	wanted := make(map[string]bool, len(targets))
	for _, k := range targets {
		wanted[string(k)] = true
	}
	values := map[string][]byte{}
	latest := map[string]uint64{}
	count := 0
	collect := func(r Record) error {
		count++
		if count > 250000 {
			return ErrLevelDB
		}
		if !wanted[string(r.Key)] {
			return nil
		}
		k := string(r.Key)
		if seq, ok := latest[k]; ok && seq >= r.Sequence {
			return nil
		}
		if len(r.Value) > 65536 {
			return ErrLevelDB
		}
		latest[k] = r.Sequence
		if r.State == Live {
			values[k] = bytes.Clone(r.Value)
		} else {
			delete(values, k)
		}
		return nil
	}
	for _, name := range files {
		f, e := open(name, 64<<20)
		if e != nil {
			return nil, e
		}
		if strings.HasSuffix(name, ".log") {
			damage, e = ReadLog(ctx, io.LimitReader(f, stamps[name].Size()), collect)
			if e == nil && len(damage) > 0 {
				e = ErrChanged
			}
		} else {
			e = ReadTable(ctx, f, stamps[name].Size(), targets, collect)
		}
		f.Close()
		if e != nil {
			return nil, e
		}
	}
	for name, before := range stamps {
		after, e := root.Lstat(name)
		if e != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			return nil, ErrChanged
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return values, nil
}
