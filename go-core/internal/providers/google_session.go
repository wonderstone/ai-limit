package providers

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"time"
)

// ResolveGoogleSession parses the Gemini CLI OAuth and default project files
// from a caller-authorized filesystem. The owner supplies its OAuth client
// configuration and retains responsibility for storing refreshed credentials.
func ResolveGoogleSession(home fs.FS, clientID, clientSecret string) (Session, error) {
	read := func(name string) (Data, error) {
		if home == nil {
			return nil, fs.ErrNotExist
		}
		info, err := fs.Stat(home, name)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fs.ErrInvalid
		}
		f, err := home.Open(name)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		b, err := readBounded(f, 256<<10)
		if err != nil {
			return nil, err
		}
		var d Data
		if json.Unmarshal(b, &d) != nil || d == nil {
			return nil, fs.ErrInvalid
		}
		return d, nil
	}
	creds, err := read(".gemini/oauth_creds.json")
	if errors.Is(err, fs.ErrNotExist) {
		return Session{}, fail("google_credentials_missing", true)
	}
	if err != nil {
		return Session{}, fail("google_credentials_unreadable", false)
	}
	token := strings.TrimSpace(str(creds["access_token"]))
	if token == "" {
		return Session{}, fail("google_access_missing", true)
	}
	project, _ := read(".gemini/config/projects/default-cli-project.json")
	s := Session{Token: token, RefreshToken: strings.TrimSpace(str(creds["refresh_token"])), ClientID: clientID, ClientSecret: clientSecret,
		ProjectID: cmp.Or(strings.TrimSpace(str(project["id"])), "default-cli-project")}
	switch raw := creds["expiry_date"].(type) {
	case string:
		if ms, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
			s.Expiry = time.UnixMilli(ms)
		}
	case float64:
		s.Expiry = time.UnixMilli(int64(raw))
	}
	return s, nil
}
