package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hatch/core/config"
)

func TestChatHTTPResponses(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		length string
		want   string
	}{
		{"success", 200, `{"choices":[{"message":{"content":" ok "}}]}`, "", ""},
		{"http error", 429, "rate limited", "", "HTTP 429"},
		{"blank", 200, "", "", "空响应"},
		{"malformed", 200, "{", "", "解析 AI 响应失败"},
		{"missing choices", 200, `{"choices":[]}`, "", "AI 返回为空"},
		{"incomplete body", 200, `{"choices":[{"message":{"content":"ok"}}]}`, "1000", "读取 AI 响应失败"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if tc.length != "" {
					w.Header().Set("Content-Length", tc.length)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			ai := config.AIConfig{Enabled: true, BaseURL: server.URL + "/v1/", APIKey: "test-key", Model: "test"}
			got, trace, err := Chat(context.Background(), "test", ai, "system", "user")
			if trace.At == "" || trace.RawResponse != tc.body || trace.Op != "test" {
				t.Fatalf("trace doesn't describe the response: %+v", trace)
			}
			if tc.want == "" {
				if err != nil || got != "ok" || trace.Error != "" {
					t.Fatalf("content=%q, trace error=%q, err=%v", got, trace.Error, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || got != "" || trace.Error == "" {
				t.Fatalf("content=%q, trace error=%q, err=%v, want error %s", got, trace.Error, err, tc.want)
			}
		})
	}
}

func TestExtractJSONObject(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"  ```json\n{\"x\":{\"y\":1}}\n``` ", `{"x":{"y":1}}`},
		{`Prose before {"x":1} and after`, `{"x":1}`},
		{"  no JSON  ", "no JSON"},
	} {
		if got := ExtractJSONObject(tc.input); got != tc.want {
			t.Errorf("ExtractJSONObject(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestStripFence(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"  ```sh\n echo hi\n``` ", "echo hi"},
		{"```\nvalue\n```", "value"},
		{"  plain  ", "plain"},
	} {
		if got := StripFence(tc.input, "```sh", "```"); got != tc.want {
			t.Errorf("StripFence(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
