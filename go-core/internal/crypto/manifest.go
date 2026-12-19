package crypto

import (
	"context"
	"io"
)

// VersionEdit describes one manifest batch. Zero log numbers are meaningful.
type VersionEdit struct {
	Comparator                                     string
	LogNumber, PreviousLog, NextFile, LastSequence *uint64
	Pointers                                       []CompactionPointer
	Deleted, Added                                 []Table
}
type CompactionPointer struct {
	Level uint64
	Key   []byte
}
type Table struct {
	Level, Number, Size uint64
	Smallest, Largest   []byte
}

func parseEdit(b cursor) (VersionEdit, error) {
	var v VersionEdit
	for len(b) > 0 {
		tag, e := b.uint()
		if e != nil {
			return v, e
		}
		switch tag {
		case 1:
			raw, e := b.blob()
			if e != nil {
				return v, e
			}
			v.Comparator = string(raw)
		case 2, 3, 4, 9:
			n, e := b.uint()
			if e != nil {
				return v, e
			}
			switch tag {
			case 2:
				v.LogNumber = &n
			case 3:
				v.NextFile = &n
			case 4:
				v.LastSequence = &n
			case 9:
				v.PreviousLog = &n
			}
		case 5:
			level, e := b.uint()
			if e != nil {
				return v, e
			}
			key, e := b.blob()
			if e != nil {
				return v, e
			}
			v.Pointers = append(v.Pointers, CompactionPointer{level, key})
		case 6, 7:
			var t Table
			if t.Level, e = b.uint(); e != nil {
				return v, e
			}
			if t.Number, e = b.uint(); e != nil {
				return v, e
			}
			if tag == 6 {
				v.Deleted = append(v.Deleted, t)
				continue
			}
			if t.Size, e = b.uint(); e != nil {
				return v, e
			}
			if t.Smallest, e = b.blob(); e != nil {
				return v, e
			}
			if t.Largest, e = b.blob(); e != nil {
				return v, e
			}
			v.Added = append(v.Added, t)
		default:
			return v, ErrLevelDB
		}
		if len(v.Deleted)+len(v.Added)+len(v.Pointers) > 100000 {
			return v, ErrLevelDB
		}
	}
	return v, nil
}

func ReadManifest(ctx context.Context, r io.Reader, visit func(VersionEdit) error) ([]Damage, error) {
	var damage []Damage
	count := 0
	limited := &io.LimitedReader{R: r, N: (8 << 20) + 1}
	err := readBatches(ctx, limited, &damage, func(_ int64, b []byte) error {
		count++
		if count > 100000 {
			return ErrLevelDB
		}
		v, e := parseEdit(b)
		if e != nil {
			return e
		}
		return visit(v)
	})
	if limited.N == 0 {
		return damage, ErrLevelDB
	}
	return damage, err
}
