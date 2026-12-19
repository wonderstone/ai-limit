package credits

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type llmSpec struct {
	id, name, key, base, model, mode, note string
	groups                                 [][]string
}

var specs = []llmSpec{
	{
		"openai", "OpenAI", "OPENAI_API_KEY",
		"https://api.openai.com/v1", "gpt-4o-mini", "billing_admin_or_usage_key",
		"Admin or usage key gives direct OpenAI billing introspection.",
		[][]string{{"OPENAI_ADMIN_API_KEY", "OPENAI_USAGE_API_KEY", "OPENAI_MANAGEMENT_API_KEY"}},
	},
	{
		"openrouter", "OpenRouter", "OPENROUTER_API_KEY",
		"https://openrouter.ai/api/v1", "openai/gpt-4o-mini", "api_key_or_management_key",
		"Management key enables account-level credits fallback when key status omits remaining credit.",
		[][]string{{"OPENROUTER_MANAGEMENT_API_KEY"}},
	},
	{
		"xai", "xAI", "XAI_API_KEY",
		"https://api.x.ai/v1", "grok-3-mini", "management_api_key_plus_team_id",
		"xAI prepaid balance needs a management key plus team id.",
		[][]string{{"XAI_MANAGEMENT_API_KEY", "GROK_MANAGEMENT_API_KEY"}, {"XAI_TEAM_ID", "GROK_TEAM_ID"}},
	},
	{
		"moonshot", "Kimi", "MOONSHOT_API_KEY",
		"https://api.moonshot.cn/v1", "moonshot-v1-8k", "inference_api_key",
		"Official balance API reuses the Moonshot inference key.",
		[][]string{{"MOONSHOT_API_KEY"}},
	},
	{
		"ark", "Doubao", "ARK_API_KEY",
		"https://ark.cn-beijing.volces.com/api/v3", "doubao-pro-4k", "volcengine_account_aksk",
		"ARK balance uses Volcengine account AK/SK, not ARK_API_KEY alone.",
		[][]string{{"VOLCENGINE_ACCESS_KEY_ID", "VOLC_ACCESS_KEY_ID"}, {"VOLCENGINE_SECRET_ACCESS_KEY", "VOLC_SECRET_ACCESS_KEY"}},
	},
	{
		"dashscope", "Qwen", "DASHSCOPE_API_KEY",
		"https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen-turbo", "alibaba_cloud_account_aksk",
		"DashScope balance uses Alibaba Cloud account AK/SK, not DASHSCOPE_API_KEY alone.",
		[][]string{{"ALIBABA_CLOUD_ACCESS_KEY_ID", "ALICLOUD_ACCESS_KEY_ID"}, {"ALIBABA_CLOUD_ACCESS_KEY_SECRET", "ALICLOUD_ACCESS_KEY_SECRET"}},
	},
	{
		"deepseek", "DeepSeek", "DEEPSEEK_API_KEY",
		"https://api.deepseek.com/v1", "deepseek-chat", "inference_api_key",
		"Official balance API reuses the DeepSeek inference key.",
		[][]string{{"DEEPSEEK_API_KEY", "DeepSeek_KEY"}},
	},
}

func lookup(env map[string]string, names ...string) (string, string) {
	for _, k := range names {
		if s := strings.TrimSpace(env[k]); s != "" {
			return k, s
		}
	}
	return "", ""
}

func spec(provider string) llmSpec {
	for _, s := range specs {
		if strings.EqualFold(s.id, provider) {
			return s
		}
	}
	return llmSpec{}
}

func llmKeys() []string {
	keys := []string{"OPENAI_PREPAID_CYCLE_START", "OPENAI_BUDGET_CYCLE_START", "VOLCENGINE_REGION", "ARK_REGION", "ALIBABA_CLOUD_REGION_ID", "ALICLOUD_REGION_ID", "DASHSCOPE_REGION"}
	for _, s := range specs {
		keys = append(keys, s.key)
		for _, group := range s.groups {
			keys = append(keys, group...)
		}
	}
	return keys
}

