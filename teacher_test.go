package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// 真实大模型集成测试从 config.json 读取 dsAPIKey、dsAPIBase 等字段，
// 配置为空时可用环境变量 DEEPSEEK_API_KEY / DEEPSEEK_API_BASE 补齐，
// dsAPIBase 最终默认 https://api.deepseek.com。
// 这些测试会真实调用 Chat Completion、联网搜索与网页抓取接口，可能产生费用。
func teacherTitleRealConfig(t *testing.T) *config {
	t.Helper()
	conf := realTestConfig(t)
	if strings.TrimSpace(conf.DsAPIKey) == "" {
		t.Skip("set dsAPIKey in config.json to run real LLM tests")
	}
	return conf
}

func teacherTitleIsAllowed(title string) bool {
	for _, allowed := range teacherTitleAllowedTitles {
		if title == allowed {
			return true
		}
	}
	return false
}

// TestGetTeacherTitleMaxRoundsLeavesEmpty 验证到达工具调用轮次上限后直接留空，
// 不再禁用工具强制模型给出结论。
func TestGetTeacherTitleMaxRoundsLeavesEmpty(t *testing.T) {
	var chatCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/chat/completions":
			n := atomic.AddInt32(&chatCalls, 1)
			resp := map[string]any{
				"choices": []map[string]any{{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id":   fmt.Sprintf("call-%d", n),
							"type": "function",
							"function": map[string]any{
								"name":      "web_search",
								"arguments": `{"query":"华东师范大学 宋宁 职称"}`,
							},
						}},
					},
				}},
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/v1/tools/search":
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldConfig := c
	c = &config{DsAPIBase: srv.URL, DsAPIKey: "test-key"}
	defer func() { c = oldConfig }()

	title, err := getTeacherTitle("宋宁")
	if err != nil {
		t.Fatalf("getTeacherTitle error: %v", err)
	}
	if title != "" {
		t.Fatalf("达到轮次上限后应返回空字符串，实际返回 %q", title)
	}
	if got := int(atomic.LoadInt32(&chatCalls)); got != teacherTitleMaxToolRounds {
		t.Fatalf("chat 调用次数 = %d，期望 %d", got, teacherTitleMaxToolRounds)
	}
}

// TestGetTeacherTitleReal 验证真实场景下 Agent 能通过联网搜索与抓取查明教师职称。
func TestGetTeacherTitleReal(t *testing.T) {
	teacherTitleRealConfig(t)

	cases := []struct {
		name           string
		teacher        string
		wantEmpty      bool
		wantExactTitle string
	}{
		{
			name:           "华东师范大学真实教师",
			teacher:        "周傲英",
			wantExactTitle: "教授",
		},
		{
			name:      "不存在的教师",
			teacher:   "不存在的华东师大教师张三丰",
			wantEmpty: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			title, err := getTeacherTitle(tc.teacher)
			if err != nil {
				t.Fatalf("getTeacherTitle(%q) error: %v", tc.teacher, err)
			}
			t.Logf("教师 %q 查询到的职称: %q", tc.teacher, title)

			if title != "" && !teacherTitleIsAllowed(title) {
				t.Fatalf("返回的职称 %q 不在允许列表中: %v", title, teacherTitleAllowedTitles)
			}
			if tc.wantEmpty && title != "" {
				t.Fatalf("教师 %q 应无法查明职称并返回空字符串，实际返回 %q", tc.teacher, title)
			}
			if !tc.wantEmpty && title == "" {
				t.Fatalf("教师 %q 应能查明职称，实际返回空字符串", tc.teacher)
			}
			if tc.wantExactTitle != "" && title != tc.wantExactTitle {
				t.Fatalf("教师 %q 的职称 = %q，期望 %q", tc.teacher, title, tc.wantExactTitle)
			}
		})
	}
}
