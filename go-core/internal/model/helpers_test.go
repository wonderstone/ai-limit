package model

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
	"time"
)

func TestTruth(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want bool
	}{
		{nil, false}, {false, false}, {true, true},
		{"", false}, {"0", true},
		{Object{}, false}, {Object{"a": nil}, true},
		{[]any{}, false}, {[]any{nil}, true},
		{0, false}, {0.0, false}, {int64(0), false}, {json.Number("0"), false},
		{1, true}, {-0.5, true}, {int64(7), true}, {json.Number("2"), true},
		// Values that are not numbers (or not finite) count as present.
		{math.NaN(), true}, {math.Inf(1), true}, {json.Number("x"), true},
		{[]string{}, true}, {struct{}{}, true},
	} {
		if got := Truth(tc.v); got != tc.want {
			t.Errorf("Truth(%#v) = %v", tc.v, got)
		}
	}
}

func TestFirst(t *testing.T) {
	if v := First(nil, "", 0, "x", "y"); v != "x" {
		t.Fatal(v)
	}
	if v := First(nil, Object{}, false); v != false {
		t.Fatalf("all falsy returns the last value, got %v", v)
	}
	if v := First(nil); v != nil {
		t.Fatal(v)
	}
	if v := First(Object{"k": 1}, "x"); !reflect.DeepEqual(v, Object{"k": 1}) {
		t.Fatal(v)
	}
}

func TestProject(t *testing.T) {
	src := Object{"a": 1, "b": nil, "c": "secret"}
	v := Project(src, "  a b\tmissing ")
	if len(v) != 3 || v["a"] != 1 || v["b"] != nil || v["missing"] != nil {
		t.Fatalf("projection %v", v)
	}
	if _, ok := v["missing"]; !ok {
		t.Fatal("requested field not explicit null")
	}
	if _, ok := v["c"]; ok {
		t.Fatal("unrequested field leaked")
	}
	v["a"] = 2
	if src["a"] != 1 {
		t.Fatal("projection aliases the source map")
	}
	if v := Project(nil, "a"); len(v) != 1 || v["a"] != nil {
		t.Fatalf("nil source %v", v)
	}
	if v := Project(src, ""); v == nil || len(v) != 0 {
		t.Fatalf("empty field list %v", v)
	}
}

func TestCloneDeepCopy(t *testing.T) {
	src := Object{
		"n":      1,
		"nested": Object{"list": []any{Object{"x": "y"}, 2}},
		"objs":   []Object{{"k": "v"}},
		"null":   nil,
	}
	dst := Clone(src)
	// Numbers round-trip as JSON numbers.
	if dst["n"] != 1.0 || dst["null"] != nil {
		t.Fatalf("clone %v", dst)
	}
	if _, ok := dst["null"]; !ok {
		t.Fatal("explicit null dropped")
	}
	Obj(List(Obj(dst["nested"])["list"])[0])["x"] = "changed"
	Obj(List(dst["objs"])[0])["k"] = "changed"
	dst["n"] = 9
	if Obj(Obj(src["nested"])["list"].([]any)[0])["x"] != "y" || src["objs"].([]Object)[0]["k"] != "v" || src["n"] != 1 {
		t.Fatalf("clone shares state with source: %v", src)
	}

	type rec struct {
		A []int
		M map[string]*int
	}
	one := 1
	r := rec{A: []int{1, 2}, M: map[string]*int{"a": &one}}
	c := Clone(r)
	c.A[0], *c.M["a"] = 9, 9
	if r.A[0] != 1 || one != 1 {
		t.Fatal("struct clone shares slices or pointers")
	}

	// Values that cannot be encoded clone to the zero value instead of aliasing.
	if v := Clone(Object{"ch": make(chan int)}); v != nil {
		t.Fatalf("unencodable value cloned to %v", v)
	}
	if v := Clone[Object](nil); v != nil {
		t.Fatal(v)
	}
	if v := Clone([]any{}); v == nil || len(v) != 0 {
		t.Fatal("empty slice became nil")
	}
}

