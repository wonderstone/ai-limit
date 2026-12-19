package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPageImportRetainsBoundReadingOnRefusal(t *testing.T) {
	pages := &Pages{Dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(pages.Dir, "api-credit-profiles.json"), []byte(`{"openai":{"profile":"Chrome/Default","organization_id":"org-test","organization_name":"Test"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	total := 12.5
	r := Reading{Format: PageFormat, Provider: "openai", Source: PageSource("openai"),
		Account: "Test", Total: &total, Currency: "USD", ObservedAt: at.Format(time.RFC3339Nano)}
	importReading := func() error {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return pages.Import(raw)
	}
	if err := importReading(); err != nil {
		t.Fatal(err)
	}
	r.Account = "Different"
	if err := importReading(); err == nil {
		t.Fatal("accepted different organization")
	}
	r.Account = "Test"
	r.ObservedAt = at.Add(-time.Minute).Format(time.RFC3339Nano)
	if err := importReading(); err == nil {
		t.Fatal("accepted an older reading")
	}
	if err := pages.Import(make([]byte, 4097)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized import: %v", err)
	}
	s, err := pages.Load("openai")
	if err != nil || s == nil || s.Reading.Total == nil || *s.Reading.Total != total || s.Binding[1] != "org-test" {
		t.Fatalf("saved value after refused imports: %+v / %v", s, err)
	}
}
