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
func teacherTitleRealConfig(t *testing.T) *Config {
	t.Helper()
	conf := realTestConfig(t)
	if strings.TrimSpace(conf.DsAPIKey) == "" {
		t.Skip("set dsAPIKey in config.json to run real LLM tests")
	}
	return conf
}

// TestTeacherTitleParseAnswerAllowsCustomTitle 验证解析职称时不再限定固定列表，
// 列表外的职称可原样返回，但解释性文字与无法确认的回答会被拒绝。
func TestTeacherTitleParseAnswerAllowsCustomTitle(t *testing.T) {
	cases := []struct {
		content string
		want    string
		ok      bool
	}{
		{content: "特聘研究员", want: "特聘研究员", ok: true},
		{content: `{"title":"长聘教授"}`, want: "长聘教授", ok: true},
		{content: "根据官网该教师为教授", ok: false},
		{content: "无法确定", ok: false},
		{content: "", ok: false},
	}
	for _, tc := range cases {
		got, ok := teacherTitleParseAnswer(tc.content)
		if ok != tc.ok || got != tc.want {
			t.Errorf("teacherTitleParseAnswer(%q) = (%q, %v), want (%q, %v)", tc.content, got, ok, tc.want, tc.ok)
		}
	}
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

	svc := NewTeacherTitleService(&Config{DsAPIBase: srv.URL, DsAPIKey: "test-key"})

	title, err := svc.ResolveTitle("宋宁", "", "")
	if err != nil {
		t.Fatalf("ResolveTitle error: %v", err)
	}
	if title != "" {
		t.Fatalf("达到轮次上限后应返回空字符串，实际返回 %q", title)
	}
	if got := int(atomic.LoadInt32(&chatCalls)); got != teacherTitleMaxToolRounds {
		t.Fatalf("chat 调用次数 = %d，期望 %d", got, teacherTitleMaxToolRounds)
	}
}

// TestTeacherTitleQueryIncludesCourseContext 验证课程名称与开课院系会随提问一起发给大模型，
// 用于区分不同学院的重名教师。
func TestTeacherTitleQueryIncludesCourseContext(t *testing.T) {
	var userContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, m := range req.Messages {
			if m.Role == "user" {
				userContent = m.Content
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "教授",
				},
			}},
		})
	}))
	defer srv.Close()

	svc := NewTeacherTitleService(&Config{DsAPIBase: srv.URL, DsAPIKey: "test-key"})
	title, err := svc.ResolveTitle("张敏", "化学原理", "化学学院")
	if err != nil {
		t.Fatalf("ResolveTitle error: %v", err)
	}
	if title != "教授" {
		t.Fatalf("ResolveTitle = %q, want %q", title, "教授")
	}
	for _, want := range []string{"张敏", "化学学院", "化学原理"} {
		if !strings.Contains(userContent, want) {
			t.Errorf("用户提问中应包含 %q，实际为：%s", want, userContent)
		}
	}
}

// TestCleanTeacherNameSingleTurn 验证职称清洗只发起一次不带工具的单轮对话，
// 并能剥离用户自定义的职称后缀。
func TestCleanTeacherNameSingleTurn(t *testing.T) {
	var chatCalls int32
	var sawTools atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt32(&chatCalls, 1)
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if _, ok := req["tools"]; ok {
			sawTools.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": `{"name":"袁龙图","title":"特聘研究员"}`,
				},
			}},
		})
	}))
	defer srv.Close()

	svc := NewTeacherTitleService(&Config{DsAPIBase: srv.URL, DsAPIKey: "test-key"})

	cleaned, title, err := svc.CleanName("袁龙图特聘研究员")
	if err != nil {
		t.Fatalf("CleanName error: %v", err)
	}
	if cleaned != "袁龙图" || title != "特聘研究员" {
		t.Fatalf("CleanName = (%q, %q), want (%q, %q)", cleaned, title, "袁龙图", "特聘研究员")
	}
	if got := int(atomic.LoadInt32(&chatCalls)); got != 1 {
		t.Fatalf("chat 调用次数 = %d，期望 1", got)
	}
	if sawTools.Load() {
		t.Fatal("职称清洗请求不应携带 tools")
	}
}

// TestCleanTeacherNameRejectsRewrittenName 验证模型改写姓名（非原姓名前缀）时判定为无效结果。
func TestCleanTeacherNameRejectsRewrittenName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": `{"name":"刘龙图","title":"讲师"}`,
				},
			}},
		})
	}))
	defer srv.Close()

	svc := NewTeacherTitleService(&Config{DsAPIBase: srv.URL, DsAPIKey: "test-key"})

	if _, _, err := svc.CleanName("袁龙图讲师"); err == nil {
		t.Fatal("模型改写姓名时应返回错误")
	}
}

// TestGetTeacherTitleReal 验证真实场景下 Agent 能通过联网搜索与抓取查明教师职称。
func TestGetTeacherTitleReal(t *testing.T) {
	conf := teacherTitleRealConfig(t)
	svc := NewTeacherTitleService(conf)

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
			title, err := svc.ResolveTitle(tc.teacher, "", "")
			if err != nil {
				t.Fatalf("ResolveTitle(%q) error: %v", tc.teacher, err)
			}
			t.Logf("教师 %q 查询到的职称: %q", tc.teacher, title)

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