// LLMEnvironment reads only supported adapter variables. Process variables
// take precedence, then the supplied files and configured extra files in
// order. No environment changes escape the caller.
func LLMEnvironment(files ...string) map[string]string {
	env := map[string]string{}
	keys := llmKeys()
	for _, k := range keys {
		if s := os.Getenv(k); s != "" {
			env[k] = s
		}
	}
	for _, k := range []string{"AI_LIMIT_LLM_ENV_FILES", "INFOWEAVE_LLM_ENV_FILES"} {
		files = append(files, filepath.SplitList(os.Getenv(k))...)
	}
	for _, p := range files {
		if strings.HasPrefix(p, "~/") {
			home, _ := os.UserHomeDir()
			p = filepath.Join(home, p[2:])
		}
		f, e := os.Open(p)
		if e != nil {
			continue
		}
		scanner := bufio.NewScanner(io.LimitReader(f, 1<<20))
		for scanner.Scan() {
			k, v, ok := strings.Cut(strings.TrimSpace(scanner.Text()), "=")
			k = strings.TrimSpace(k)
			if ok && slices.Contains(keys, k) && env[k] == "" {
				env[k] = strings.Trim(strings.TrimSpace(v), "\"'")
			}
		}
		f.Close()
	}
	return env
}

func DescribeBalanceCredentials(provider string, env map[string]string) Data {
	s := spec(provider)
	via := []string{}
	missing := [][]string{}
	for _, group := range s.groups {
		k, _ := lookup(env, group...)
		if k == "" {
			missing = append(missing, slices.Clone(group))
		} else {
			via = append(via, k)
		}
	}
	level := "full"
	note := s.note
	if len(missing) > 0 {
		level = "missing"
		if s.id == "openai" || s.id == "openrouter" {
			if _, v := lookup(env, s.key); v != "" {
				level = "limited"
				via = append(via, s.key)
				if s.id == "openai" {
					note = "Inference key may allow limited billing visibility, but admin or usage key is more reliable."
				} else {
					note = "Inference key can query key status, but management key is still needed for account-level credits fallback."
				}
			} else if s.id == "openai" {
				missing = append(missing, []string{s.key})
				note = "OpenAI billing usually needs admin or usage credentials; plain inference key support is account-dependent."
			} else {
				missing = [][]string{{s.key, s.groups[0][0]}}
				note = "OpenRouter balance needs a normal API key or a management key; management key gives fuller account-credit visibility."
			}
		}
	}
	if s.id == "" {
		level = "unsupported"
		s.mode = "unsupported"
		note = "Balance check not supported"
	}
	return Data{
		"supported":          s.id != "",
		"configured":         level == "full" || level == "limited",
		"access_level":       level,
		"requirement_mode":   s.mode,
		"configured_via":     via,
		"missing_env_groups": missing,
		"note":               note,
	}
}

func HasLLMConfig(env map[string]string) bool {
	for _, s := range specs {
		if env[s.key] != "" || DescribeBalanceCredentials(s.id, env)["configured"] == true {
			return true
		}
	}
	return false
}

type balanceSnapshot struct {
	key  [32]byte
	time time.Time
	data Data
}

func (c *Client) cachedBalance(ctx context.Context, s llmSpec, env map[string]string, ttl time.Duration, key [32]byte) Data {
	if ttl > 0 {
		c.mu.Lock()
		b, ok := c.balances[s.id]
		c.mu.Unlock()
		if ok && b.key == key && c.now().Sub(b.time) < ttl {
			return copyMap(b.data)
		}
	}
	d := c.Balance(ctx, s.id, env)
	if ttl > 0 {
		c.mu.Lock()
		if c.balances == nil {
			c.balances = map[string]balanceSnapshot{}
		}
		c.balances[s.id] = balanceSnapshot{key, c.now(), copyMap(d)}
		c.mu.Unlock()
	}
	return d
}

func warning(configured bool, d Data) (string, any) {
	if !configured {
		return "warning", "Provider API key missing"
	}
	switch d["status"] {
	case "error", "missing_credentials":
		return "warning", d["message"]
	case "unsupported":
		return "info", d["message"]
	case "ok":
		if d["amount"] == nil {
			return "info", d["message"]
		}
		if d["threshold"] != nil {
			amount, t := num(d["amount"]), num(d["threshold"])
			switch {
			case amount <= 0:
				return "critical", "Balance exhausted"
			case amount <= t*.5:
				return "critical", "Balance below critical threshold"
			case amount <= t:
				return "warning", "Balance below warning threshold"
			}
		}
	}
	return "normal", d["message"]
}

