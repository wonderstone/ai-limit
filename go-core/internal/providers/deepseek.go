package providers

import (
	"context"
	"strings"
)

const DeepSeekBalanceURL = "https://api.deepseek.com/user/balance"

// DeepSeek returns the original balance_infos, preserving the currency and
// decimal strings used by the API rather than choosing one currency.
func (c *Client) DeepSeek(ctx context.Context, s Session) (Data, error) {
	key := strings.TrimSpace(s.Token)
	if key == "" {
		return nil, fail("deepseek_missing_api_key", true)
	}
	return c.json(ctx, "GET", DeepSeekBalanceURL, apiHeaders("Bearer "+key), nil)
}

func apiHeaders(auth string) map[string]string {
	return map[string]string{"Authorization": auth, "Accept": "application/json", "User-Agent": UserAgent}
}
