package crypto

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSnappyCopies(t *testing.T) {
	for _, tc := range []struct {
		in  []byte
		out string
	}{
		{[]byte{15, 12, 'a', 'b', 'c', 'd', 17, 4, 10, 12, 0}, "abcdabcdabcdabc"},
		{[]byte{10, 0, 'z', 21, 1}, "zzzzzzzzzz"},
		{[]byte{6, 4, 'a', 'b', 15, 2, 0, 0, 0}, "ababab"},
		{append([]byte{100, 240, 99}, bytes.Repeat([]byte("k"), 100)...), string(bytes.Repeat([]byte("k"), 100))},
		{[]byte{0}, ""},
	} {
		out, e := SnappyBlock(tc.in)
		if e != nil || string(out) != tc.out {
			t.Errorf("decode %q: %v", out, e)
		}
	}
}
func TestSnappyRejectsCorruption(t *testing.T) {
	for _, b := range [][]byte{nil, {128}, {4, 1, 1}, {3, 12, 1, 2, 3, 4}, {4, 12, 1}, {5, 12, 1, 2, 3, 4}, {8, 0, 1, 2}, {5, 0, 1, 1, 0}, {4, 255}, {7, 240}, {1, 252, 255, 255, 255, 255}, binary.AppendUvarint(nil, MaxBlockSize+1)} {
		if _, e := SnappyBlock(b); !errors.Is(e, ErrSnappy) {
			t.Errorf("accepted %v", b)
		}
	}
}
func TestSnappyFramed(t *testing.T) {
	for _, mozilla := range []bool{true, false} {
		plain := []byte("abc")
		in := []byte("\xff\x06\x00\x00sNaPpY\xfe\x01\x00\x00-")
		for _, kind := range []byte{0, 1} {
			raw := plain
			if kind == 0 {
				raw = append([]byte{3, 8}, plain...)
			}
			in = append(in, kind, byte(len(raw)+4), 0, 0)
			in = le.AppendUint32(in, maskedCRC(plain, mozilla))
			in = append(in, raw...)
		}
		var out bytes.Buffer
		if e := SnappyFramed(bytes.NewReader(in), &out, mozilla); e != nil || out.String() != "abcabc" {
			t.Fatal(e)
		}
		in[len(in)-1] ^= 1
		if e := SnappyFramed(bytes.NewReader(in), &out, mozilla); e == nil {
			t.Fatal("CRC ignored")
		}
	}
}
func internalKey(s string, seq uint64, live byte) []byte {
	return le.AppendUint64([]byte(s), seq<<8|uint64(live))
}
func entry(shared int, k, v []byte) []byte {
	b := binary.AppendUvarint(nil, uint64(shared))
	b = binary.AppendUvarint(b, uint64(len(k)))
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(append(b, k...), v...)
}
func restart(b []byte) []byte { return le.AppendUint32(le.AppendUint32(b, 0), 1) }
func tableData() []byte {
	var body, index []byte
	for i, block := range [][]byte{
		entry(0, internalKey("a", 1, 1), []byte("one")),
		append(entry(0, internalKey("k", 9, 0), nil), entry(1, internalKey("", 3, 1), []byte("old"))...),
		entry(0, internalKey("k", 2, 1), []byte("older")),
	} {
		block = restart(block)
		kind := byte(0)
		if i == 1 {
			kind = 1
			block = append([]byte{byte(len(block)), byte((len(block) - 1) << 2)}, block...)
		}
		handle := binary.AppendUvarint(nil, uint64(len(body)))
		handle = binary.AppendUvarint(handle, uint64(len(block)))
		index = append(index, entry(0, internalKey([]string{"a", "k", "z"}[i], 1, 1), handle)...)
		body = append(body, block...)
		body = append(body, kind, 0, 0, 0, 0)
	}
	index = restart(index)
	footer := binary.AppendUvarint([]byte{0, 0}, uint64(len(body)))
	footer = binary.AppendUvarint(footer, uint64(len(index)))
	body = append(body, index...)
	body = append(body, 0, 0, 0, 0, 0)
	footer = append(footer, make([]byte, 40-len(footer))...)
	return append(body, le.AppendUint64(footer, 0xdb4775248b80fb57)...)
}
func TestTableFilteredAndCompressed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000007.ldb")
	b := tableData()
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	var got []Record
	damage, e := ReadFile(t.Context(), path, [][]byte{[]byte("k")}, func(r Record) error { got = append(got, r); return nil })
	if e != nil || len(damage) > 0 || len(got) != 3 || got[0].Sequence != 9 || got[0].State != Deleted || !got[1].Compressed || got[1].Offset != got[0].Offset || string(got[1].Value) != "old" || got[2].Compressed || got[2].Sequence != 2 {
		t.Fatal(got, damage, e)
	}
	// A malformed noncandidate block must not be decompressed.
	b[0] = 99
	visit := func(Record) error { return nil }
	if e := ReadTable(t.Context(), bytes.NewReader(b), int64(len(b)), [][]byte{[]byte("k")}, visit); e != nil {
		t.Fatal(e)
	}
	if e := ReadTable(t.Context(), bytes.NewReader(b), int64(len(b)), nil, visit); e == nil {
		t.Fatal("expected bad shared length")
	}
}
func TestTableTruncation(t *testing.T) {
	b := tableData()
	for i := range b {
		if e := ReadTable(t.Context(), bytes.NewReader(b[:i]), int64(i), nil, func(Record) error { return nil }); e == nil {
			t.Fatal(i)
		}
	}
}
func fragment(kind byte, b []byte) []byte {
	return append(append(le.AppendUint16(make([]byte, 4), uint16(len(b))), kind), b...)
}
func batch() []byte {
	return append(le.AppendUint32(le.AppendUint64(nil, 10), 2), 1, 1, 'a', 1, 'b', 0, 1, 'a')
}
func TestLogDamageAndFragments(t *testing.T) {
	b := batch()
	block := fragment(1, b[:17])
	block = append(block, make([]byte, 32768-len(block))...)
	block[len(block)-1] = 123
	block = append(block, fragment(4, nil)...)
	block = append(block, fragment(2, b[:3])...)
	block = append(block, fragment(3, b[3:13])...)
	block = append(block, fragment(4, b[13:])...)
	block = append(block, fragment(2, nil)...)
	var seq []uint64
	damage, e := ReadLog(t.Context(), bytes.NewReader(block), func(rec Record) error {
		seq = append(seq, rec.Sequence)
		if rec.Sequence == 11 && rec.State != Deleted {
			t.Error(rec)
		}
		return nil
	})
	if e != nil || len(damage) != 4 || !reflect.DeepEqual(seq, []uint64{10, 10, 11}) {
		t.Fatal(seq, damage, e)
	}
}
func TestLogCrossBlock(t *testing.T) {
	value := bytes.Repeat([]byte("Z"), 33000)
	b := append(le.AppendUint32(le.AppendUint64(nil, 1), 1), 1, 1, 'a')
	b = append(binary.AppendUvarint(b, uint64(len(value))), value...)
	raw := append(fragment(2, b[:32761]), fragment(4, b[32761:])...)
	n := 0
	damage, e := ReadLog(t.Context(), bytes.NewReader(raw), func(r Record) error {
		n++
		if !bytes.Equal(r.Value, value) || r.Offset != 19 {
			t.Error("bad record")
		}
		return nil
	})
	if n != 1 || e != nil || len(damage) != 0 {
		t.Fatal(n, e, damage)
	}
}
func TestManifest(t *testing.T) {
	b := []byte{1, 1, 'x', 2, 11, 3, 13, 4, 42, 5, 1, 1, 'c', 6, 0, 4, 7, 2, 7, 10, 1, 'a', 1, 'z', 9, 0}
	var edit VersionEdit
	damage, e := ReadManifest(t.Context(), bytes.NewReader(fragment(1, b)), func(v VersionEdit) error { edit = v; return nil })
	if e != nil || len(damage) > 0 || edit.Comparator != "x" || *edit.LogNumber != 11 || *edit.PreviousLog != 0 || edit.Added[0].Number != 7 || edit.Deleted[0].Number != 4 || edit.Pointers[0].Level != 1 {
		t.Fatal(edit, damage, e)
	}
	if _, e := parseEdit([]byte{7, 1}); e == nil {
		t.Fatal("truncated edit")
	}
}
func TestCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, e := ReadLog(ctx, bytes.NewReader(nil), nil)
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestCookiePolicy(t *testing.T) {
	now := time.Unix(100, 0)
	p := CookiePolicy{Domains: []string{"example.org"}, Profiles: []string{"Default"}, Rules: map[string]CookieRule{"example.org": {[][]string{{"one", "two"}, {"three"}}, 2}}}
	jar := []*http.Cookie{{Name: "one", Value: "a", Domain: ".example.org"}, {Name: "three", Value: "b", Domain: "api.example.org"}, {Name: "one", Value: "x", Domain: "badexample.org"}, {Name: "old", Value: "c", Domain: "example.org", Expires: now.Add(-time.Second)}}
	got, e := p.Select("Chrome/Default", ".EXAMPLE.ORG", jar, now)
	if e != nil || len(got) != 2 {
		t.Fatal(e)
	}
	jar[1].Value = ""
	if _, e = p.Select("Default", "example.org", jar, now); e == nil || e.Error() != "jar_missing_auth_cookies" {
		t.Fatal(e)
	}
	jar[1].Value = "private\n"
	if _, e = p.Select("Default", "example.org", jar, now); e == nil || e.Error() != "cookie_field_has_control_char" {
		t.Fatal(e)
	}
	if _, e = p.Select("../Default", "example.org", jar, now); e == nil || e.Error() != "profile_not_allowlisted" {
		t.Fatal(e)
	}
}

