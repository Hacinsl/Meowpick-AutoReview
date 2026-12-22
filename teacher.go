package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
)

const (
	// teacherTitleAgentModel 调用 OpenAI 兼容 Chat Completion 接口时使用的模型
	teacherTitleAgentModel = "deepseek-chat"
	// teacherTitleMaxToolRounds 允许模型调用联网工具的最大轮次
	teacherTitleMaxToolRounds = 8
	// teacherTitleMaxRetry 网络/限流错误时的最大尝试次数
	teacherTitleMaxRetry = 3
	// teacherTitleFetchMaxRunes 单次抓取正文返回给模型的最大字符数
	teacherTitleFetchMaxRunes = 8000
)

// teacherTitleAllowedSuggestedTitles 建议大模型优先选择的常见职称列表，
// 不再限制最终返回值必须属于该列表；列表外的可信职称会原样返回。
var teacherTitleAllowedSuggestedTitles = []string{
	"教授",
	"准副教授",
	"副教授",
	"准聘副教授",
	"讲师",
	"助理教授",
	"助教",
	"研究员",
	"青年研究员",
	"副研究员",
	"助理研究员",
}

var teacherTitleHTTPClient = &http.Client{Timeout: 90 * time.Second}

const teacherNameCleanSystemPrompt = `你是华东师范大学教师姓名清洗助手，负责把误写进教师姓名里的职称、职务、头衔等后缀剥离出来。

输入是一个教师姓名，例如「袁龙图讲师」「张心雨 准聘副教授」。职称种类繁多且由用户自定义，不要依赖固定列表。

要求：
1. 只删除姓名末尾误写的后缀（包括其前后可能存在的空格、括号等），得到纯姓名；不得改动姓名本身的任何字。
2. 若输入中没有后缀，原样返回姓名。
3. 只输出 JSON 对象，格式为 {"name":"清洗后的姓名","title":"被删除的后缀"}；没有后缀时 title 为空字符串。
4. 不要输出解释、Markdown 代码围栏或其他文字。`

// cleanTeacherName 调用大模型完成职称清洗：把误写进教师姓名的职称后缀剥离出来，
// 如「袁龙图讲师」->「袁龙图」和「讲师」。只发起一次不带工具的单轮 Chat Completion 请求。
// 姓名本身没有变化时 title 为空字符串。
func cleanTeacherName(teacherName string) (cleanName, title string, err error) {
	teacherName = strings.TrimSpace(teacherName)
	if teacherName == "" {
		return "", "", nil
	}
	if c == nil {
		return "", "", fmt.Errorf("config is not loaded")
	}
	apiKey := strings.TrimSpace(c.DsAPIKey)
	if apiKey == "" {
		return "", "", fmt.Errorf("dsAPIKey is required")
	}
	apiBase := strings.TrimSpace(c.DsAPIBase)
	if apiBase == "" {
		return "", "", fmt.Errorf("dsAPIBase is required")
	}

	chatURL, _, _ := teacherTitleEndpoints(apiBase)
	messages := []teacherTitleMessage{
		{Role: "system", Content: teacherNameCleanSystemPrompt},
		{Role: "user", Content: teacherName},
	}
	log.Debug("Cleaning teacher name %q with single-turn chat", teacherName)
	msg, err := teacherTitleChat(chatURL, apiKey, messages, nil)
	if err != nil {
		return "", "", fmt.Errorf("clean teacher name chat failed: %w", err)
	}
	cleanName, title, ok := teacherNameCleanParseAnswer(msg.Content, teacherName)
	if !ok {
		return "", "", fmt.Errorf("invalid teacher name cleaning answer for %q: %s", teacherName, teacherTitleTruncateRunes(msg.Content, 200))
	}
	log.Debug("Cleaned teacher name %q -> %q (title %q)", teacherName, cleanName, title)
	return cleanName, title, nil
}

