package providers

import (
	"cmp"
	"io/fs"
	"strings"
)

// ResolveAPIKeySession implements the lookup order of the three prepaid API
// collectors. The engine provides the environment and a home-relative FS
// (either may be nil). Collectors never load credentials implicitly.
func ResolveAPIKeySession(provider string, env map[string]string, home fs.FS) (Session, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	switch provider {
	case "deepseek", "venice", "runninghub":
	default:
		return Session{}, fail("unsupported_key_provider", false)
	}
	variable := strings.ToUpper(provider) + "_API_KEY"
	key := strings.TrimSpace(env[variable])
	read := func(path string) string {
		if home == nil {
			return ""
		}
		info, err := fs.Stat(home, path)
		if err != nil || !info.Mode().IsRegular() {
			return ""
		}
		file, err := home.Open(path)
		if err != nil {
			return ""
		}
		defer file.Close()
		body, err := readBounded(file, 64<<10)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(body))
	}
	if key == "" {
		key = read("." + provider + "_api_key")
	}
	if key == "" {
		key = read(".config/ai-limit/" + provider + "_api_key")
	}
	s := Session{Token: key}
	if provider == "runninghub" {
		base := strings.TrimSpace(env["RUNNINGHUB_BASE_URL"])
		if key == "" || base == "" {
			// Parse ReCut's key-value file as text. Never execute shell syntax.
			var fileKey, fileBase string
			for line := range strings.SplitSeq(read("Desktop/Recut/config/runninghub.env"), "\n") {
				name, value, ok := strings.Cut(strings.TrimSpace(line), "=")
				if !ok {
					continue
				}
				name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "export "))
				value = strings.Trim(strings.TrimSpace(value), "'\"")
				switch name {
				case "RUNNINGHUB_API_KEY":
					fileKey = value
				case "RUNNINGHUB_BASE_URL":
					fileBase = value
				}
			}
			if fileKey != "" {
				s.Token = cmp.Or(key, fileKey)
				base = cmp.Or(base, fileBase)
			}
		}
		s.BaseURL = base
		checked, err := runningHubBase(s)
		if err != nil {
			return Session{}, err
		}
		s.BaseURL = checked
	}
	if s.Token == "" {
		return Session{}, fail(provider+"_missing_api_key", true)
	}
	return s, nil
}
