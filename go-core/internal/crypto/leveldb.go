// Adapted from ccl_leveldb.py, CCL Forensics. See LICENSE.ccl.
package crypto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
)

var ErrLevelDB = errors.New("invalid or oversized leveldb data")
var le = binary.LittleEndian

type State byte

const (
	Deleted State = iota
	Live
	Unknown
)

type Record struct {
	Key, Value []byte // User key without the internal sequence/type suffix.
	Sequence   uint64
	State      State
	Offset     int64
	Compressed bool
}
type Visit func(Record) error
type Damage struct {
	Offset, Length int64
	Reason         string
}
type cursor []byte

func (b *cursor) uint() (uint64, error) {
	n, k := binary.Uvarint(*b)
	if k <= 0 {
		return 0, ErrLevelDB
	}
	*b = (*b)[k:]
	return n, nil
}

func (b *cursor) take(n uint64) ([]byte, error) {
	if n > uint64(len(*b)) {
		return nil, ErrLevelDB
	}
	v := (*b)[:n:n]
	*b = (*b)[n:]
	return v, nil
}

func (b *cursor) blob() ([]byte, error) {
	n, e := b.uint()
	if e != nil {
		return nil, e
	}
	return b.take(n)
}

type blockHandle struct{ offset, length uint64 }

func (b *cursor) handle() (blockHandle, error) {
	off, e := b.uint()
	if e != nil {
		return blockHandle{}, e
	}
	n, e := b.uint()
	return blockHandle{off, n}, e
}

func (h blockHandle) read(r io.ReaderAt, size uint64) ([]byte, bool, error) {
	if h.length > MaxBlockSize || h.offset > size || h.length+5 > size-h.offset {
		return nil, false, ErrLevelDB
	}
	raw := make([]byte, h.length+5)
	if _, e := r.ReadAt(raw, int64(h.offset)); e != nil {
		return nil, false, ErrLevelDB
	}
	switch raw[h.length] {
	case 0:
		return raw[:h.length], false, nil
	case 1:
		b, e := SnappyBlock(raw[:h.length])
		return b, true, e
	}
	return nil, false, ErrLevelDB
}

func entries(ctx context.Context, b []byte, fn func([]byte, []byte, int64) error) error {
	if len(b) < 8 {
		return ErrLevelDB
	}
	count := le.Uint32(b[len(b)-4:])
	if count == 0 || count > uint32((len(b)-4)/4) {
		return ErrLevelDB
	}
	end := len(b) - 4*(1+int(count))
	start := le.Uint32(b[end:])
	if start > uint32(end) {
		return ErrLevelDB
	}
	rest := cursor(b[start:end])
	var key []byte
	// Bound reconstruction even when many tiny entries share one large prefix.
	budget := 64 << 20
	for len(rest) > 0 {
		if e := ctx.Err(); e != nil {
			return e
		}
		offset := end - len(rest)
		shared, e := rest.uint()
		if e != nil || shared > uint64(len(key)) {
			return ErrLevelDB
		}
		n, e := rest.uint()
		if e != nil {
			return e
		}
		m, e := rest.uint()
		if e != nil {
			return e
		}
		suffix, e := rest.take(n)
		if e != nil {
			return e
		}
		value, e := rest.take(m)
		if e != nil {
			return e
		}
		budget -= int(shared + n)
		if budget < 0 {
			return ErrLevelDB
		}
		key = append(key[:shared:shared], suffix...)
		if e := fn(key, value, int64(offset)); e != nil {
			return e
		}
	}
	return nil
}

// ReadTable reads .ldb/.sst tables. A nil targets slice scans every key.
// With bytewise ordering, separator equality must include both adjacent blocks.
func ReadTable(ctx context.Context, r io.ReaderAt, size int64, targets [][]byte, visit Visit) error {
	if size < 48 {
		return ErrLevelDB
	}
	var footer [48]byte
	if _, e := r.ReadAt(footer[:], size-48); e != nil || le.Uint64(footer[40:]) != 0xdb4775248b80fb57 {
		return ErrLevelDB
	}
	f := cursor(footer[:40])
	if _, e := f.handle(); e != nil {
		return e
	}
	index, e := f.handle()
	if e != nil {
		return e
	}
	data, _, e := index.read(r, uint64(size-48))
	if e != nil {
		return e
	}
	keys := slices.Clone(targets)
	slices.SortFunc(keys, bytes.Compare)
	var previous []byte
	var lastEnd uint64
	return entries(ctx, data, func(sep, val []byte, _ int64) error {
		c := cursor(val)
		h, e := c.handle()
		if e != nil || h.offset < lastEnd || h.offset > index.offset || h.length > MaxBlockSize || h.length+5 > index.offset-h.offset {
			return ErrLevelDB
		}
		lastEnd = h.offset + h.length + 5
		if targets != nil {
			var upper []byte
			if len(sep) >= 8 {
				upper = sep[:len(sep)-8]
			}
			i, _ := slices.BinarySearchFunc(keys, previous, bytes.Compare)
			previous = upper
			if i == len(keys) || upper != nil && bytes.Compare(keys[i], upper) > 0 {
				return nil
			}
		}
		block, compressed, e := h.read(r, index.offset)
		if e != nil {
			return e
		}
		return entries(ctx, block, func(k, v []byte, pos int64) error {
			if len(k) < 8 {
				return ErrLevelDB
			}
			user := k[: len(k)-8 : len(k)-8]
			if targets != nil {
				if _, ok := slices.BinarySearchFunc(keys, user, bytes.Compare); !ok {
					return nil
				}
			}
			tag := le.Uint64(k[len(k)-8:])
			state := Live
			if len(user) == 0 {
				state = Unknown
			} else if byte(tag) == 0 {
				state = Deleted
			}
			if compressed {
				pos = 0
			}
			return visit(Record{Key: user, Value: v, State: state, Sequence: tag >> 8, Offset: int64(h.offset) + pos, Compressed: compressed})
		})
	})
}