// teacherNameCleanParseAnswer 解析大模型返回的职称清洗结果。
// 清洗后的姓名必须非空且只能是原姓名的前缀（只允许删除后缀，禁止改写姓名）。
func teacherNameCleanParseAnswer(content, original string) (cleanName, title string, ok bool) {
	cleaned := teacherTitleStripCodeFence(content)
	cleaned = strings.TrimSpace(cleaned)
	cleaned = strings.Trim(cleaned, "`\"'“”‘’ \n\r\t")
	if cleaned == "" || strings.EqualFold(cleaned, "null") {
		return "", "", false
	}

	var obj struct {
		Name  string `json:"name"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(cleaned), &obj); err == nil {
		return teacherNameCleanValidate(obj.Name, obj.Title, original)
	}
	return teacherNameCleanValidate(cleaned, "", original)
}

func teacherNameCleanValidate(name, title, original string) (string, string, bool) {
	name = strings.TrimSpace(name)
	name = strings.Trim(name, "`\"'“”‘’")
	title = strings.TrimSpace(title)
	title = strings.Trim(title, "`\"'“”‘’")
	if name == "" {
		return "", "", false
	}
	if name != original && !strings.HasPrefix(original, name) {
		return "", "", false
	}
	if name == original {
		return name, "", true
	}
	return name, title, true
}

var teacherTitleSystemPrompt = fmt.Sprintf(`你是华东师范大学教师信息调研助手，负责查明指定教师在华东师范大学担任的职称。

你可以使用以下工具：
- web_search：联网搜索网页，返回标题、链接、摘要等内容
- fetch_url：抓取指定网页的 Markdown 正文

工作要求：
1. 只能依据工具返回的真实网页内容作答，禁止凭记忆猜测。
2. 优先搜索华东师范大学官网域名（可在 query 中使用 site:ecnu.edu.cn），例如院系师资队伍页面、教师个人主页、学校新闻等。
3. 注意区分同名教师，必须确认网页中的姓名、所在单位与华东师范大学的这位教师一致。
4. 只有在可信来源（华东师范大学官网页面或权威官方渠道）中明确写明该教师姓名、所在单位与职称时，才可确认职称；不得凭常识、推断、同名信息或模糊表述猜测。
5. 最终职称优先选用以下常见职称名称（若来源中的职称与此不同但表述等价，可选择更规范的写法）：%s；若来源中的职称不在该列表中，请照实输出来源中的职称名称，不要强行归入列表。
6. 宁缺毋滥：若经过检索仍无法确认，或证据不足以排除同名教师、来源不可信，则输出空字符串，不要猜测或强行选择最接近的职称。
7. 最终只输出职称本身，不要输出解释、标点或其他文字；无法确认时输出空字符串。`, strings.Join(teacherTitleAllowedSuggestedTitles, "、"))

type teacherTitleMessage struct {
	Role       string                 `json:"role"`
	Content    string                 `json:"content,omitempty"`
	ToolCalls  []teacherTitleToolCall `json:"tool_calls,omitempty"`
	ToolCallID string                 `json:"tool_call_id,omitempty"`
}

type teacherTitleToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type teacherTitleChatResponse struct {
	Choices []struct {
		Message      teacherTitleMessage `json:"message"`
		FinishReason string              `json:"finish_reason"`
	} `json:"choices"`
	Error *teacherTitleAPIError `json:"error"`
}

type teacherTitleAPIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

type teacherTitleSearchResult struct {
	RerankScore float64 `json:"rerank_score"`
	Title       string  `json:"title"`
	URL         string  `json:"url"`
	Snippet     string  `json:"snippet"`
	Summary     string  `json:"summary"`
	Content     string  `json:"content"`
	SiteName    string  `json:"site_name"`
	Date        string  `json:"date"`
	Authority   int     `json:"authority"`
}

type teacherTitleSearchOutput struct {
	Title     string `json:"title,omitempty"`
	URL       string `json:"url,omitempty"`
	SiteName  string `json:"site_name,omitempty"`
	Date      string `json:"date,omitempty"`
	Snippet   string `json:"snippet,omitempty"`
	Summary   string `json:"summary,omitempty"`
	Content   string `json:"content,omitempty"`
	Authority int    `json:"authority,omitempty"`
}

