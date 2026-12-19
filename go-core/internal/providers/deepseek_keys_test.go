package providers

import (
	"testing"
	"testing/fstest"
)

func TestPrepaidKeyPrecedence(t *testing.T) {
	fs := fstest.MapFS{
		".deepseek_api_key":                   {Data: []byte("legacy\n")},
		".config/ai-limit/deepseek_api_key":   {Data: []byte("config")},
		".config/ai-limit/venice_api_key":     {Data: []byte("venice\n")},
		"Desktop/Recut/config/runninghub.env": {Data: []byte("# comment\nexport RUNNINGHUB_API_KEY='file'\nRUNNINGHUB_BASE_URL=\"https://www.runninghub.cn/\"")},
	}
	for _, tc := range []struct {
		name           string
		env            map[string]string
		expected, base string
	}{
		{"deepseek", map[string]string{"DEEPSEEK_API_KEY": " env "}, "env", ""},
		{"deepseek", nil, "legacy", ""},
		{"venice", nil, "venice", ""},
		{"runninghub", nil, "file", "https://www.runninghub.cn"},
		{"runninghub", map[string]string{"RUNNINGHUB_API_KEY": "env"}, "env", "https://www.runninghub.cn"},
		{"runninghub", map[string]string{"RUNNINGHUB_BASE_URL": "https://www.runninghub.ai"}, "file", RunningHubDefaultURL},
	} {
		s, err := ResolveAPIKeySession(tc.name, tc.env, fs)
		if err != nil || s.Token != tc.expected || s.BaseURL != tc.base {
			t.Fatal(tc.name, err)
		}
	}
	_, err := ResolveAPIKeySession("venice", nil, nil)
	quotaError(t, err, true)
	_, err = ResolveAPIKeySession("runninghub", map[string]string{"RUNNINGHUB_BASE_URL": "https://untrusted.example"}, fs)
	quotaError(t, err, false)
}