// ReadFile dispatches on a single data file. Log damage is reported separately
// so callers can distinguish recoverable scans from complete snapshots.
func ReadFile(ctx context.Context, path string, targets [][]byte, visit Visit) ([]Damage, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, errors.New("leveldb file unavailable")
	}
	defer f.Close()
	stat, e := f.Stat()
	if e != nil || !stat.Mode().IsRegular() {
		return nil, ErrLevelDB
	}
	switch filepath.Ext(path) {
	case ".ldb", ".sst":
		return nil, ReadTable(ctx, f, stat.Size(), targets, visit)
	case ".log":
		return ReadLog(ctx, f, func(rec Record) error {
			if targets != nil && !slices.ContainsFunc(targets, func(k []byte) bool { return bytes.Equal(k, rec.Key) }) {
				return nil
			}
			return visit(rec)
		})
	}
	return nil, ErrLevelDB
}

func readBatches(ctx context.Context, r io.Reader, damage *[]Damage, fn func(int64, []byte) error) error {
	const blockSize = 32768
	var base, start int64
	var pending []byte
	active := false
	skip := func(pos, size int64, reason string) { *damage = append(*damage, Damage{pos, size, reason}) }
	abandon := func(end int64) {
		if active {
			skip(start, end-start, "incomplete fragmented record")
			active = false
			pending = nil
		}
	}
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		block := make([]byte, blockSize)
		n, e := io.ReadFull(r, block)
		if e != nil && e != io.EOF && e != io.ErrUnexpectedEOF {
			return ErrLevelDB
		}
		block = block[:n]
		for i := 0; i+7 <= n; {
			if len(*damage) > 65536 {
				return ErrLevelDB
			}
			pos := base + int64(i)
			length := int(le.Uint16(block[i+4:]))
			kind := block[i+6]
			if i+7+length > n {
				abandon(pos)
				skip(pos, int64(n-i), "truncated physical record")
				break
			}
			if kind == 0 && length == 0 {
				abandon(pos)
				if len(bytes.Trim(block[i:], "\x00")) > 0 {
					skip(pos, int64(n-i), "data after zero padding")
				}
				break
			}
			data := block[i+7 : i+7+length : i+7+length]
			i += 7 + length
			switch kind {
			case 1:
				abandon(pos)
				if err := fn(pos+7, data); err != nil {
					return err
				}
			case 2:
				abandon(pos)
				active = true
				start = pos
				pending = bytes.Clone(data)
			case 3, 4:
				if !active {
					skip(pos, int64(7+length), "orphan fragment")
					continue
				}
				if len(pending)+length > MaxBlockSize {
					return ErrLevelDB
				}
				pending = append(pending, data...)
				if kind == 4 {
					active = false
					if err := fn(start+7, pending); err != nil {
						return err
					}
					pending = nil
				}
			default:
				abandon(pos)
				skip(pos, int64(7+length), "unknown fragment")
			}
		}
		base += int64(n)
		if n < blockSize {
			abandon(base)
			return nil
		}
	}
}

// ReadLog retains valid batch prefixes and resumes at the next physical block
// after damage. A missing final fragment never becomes a committed record.
func ReadLog(ctx context.Context, r io.Reader, visit Visit) ([]Damage, error) {
	var damage []Damage
	e := readBatches(ctx, r, &damage, func(offset int64, b []byte) error {
		if len(b) < 12 {
			damage = append(damage, Damage{offset, int64(len(b)), "short batch header"})
			return nil
		}
		seq, count := le.Uint64(b), le.Uint32(b[8:])
		rest := cursor(b[12:])
		for i := uint32(0); i < count; i++ {
			if e := ctx.Err(); e != nil {
				return e
			}
			pos := offset + int64(len(b)-len(rest))
			left := int64(len(rest))
			tag, e := rest.take(1)
			var key, value []byte
			if e == nil && tag[0] <= 1 {
				key, e = rest.blob()
				if e == nil && tag[0] == 1 {
					value, e = rest.blob()
				}
			} else {
				e = ErrLevelDB
			}
			if e != nil || seq > math.MaxUint64-uint64(i) {
				damage = append(damage, Damage{pos, left, "invalid batch entry"})
				break
			}
			if e := visit(Record{Key: key, Value: value, State: State(tag[0]), Offset: pos, Sequence: seq + uint64(i)}); e != nil {
				return e
			}
		}
		return nil
	})
	return damage, e
}
