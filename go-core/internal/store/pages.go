package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

const PageFormat = "ai-limit.page/v1"

func PageSource(provider string) string {
	switch provider {
	case "grok":
		return "https://grok.com/?_s=usage"
	case "openai":
		return model.BillingURLs()["openai"]
	}
	return ""
}

type Reading struct {
	Format     string   `json:"format"`
	Provider   string   `json:"provider"`
	Source     string   `json:"source"`
	Account    string   `json:"account"`
	ObservedAt string   `json:"observed_at"`
	Total      *float64 `json:"total,omitempty"`
	Currency   string   `json:"currency,omitempty"`
	NextExpiry string   `json:"next_expiry,omitempty"`
	Used       *float64 `json:"used_percent,omitempty"`
	Reset      string   `json:"reset_time,omitempty"`
}
type Saved struct {
	Reading Reading  `json:"reading"`
	Binding []string `json:"binding"`
}
type Pages struct {
	Dir string
}

func ConfigDir(home string) string {
	d := os.Getenv("XDG_CONFIG_HOME")
	if d == "" {
		d = filepath.Join(home, ".config")
	}
	return filepath.Join(d, "ai-limit")
}
func instant(s string) (time.Time, string) {
	if len(s) > 40 {
		return time.Time{}, ""
	}
	t := model.Time(strings.Replace(s, " ", "T", 1)).Truncate(time.Microsecond)
	layout := "2006-01-02T15:04:05"
	if t.Nanosecond() != 0 {
		layout += ".000000"
	}
	return t, t.Format(layout + "-07:00")
}
func Validate(r Reading, now time.Time) (Reading, error) {
	if r.Format != PageFormat {
		return Reading{}, errors.New("Expected an ai-limit website reading")
	}
	if r.Source == "" || r.Source != PageSource(r.Provider) {
		return Reading{}, errors.New("Unknown page")
	}
	obs, s := instant(r.ObservedAt)
	if obs.IsZero() {
		return Reading{}, errors.New("Invalid timestamp")
	}
	if obs.After(now.Add(5 * time.Second)) {
		return Reading{}, errors.New("Reading is in the future")
	}
	r.ObservedAt = s
	r.Account = strings.TrimSpace(r.Account)
	if r.Account == "" || utf8.RuneCountInString(r.Account) > 160 {
		return Reading{}, errors.New("Missing page account")
	}
	if r.Provider == "openai" {
		r.Used = nil
		r.Reset = ""
		if r.Total == nil || !(*r.Total >= -1e10 && *r.Total <= 1e10) || r.Currency != "USD" {
			return Reading{}, errors.New("Invalid USD balance")
		}
		if r.NextExpiry != "" {
			if _, e := time.Parse(time.DateOnly, r.NextExpiry); e != nil {
				return Reading{}, errors.New("Invalid expiry")
			}
		}
	} else {
		r.Total = nil
		r.Currency = ""
		r.NextExpiry = ""
		reset, s := instant(r.Reset)
		if r.Used == nil || !(*r.Used >= 0 && *r.Used <= 100) || !reset.After(obs) || reset.Sub(obs) > 8*24*time.Hour {
			return Reading{}, errors.New("Invalid weekly usage or reset")
		}
		r.Reset = s
	}
	return r, nil
}
func (p *Pages) Load(provider string) (*Saved, error) {
	if PageSource(provider) == "" {
		return nil, errors.New("Unknown page")
	}
	var saved Saved
	e := ReadJSON(filepath.Join(p.Dir, "page-"+provider+".json"), 4096, &saved)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	r, e := Validate(saved.Reading, time.Now())
	if e != nil {
		return nil, e
	}
	if provider != r.Provider || saved.Binding == nil {
		return nil, errors.New("Invalid saved binding")
	}
	saved.Reading = r
	return &saved, nil
}
func (p *Pages) GrokProfile() (string, error) {
	b, e := Read(filepath.Join(p.Dir, "grok-chrome-profile"), 4096)
	if errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), e
}

type Binding struct {
	Profile string `json:"profile"`
	Account string `json:"account"`
	ID      string `json:"organization_id"`
	Name    string `json:"organization_name"`
	Allowed bool   `json:"reuse_platform_session"`
}