func TestScalarHelpers(t *testing.T) {
	if Text(3) != "" || Text("a") != "a" || Text(nil) != "" {
		t.Fatal("Text")
	}
	if Obj("x") != nil || Obj(Object{"a": 1})["a"] != 1 {
		t.Fatal("Obj")
	}
	if List("x") != nil || List(nil) != nil || len(List([]Object{{}, {}})) != 2 || len(List([]any{1})) != 1 {
		t.Fatal("List")
	}
	for _, tc := range []struct {
		v  any
		n  float64
		ok bool
	}{
		{1.5, 1.5, true}, {2, 2, true}, {int64(3), 3, true}, {json.Number("4.5"), 4.5, true},
		{json.Number("nope"), 0, false}, {"1", 0, false}, {nil, 0, false}, {true, 0, false},
		{math.Inf(-1), math.Inf(-1), false},
	} {
		if n, ok := Number(tc.v); ok != tc.ok || ok && n != tc.n {
			t.Errorf("Number(%#v) = %v %v", tc.v, n, ok)
		}
	}
	if n, ok := Number(math.NaN()); ok || !math.IsNaN(n) {
		t.Error("NaN accepted")
	}
	for _, tc := range []struct {
		v  any
		n  float64
		ok bool
	}{
		{" 2.25 ", 2.25, true}, {"1e2", 100, true}, {"", 0, false}, {"abc", 0, false},
		{"NaN", 0, false}, {"Inf", 0, false}, {7, 7, true}, {nil, 0, false},
	} {
		if n, ok := Amount(tc.v); ok != tc.ok || ok && n != tc.n {
			t.Errorf("Amount(%#v) = %v %v", tc.v, n, ok)
		}
	}
	if Round(1.23456, 2) != 1.23 || Round(9.999, 2) != 10 || Round(-1.236, 2) != -1.24 || Round(7, 0) != 7 {
		t.Fatal("Round")
	}
}

func TestTimeAndISO(t *testing.T) {
	if !Time("garbage").IsZero() || !Time(nil).IsZero() || !Time(5).IsZero() {
		t.Fatal("invalid time parsed")
	}
	whole := time.Date(2026, 12, 22, 8, 0, 0, 0, time.FixedZone("x", 8*3600))
	if s := ISO(whole); s != "2026-12-22T00:00:00Z" {
		t.Fatal(s)
	}
	frac := whole.Add(1500 * time.Microsecond)
	if s := ISO(frac); s != "2026-12-22T00:00:00.001500Z" {
		t.Fatal(s)
	}
	// Sub-microsecond precision is dropped, not shown as a fraction.
	if s := ISO(whole.Add(999 * time.Nanosecond)); s != "2026-12-22T00:00:00Z" {
		t.Fatal(s)
	}
	if !Time(ISO(frac)).Equal(frac) || !Time("2026-12-22T08:00:00+08:00").Equal(whole) {
		t.Fatal("round trip")
	}
}

func TestLangFallbackOrder(t *testing.T) {
	for _, k := range []string{"AI_LIMIT_LANG", "LC_ALL", "LC_CTYPE", "LANG"} {
		t.Setenv(k, "")
	}
	if Lang() != "en" {
		t.Fatal("no locale")
	}
	t.Setenv("LANG", "zh_CN.UTF-8")
	if Lang() != "zh" {
		t.Fatal("LANG")
	}
	// The first non-empty variable decides, even when a later one says zh.
	t.Setenv("LC_ALL", "en_US.UTF-8")
	if Lang() != "en" {
		t.Fatal("LC_ALL precedence")
	}
	t.Setenv("LC_CTYPE", "ZH_TW")
	t.Setenv("LC_ALL", "")
	if Lang() != "zh" {
		t.Fatal("LC_CTYPE case-insensitive")
	}
}