// getTeacherTitle 通过 OpenAI 兼容的 Chat Completion 接口运行一个小型 Agent，
// 仅提供联网搜索与网页抓取两个工具，尽力查明指定教师在华东师范大学的职称。
//
// 返回值优先为 teacherTitleAllowedSuggestedTitles 中的一项，可信来源中的职称不在列表内时
// 原样返回；若无法确认或达到工具调用轮次上限仍没有可信职称则返回空字符串
// （宁缺毋滥，不强制给出结论）。
// error 仅表示参数缺失、接口调用失败等过程性错误。
func getTeacherTitle(teacherName string) (string, error) {
	teacherName = strings.TrimSpace(teacherName)
	if teacherName == "" {
		return "", fmt.Errorf("teacher name is empty")
	}
	if c == nil {
		return "", fmt.Errorf("config is not loaded")
	}
	apiKey := strings.TrimSpace(c.DsAPIKey)
	if apiKey == "" {
		return "", fmt.Errorf("dsAPIKey is required")
	}
	apiBase := strings.TrimSpace(c.DsAPIBase)
	if apiBase == "" {
		return "", fmt.Errorf("dsAPIBase is required")
	}

	chatURL, searchURL, fetchURL := teacherTitleEndpoints(apiBase)
	tools := teacherTitleToolDefinitions()
	messages := []teacherTitleMessage{
		{Role: "system", Content: teacherTitleSystemPrompt},
		{Role: "user", Content: fmt.Sprintf("请查明华东师范大学教师「%s」的职称。", teacherName)},
	}

	for round := 0; round < teacherTitleMaxToolRounds; round++ {
		log.Debug("Teacher title query for %q: chat round %d (messages=%d)", teacherName, round+1, len(messages))
		msg, err := teacherTitleChat(chatURL, apiKey, messages, tools)
		if err != nil {
			return "", err
		}

		if len(msg.ToolCalls) == 0 {
			log.Debug("Teacher title query for %q: round %d answer: %q", teacherName, round+1, teacherTitleTruncateRunes(msg.Content, 200))
			if title, ok := teacherTitleParseAnswer(msg.Content); ok {
				log.Info("Resolved teacher title for %q: %s", teacherName, title)
				return title, nil
			}
			if teacherTitleLooksUndetermined(msg.Content) {
				log.Warn("Teacher title for %q is undetermined", teacherName)
				return "", nil
			}
			log.Warn("Teacher title answer for %q was invalid, retrying: %s", teacherName, teacherTitleTruncateRunes(msg.Content, 200))
			// 模型给出了不规范的答案，追加提醒后继续
			messages = append(messages, msg)
			messages = append(messages, teacherTitleMessage{
				Role:    "user",
				Content: "请只输出职称本身（优先使用常见职称列表内的名称）；若能确认，不要输出解释或其他文字；若无法确认，只输出空字符串。",
			})
			continue
		}

		messages = append(messages, msg)
		for _, call := range msg.ToolCalls {
			log.Debug("Teacher title query for %q: round %d calls tool %s(%s)", teacherName, round+1, call.Function.Name,
				teacherTitleTruncateRunes(call.Function.Arguments, 300))
			result := teacherTitleRunTool(call, searchURL, fetchURL, apiKey, teacherName)
			messages = append(messages, teacherTitleMessage{
				Role:       "tool",
				ToolCallID: call.ID,
				Content:    result,
			})
		}
	}

	// 到达工具调用轮次上限仍没有可信职称，直接留空，不强制模型给出结论（宁缺毋滥）
	log.Warn("Teacher title query for %q reached max tool rounds (%d) without a trustworthy title, leaving empty", teacherName, teacherTitleMaxToolRounds)
	return "", nil
}

// teacherTitleEndpoints 根据 apiBase 推导 chat、search、fetch 三个接口地址。
// 支持 https://api.deepseek.com、https://api.deepseek.com/v1 等写法。
func teacherTitleEndpoints(apiBase string) (chatURL, searchURL, fetchURL string) {
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	base = strings.TrimSuffix(base, "/chat/completions")
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(strings.ToLower(base), "/v1") {
		return base + "/chat/completions", base + "/tools/search", base + "/tools/fetch"
	}
	return base + "/v1/chat/completions", base + "/v1/tools/search", base + "/v1/tools/fetch"
}

func teacherTitleToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "web_search",
				"description": "联网搜索网页，返回标题、链接、摘要等结构化结果。query 支持 site:example.com、-site:example.com、\"精确短语\"、lang:zh,en 等搜索语法。",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{
							"type":        "string",
							"description": "搜索词，1~128 个字符，支持搜索语法",
						},
						"count": map[string]any{
							"type":        "integer",
							"description": "返回结果条数，1~10，默认 5",
						},
						"need_content": map[string]any{
							"type":        "boolean",
							"description": "是否同时返回网页正文，默认 false；需要精读单个页面时优先使用 fetch_url",
						},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "fetch_url",
				"description": "抓取单个网页并以 Markdown 文本返回页面正文。",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"url": map[string]any{
							"type":        "string",
							"description": "要抓取的 HTTP/HTTPS 网页地址",
						},
					},
					"required": []string{"url"},
				},
			},
		},
	}
}

// teacherTitleChat 发起一次 Chat Completion 请求，返回助手消息。
// tools 为 nil 时禁用工具调用。
func teacherTitleChat(chatURL, apiKey string, messages []teacherTitleMessage, tools []map[string]any) (teacherTitleMessage, error) {
	body := map[string]any{
		"model":       teacherTitleAgentModel,
		"messages":    messages,
		"temperature": 0,
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}

	var resp teacherTitleChatResponse
	if err := teacherTitlePostJSON(chatURL, apiKey, body, &resp); err != nil {
		return teacherTitleMessage{}, fmt.Errorf("chat completion failed: %w", err)
	}
	if resp.Error != nil {
		return teacherTitleMessage{}, fmt.Errorf("chat completion error: %s", resp.Error.Message)
	}
	if len(resp.Choices) == 0 {
		return teacherTitleMessage{}, fmt.Errorf("chat completion returned no choices")
	}
	log.Debug("Teacher title chat response: finish_reason=%q, tool_calls=%d",
		resp.Choices[0].FinishReason, len(resp.Choices[0].Message.ToolCalls))
	return resp.Choices[0].Message, nil
}