func (p *Pages) Binding(name string) (Binding, error) {
	var cfg map[string]json.RawMessage
	e := ReadJSON(filepath.Join(p.Dir, "api-credit-profiles.json"), 16384, &cfg)
	if errors.Is(e, os.ErrNotExist) {
		return Binding{}, nil
	}
	if e != nil || cfg == nil {
		return Binding{}, ErrInvalid
	}
	var b Binding
	if v := cfg[name]; v != nil && json.Unmarshal(v, &b) != nil {
		return Binding{}, ErrInvalid
	}
	for _, ptr := range []*string{&b.Profile, &b.Account, &b.Name, &b.ID} {
		s := strings.Map(func(c rune) rune {
			if c < ' ' || c == 127 {
				return -1
			}
			return c
		}, strings.TrimSpace(*ptr))
		runes := []rune(s)
		*ptr = string(runes[:min(len(runes), 160)])
	}
	if b.Account == "" {
		b.Account = b.Profile
	}
	if b.ID != "" {
		if ok, _ := regexp.MatchString("^[A-Za-z0-9._:-]{1,128}$", b.ID); !ok {
			return Binding{}, errors.New("organization_id_invalid")
		}
	}
	return b, nil
}
func (p *Pages) Save(input Reading) (Reading, error) {
	return p.save(input, nil)
}

func (p *Pages) save(input Reading, expectedBinding []string) (Reading, error) {
	r, e := Validate(input, time.Now())
	if e != nil {
		return Reading{}, e
	}
	var binding []string
	if r.Provider == "openai" {
		b, e := p.Binding("openai")
		if e != nil {
			return Reading{}, e
		}
		if b.Profile == "" || b.ID == "" || r.Account != b.Name {
			return Reading{}, errors.New("Organization differs from the configured OpenAI organization")
		}
		binding = []string{b.Profile, b.ID, b.Name}
	} else {
		profile, e := p.GrokProfile()
		if e != nil {
			return Reading{}, errors.New("Grok Chrome profile configuration is unreadable")
		}
		if profile == "" {
			return Reading{}, errors.New("Configure the Grok Chrome profile first")
		}
		binding = []string{profile}
	}
	if expectedBinding != nil && !slices.Equal(expectedBinding, binding) {
		return Reading{}, errors.New("Browser profile binding changed during refresh")
	}
	// Clipboard import and browser refresh run in separate processes.
	// Serialize the clock comparison and atomic rename across both.
	lock, e := os.OpenFile(filepath.Join(p.Dir, ".page-"+r.Provider+".lock"),
		os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if e != nil {
		return Reading{}, e
	}
	defer lock.Close()
	if st, err := lock.Stat(); err != nil || !st.Mode().IsRegular() {
		return Reading{}, ErrInvalid
	}
	if e := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		return Reading{}, errors.New("Website reading is being updated. Try again.")
	}
	prior, e := p.Load(r.Provider)
	if e != nil {
		return Reading{}, e
	}
	if prior != nil && slices.Equal(prior.Binding, binding) && (prior.Reading.Account != r.Account || model.Time(prior.Reading.ObservedAt).After(model.Time(r.ObservedAt))) {
		return Reading{}, errors.New("Different account or older reading")
	}
	data, e := json.Marshal(Saved{r, binding})
	if e != nil {
		return Reading{}, e
	}
	if len(data) > 4096 {
		return Reading{}, ErrTooLarge
	}
	return r, AtomicWrite(filepath.Join(p.Dir, "page-"+r.Provider+".json"), data)
}
func (p *Pages) GrokSnapshot() (model.Object, error) {
	s, e := p.Load("grok")
	if e != nil || s == nil {
		return nil, e
	}
	profile, err := p.GrokProfile()
	if err != nil || !slices.Equal(s.Binding, []string{profile}) {
		return nil, errors.New("Grok page profile mismatch")
	}
	r := s.Reading
	if !model.Time(r.Reset).After(time.Now()) {
		return nil, errors.New("Previous Grok week ended; sync the usage page")
	}
	return model.Object{"observed_at": model.ISO(model.Time(r.ObservedAt)), "source": r.Source, "page_snapshot": true, "reset_time": r.Reset, "summary": model.Object{"window": "weekly", "remaining_percent": 100 - *r.Used, "used_percent": *r.Used, "reset_time": r.Reset}}, nil
}