// LLMBalances maintains Python's fixed provider order, independent of
// response ordering. Supply CacheTTL for the default five-minute cache.
func (c *Client) LLMBalances(ctx context.Context, env map[string]string, ttl time.Duration) Data {
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for _, k := range llmKeys() {
		enc.Encode(env[k])
	}
	key := [32]byte(hash.Sum(nil))
	out := make([]Data, len(specs))
	var wg sync.WaitGroup
	for i, s := range specs {
		wg.Go(func() {
			d := c.cachedBalance(ctx, s, env, ttl, key)
			configured := env[s.key] != ""
			level, msg := warning(configured, d)
			status := "missing-credential"
			if configured {
				status = "configured"
			}
			r := Data{
				"provider_profile_id": s.id,
				"display_name":        s.name,
				"status":              status,
				"configured":          configured,
				"available":           configured,
				"transport_kind":      "openai-compatible",
				"base_url":            s.base,
				"default_model":       s.model,
				"api_key_env_var":     s.key,
				"balance":             d,
				"warning_level":       level,
				"warning_message":     msg,
				"last_refresh_at":     iso(c.now()),
			}
			for k, v := range DescribeBalanceCredentials(s.id, env) {
				r["billing_"+k] = v
			}
			out[i] = r
		})
	}
	wg.Wait()
	ready, warn := 0, 0
	for _, r := range out {
		if r["configured"] == true {
			ready++
		}
		if r["warning_level"] == "warning" || r["warning_level"] == "critical" {
			warn++
		}
	}
	overall := "ready"
	if ready == 0 || warn > 0 {
		overall = "warning"
	}
	return Data{
		"source":                "ai-limit native llm balance adapters",
		"generated_at":          iso(c.now()),
		"overall_status":        overall,
		"include_balance":       true,
		"provider_count":        len(specs),
		"ready_provider_count":  ready,
		"balance_warning_count": warn,
		"providers":             out,
	}
}

var missingMessages = map[string]string{
	"openai":     "Missing OPENAI_API_KEY or OPENAI_ADMIN_API_KEY for OpenAI billing introspection",
	"openrouter": "Official key status API requires OPENROUTER_API_KEY or OPENROUTER_MANAGEMENT_API_KEY",
	"deepseek":   "Missing API key for DeepSeek balance API",
	"moonshot":   "Missing API key for official balance API",
	"ark":        "Official balance API requires Volcengine account AK/SK (VOLCENGINE_ACCESS_KEY_ID / VOLCENGINE_SECRET_ACCESS_KEY)",
	"dashscope":  "Official balance API requires Alibaba Cloud account AK/SK; DashScope API key alone cannot read account balance.",
	"xai":        "Official balance API requires xAI management key (XAI_MANAGEMENT_API_KEY)",
}

func (c *Client) Balance(ctx context.Context, provider string, env map[string]string) Data {
	s := spec(provider)
	ctx, cancel := c.deadline(ctx, 15*time.Second)
	defer cancel()
	r := Data{
		"supported":   true,
		"source_type": "official_api",
		"status":      "ok",
		"currency":    "USD",
		"amount":      nil,
		"threshold":   5.0,
		"breakdown":   Data{},
		"message":     nil,
	}
	switch s.id {
	case "ark":
		r["currency"] = "CNY"
		r["threshold"] = 50.0
	case "dashscope", "deepseek", "":
		r["currency"] = nil
		r["threshold"] = nil
	}
	if s.id == "" {
		maps.Copy(r, Data{"supported": false, "source_type": "unsupported", "status": "unsupported", "message": "Balance check not supported"})
	} else {
		name, key := lookup(env, s.groups[0]...)
		aux := ""
		if len(s.groups) > 1 {
			_, aux = lookup(env, s.groups[1]...)
		}
		if key == "" && (s.id == "openai" || s.id == "openrouter") {
			name, key = lookup(env, s.key)
		}
		if key == "" || len(s.groups) > 1 && aux == "" {
			r["status"] = "missing_credentials"
			r["message"] = missingMessages[s.id]
			if s.id == "xai" && key != "" {
				r["message"] = "Official balance API requires xAI team id (XAI_TEAM_ID)"
			}
		} else {
			switch s.id {
			case "openai":
				c.openAIBalance(ctx, r, env, name, key)
			case "openrouter":
				c.routerBalance(ctx, r, key, name != s.key)
			case "ark", "dashscope":
				c.cloudBalance(ctx, r, s.id, env, key, aux)
			default:
				c.simpleBalance(ctx, r, s.id, key, aux)
			}
		}
	}
	r["fetched_at"] = iso(c.now())
	return r
}