// teacherTitleRunTool 执行模型发起的一次工具调用，返回给模型的 JSON 字符串。
func teacherTitleRunTool(call teacherTitleToolCall, searchURL, fetchURL, apiKey, teacherName string) string {
	switch call.Function.Name {
	case "web_search":
		var args struct {
			Query       string `json:"query"`
			Count       int    `json:"count"`
			NeedContent bool   `json:"need_content"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
			log.Warn("Invalid web_search arguments: %s", err)
			return teacherTitleErrorJSON(fmt.Errorf("invalid web_search arguments: %w", err))
		}
		query := strings.TrimSpace(args.Query)
		if query == "" {
			log.Warn("web_search called without query")
			return teacherTitleErrorJSON(fmt.Errorf("query is required"))
		}
		count := args.Count
		if count <= 0 {
			count = 5
		}
		if count > 10 {
			count = 10
		}
		oriQuestion := teacherTitleTruncateRunes(
			fmt.Sprintf("华东师范大学教师%s的职称", teacherName), 128,
		)
		reqBody := map[string]any{
			"query":        query,
			"count":        count,
			"ori_question": oriQuestion,
			"need_content": args.NeedContent,
		}

		var resp struct {
			Results []teacherTitleSearchResult `json:"results"`
		}
		if err := teacherTitlePostJSON(searchURL, apiKey, reqBody, &resp); err != nil {
			log.Error("Teacher title web_search failed: %s", err)
			return teacherTitleErrorJSON(err)
		}
		log.Debug("Teacher title web_search %q returned %d result(s): %s", query, len(resp.Results), describeSearchResults(resp.Results, 5))
		outputs := make([]teacherTitleSearchOutput, 0, len(resp.Results))
		for _, r := range resp.Results {
			item := teacherTitleSearchOutput{
				Title:     r.Title,
				URL:       r.URL,
				SiteName:  r.SiteName,
				Date:      r.Date,
				Snippet:   teacherTitleTruncateRunes(r.Snippet, 400),
				Summary:   teacherTitleTruncateRunes(r.Summary, 800),
				Authority: r.Authority,
			}
			if args.NeedContent {
				item.Content = teacherTitleTruncateRunes(r.Content, 4000)
			}
			outputs = append(outputs, item)
		}
		data, err := json.Marshal(map[string]any{"results": outputs})
		if err != nil {
			return teacherTitleErrorJSON(err)
		}
		return string(data)

	case "fetch_url":
		var args struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
			log.Warn("Invalid fetch_url arguments: %s", err)
			return teacherTitleErrorJSON(fmt.Errorf("invalid fetch_url arguments: %w", err))
		}
		url := strings.TrimSpace(args.URL)
		lower := strings.ToLower(url)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			log.Warn("fetch_url called with invalid url %q", url)
			return teacherTitleErrorJSON(fmt.Errorf("url must be http or https"))
		}

		var resp struct {
			Title   string `json:"title"`
			Content string `json:"content"`
		}
		if err := teacherTitlePostJSON(fetchURL, apiKey, map[string]any{"url": url}, &resp); err != nil {
			log.Error("Teacher title fetch_url %q failed: %s", url, err)
			return teacherTitleErrorJSON(err)
		}
		log.Debug("Teacher title fetch_url %q succeeded (%d chars)", url, utf8.RuneCountInString(resp.Content))
		data, err := json.Marshal(map[string]any{
			"title":   resp.Title,
			"content": teacherTitleTruncateRunes(resp.Content, teacherTitleFetchMaxRunes),
		})
		if err != nil {
			return teacherTitleErrorJSON(err)
		}
		return string(data)

	default:
		log.Warn("Teacher title agent called unknown tool %q", call.Function.Name)
		return teacherTitleErrorJSON(fmt.Errorf("unknown tool %q", call.Function.Name))
	}
}

// describeSearchResults 拼接至多 max 条搜索结果的标题与链接，用于 debug 日志
func describeSearchResults(results []teacherTitleSearchResult, max int) string {
	if len(results) == 0 {
		return "无"
	}
	limit := len(results)
	if limit > max {
		limit = max
	}
	parts := make([]string, 0, limit)
	for _, r := range results[:limit] {
		parts = append(parts, fmt.Sprintf("%s (%s)", strings.TrimSpace(r.Title), strings.TrimSpace(r.URL)))
	}
	text := strings.Join(parts, "; ")
	if len(results) > limit {
		text += fmt.Sprintf("; ...（其余 %d 条省略）", len(results)-limit)
	}
	return text
}

func teacherTitleErrorJSON(err error) string {
	data, _ := json.Marshal(map[string]any{"error": err.Error()})
	return string(data)
}

// teacherTitlePostJSON 发送 JSON POST 请求，对 408/429/5xx 做有限次重试。
func teacherTitlePostJSON(url, apiKey string, body any, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal request: %w", err)
	}

	var lastErr error
	for attempt := 1; attempt <= teacherTitleMaxRetry; attempt++ {
		req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("Content-Type", "application/json")

		resp, err := teacherTitleHTTPClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("request %s: %w", url, err)
			if attempt < teacherTitleMaxRetry {
				log.Warn("Request %s failed (attempt %d/%d): %s, retrying", url, attempt, teacherTitleMaxRetry, err)
				time.Sleep(time.Duration(attempt) * time.Second)
				continue
			}
			return lastErr
		}

		data, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("read response: %w", readErr)
			if attempt < teacherTitleMaxRetry {
				log.Warn("Failed to read response from %s (attempt %d/%d): %s, retrying", url, attempt, teacherTitleMaxRetry, readErr)
				time.Sleep(time.Duration(attempt) * time.Second)
				continue
			}
			return lastErr
		}

		if resp.StatusCode == http.StatusOK {
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("decode response from %s: %w (body: %s)", url, err, teacherTitleTruncateRunes(string(data), 500))
			}
			return nil
		}

		lastErr = fmt.Errorf("http %d from %s: %s", resp.StatusCode, url, teacherTitleExtractAPIError(data))
		if teacherTitleRetryableStatus(resp.StatusCode) && attempt < teacherTitleMaxRetry {
			log.Warn("Request %s got retryable status %d (attempt %d/%d), retrying", url, resp.StatusCode, attempt, teacherTitleMaxRetry)
			time.Sleep(time.Duration(attempt) * time.Second)
			continue
		}
		return lastErr
	}
	return lastErr
}

func teacherTitleRetryableStatus(code int) bool {
	return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500
}

func teacherTitleExtractAPIError(data []byte) string {
	var wrap struct {
		Error *teacherTitleAPIError `json:"error"`
	}
	if err := json.Unmarshal(data, &wrap); err == nil && wrap.Error != nil && wrap.Error.Message != "" {
		return wrap.Error.Message
	}
	if msg := strings.TrimSpace(string(data)); msg != "" {
		return teacherTitleTruncateRunes(msg, 300)
	}
	return "empty response body"
}

// teacherTitleStripCodeFence 去掉模型回答外层的 Markdown 代码围栏（如 ```json ... ```）。
func teacherTitleStripCodeFence(content string) string {
	cleaned := strings.TrimSpace(content)
	if !strings.HasPrefix(cleaned, "```") {
		return cleaned
	}
	lines := strings.Split(cleaned, "\n")
	if len(lines) < 2 {
		return cleaned
	}
	lines = lines[1:]
	lastIdx := len(lines) - 1
	if strings.HasSuffix(strings.TrimSpace(lines[lastIdx]), "```") {
		lines[lastIdx] = strings.TrimSuffix(lines[lastIdx], "```")
	}
	return strings.Join(lines, "\n")
}

// teacherTitleParseAnswer 从模型最终回答中解析职称，成功时返回职称字符串与 true。
// 职称不限定于 teacherTitleAllowedSuggestedTitles，但必须是简短的职称名称而非解释性文字。
func teacherTitleParseAnswer(content string) (string, bool) {
	// 先去掉 Markdown 代码围栏（如 ```json ... ```），再去除首尾引号等包裹字符
	cleaned := strings.TrimSpace(teacherTitleStripCodeFence(content))
	cleaned = strings.Trim(cleaned, "`\"'“”‘’ \n\r\t")
	if cleaned == "" || strings.EqualFold(cleaned, "null") {
		return "", false
	}

	// 优先解析 JSON，例如 {"title":"教授"}
	var obj struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(cleaned), &obj); err == nil {
		if title, ok := teacherTitleNormalizeTitle(obj.Title); ok {
			return title, true
		}
	}

	if title, ok := teacherTitleNormalizeTitle(cleaned); ok {
		return title, true
	}

	// 按行查找，兼容「职称：教授」等写法
	for _, line := range strings.Split(cleaned, "\n") {
		candidate := strings.TrimSpace(line)
		candidate = strings.TrimLeft(candidate, "-*# ")
		for _, prefix := range []string{"最终结论：", "最终结论:", "职称：", "职称:", "答案：", "答案:", "title:", "Title:", "title：", "Title："} {
			candidate = strings.TrimPrefix(candidate, prefix)
		}
		candidate = strings.TrimSpace(candidate)
		candidate = strings.Trim(candidate, "\"“”'`*。.，,；;")
		if title, ok := teacherTitleNormalizeTitle(candidate); ok {
			return title, true
		}
	}
	return "", false
}