func TestSnapshotSelectsOnlyLiveFiles(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, b []byte) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("CURRENT", []byte("MANIFEST-000002\n"))
	put("MANIFEST-000002", fragment(1, []byte{2, 10, 9, 8, 7, 0, 7, 100, 0, 0}))
	put("000007.sst", tableData())
	put("000006.ldb", []byte("obsolete"))
	put("000009.log", fragment(1, batch()))
	read := func() (map[string][]byte, error) {
		return ReadSnapshot(t.Context(), dir, [][]byte{[]byte("a"), []byte("k")})
	}
	got, e := read()
	if e != nil || len(got) != 1 || string(got["a"]) != "one" {
		t.Fatal(got, e)
	}
	put("000008.log", fragment(1, batch()))
	got, e = read()
	if e != nil || len(got) != 0 {
		t.Fatal(got, e)
	}
	put("000010.log", fragment(2, batch()))
	if got, e = read(); got != nil || !errors.Is(e, ErrChanged) {
		t.Fatal(got, e)
	}
	put("CURRENT", []byte("../MANIFEST-000002"))
	if _, e = read(); !errors.Is(e, ErrLevelDB) {
		t.Fatal(e)
	}
}

func TestCookiePolicyConfiguration(t *testing.T) {
	var p CookiePolicy
	if err := json.Unmarshal([]byte(`{"profiles":["Chrome Canary/Profile 3"],"domains":["EXAMPLE.ORG"],"domain_rules":{".Example.org":{"required_any":[["A","B"]]}}}`), &p); err != nil {
		t.Fatal(err)
	}
	jar := []*http.Cookie{{Domain: ".example.org", Name: "B", Value: "ok"}}
	if rows, err := p.Select("Chrome Canary/Profile 3", "example.org", jar, time.Now()); err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	for _, minValue := range []string{"null", "0", "false", "1.5", "-1"} {
		var rule CookieRule
		if err := json.Unmarshal([]byte(`{"min_cookies":`+minValue+`}`), &rule); err == nil {
			t.Error("accepted", minValue)
		}
	}
}
