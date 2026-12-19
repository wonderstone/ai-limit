package store

import "path/filepath"

// ClaudeOrganizationTier reads the CLI's plan metadata for the same browser
// organization. This file is separate from Claude's OAuth credentials.
func ClaudeOrganizationTier(home, orgID string) string {
	if orgID == "" {
		return ""
	}
	var config struct {
		Account struct {
			OrganizationID string `json:"organizationUuid"`
			Tier           string `json:"organizationRateLimitTier"`
		} `json:"oauthAccount"`
	}
	if err := ReadJSON(filepath.Join(home, ".claude.json"), 4<<20, &config); err != nil || config.Account.OrganizationID != orgID {
		return ""
	}
	return config.Account.Tier
}