func teacherTitleNormalizeTitle(s string) (string, bool) {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"“”'`*。.，,；;")
	if s == "" || strings.EqualFold(s, "null") {
		return "", false
	}
	if teacherTitleLooksUndetermined(s) {
		return "", false
	}
	if utf8.RuneCountInString(s) > 20 {
		return "", false
	}
	if strings.ContainsAny(s, "\n\r\t，。；：、,;:") {
		return "", false
	}
	for _, kw := range []string{"该教师", "这位", "根据", "官网", "信息显示", "任职于", "担任"} {
		if strings.Contains(s, kw) {
			return "", false
		}
	}
	return s, true
}

// teacherTitleLooksUndetermined 判断模型回答是否表示无法确认。
func teacherTitleLooksUndetermined(content string) bool {
	cleaned := strings.TrimSpace(content)
	cleaned = strings.Trim(cleaned, "`\"'“”‘’*。. \n\r\t")
	if cleaned == "" || strings.EqualFold(cleaned, "null") {
		return true
	}
	for _, kw := range []string{"无法确定", "无法确认", "无法查明", "未找到", "找不到", "查不到", "不确定", "未知", "无相关信息", "没有相关信息"} {
		if strings.Contains(cleaned, kw) {
			return true
		}
	}
	return false
}

func teacherTitleTruncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max]) + "…"
}
