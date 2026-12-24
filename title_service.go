package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
)

const (
	// teacherTitleMaxToolRounds 允许模型调用联网工具的最大轮次
	teacherTitleMaxToolRounds = 8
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

const teacherNameCleanSystemPrompt = `你是华东师范大学教师姓名清洗助手，负责把误写进教师姓名里的职称、职务、头衔等后缀剥离出来。

输入是一个教师姓名，例如「袁龙图讲师」「张心雨 准聘副教授」。职称种类繁多且由用户自定义，不要依赖固定列表。

要求：
1. 只删除姓名末尾误写的后缀（包括其前后可能存在的空格、括号等），得到纯姓名；不得改动姓名本身的任何字。
2. 若输入中没有后缀，原样返回姓名。
3. 只输出 JSON 对象，格式为 {"name":"清洗后的姓名","title":"被删除的后缀"}；没有后缀时 title 为空字符串。
4. 不要输出解释、Markdown 代码围栏或其他文字。`

var teacherTitleSystemPrompt = fmt.Sprintf(`你是华东师范大学教师信息调研助手，负责查明指定教师在华东师范大学担任的职称。

你可以使用以下工具：
- web_search：联网搜索网页，返回标题、链接、摘要等内容
- fetch_url：抓取指定网页的 Markdown 正文

工作要求：
1. 只能依据工具返回的真实网页内容作答，禁止凭记忆猜测。
2. 优先搜索华东师范大学官网域名（可在 query 中使用 site:ecnu.edu.cn），例如院系师资队伍页面、教师个人主页、学校新闻等。
3. 学校存在不同学院的重名教师（例如软件工程学院与化学学院都有「张敏」老师）。用户可能会一并提供所授课程名称与开课院系，但这些信息仅供参考，不能视为教师真实归属单位的定论：教师可能跨院系开课或挂靠其他单位，其所在学院与开课院系不一致是正常现象。你可以在搜索词中加入开课院系或课程名称作为辅助线索（例如「华东师范大学 开课院系 姓名 职称」），并优先查看相关院系的师资队伍页面，但不要因为教师所在单位与开课院系不同就直接排除该候选人或否定相关证据。
4. 注意区分同名教师，必须确认网页中的姓名、所在单位与华东师范大学的这位教师一致。当存在多个同名候选人且开课院系、课程信息指向不一，或开课院系与候选人所在单位不同时，应进一步检索核实，结合多种线索（如官网师资页面、课程相关新闻、研究方向等）综合判断。
5. 只有在可信来源（华东师范大学官网页面或权威官方渠道）中明确写明该教师姓名、所在单位与职称时，才可确认职称；不得凭常识、推断、同名信息或模糊表述猜测。
6. 最终职称优先选用以下常见职称名称（若来源中的职称与此不同但表述等价，可选择更规范的写法）：%s；若来源中的职称不在该列表中，请照实输出来源中的职称名称，不要强行归入列表。
7. 宁缺毋滥：若经过检索仍无法确认，或证据不足以区分同名教师、来源不可信，则输出空字符串，不要猜测或强行选择最接近的职称。
8. 最终只输出职称本身，不要输出解释、标点或其他文字；无法确认时输出空字符串。`, strings.Join(teacherTitleAllowedSuggestedTitles, "、"))

// teacherTitleUserMessage 组装发给大模型的提问，附带课程名称与开课院系以区分同名教师。
func teacherTitleUserMessage(teacherName, courseName, department string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "请查明华东师范大学教师「%s」的职称。", teacherName)
	if courseName != "" || department != "" {
		b.WriteString("\n辅助信息（用于区分同名教师）：")
		if department != "" {
			fmt.Fprintf(&b, "\n- 开课院系：%s", department)
		}
		if courseName != "" {
			fmt.Fprintf(&b, "\n- 所授课程：%s", courseName)
		}
		b.WriteString("\n以上信息仅供参考，仅用于辅助区分同名教师：教师可能跨院系开课，所在学院与开课院系不一致也属正常，请勿仅凭此直接排除候选人。")
	}
	return b.String()
}

// TeacherTitleService 提供教师姓名职称清洗与教师职称联网调研能力。
type TeacherTitleService struct {
	llm           *LLMClient
	web           *WebSearchClient
	maxToolRounds int
}

// NewTeacherTitleService 创建教师职称服务。
func NewTeacherTitleService(cfg *Config) *TeacherTitleService {
	return &TeacherTitleService{
		llm:           NewLLMClient(cfg),
		web:           NewWebSearchClient(cfg),
		maxToolRounds: teacherTitleMaxToolRounds,
	}
}

// CleanName 调用大模型完成职称清洗：把误写进教师姓名的职称后缀剥离出来，
// 如「袁龙图讲师」->「袁龙图」和「讲师」。只发起一次不带工具的单轮 Chat Completion 请求。
// 姓名本身没有变化时 title 为空字符串。
func (s *TeacherTitleService) CleanName(teacherName string) (cleanName, title string, err error) {
	teacherName = strings.TrimSpace(teacherName)
	if teacherName == "" {
		return "", "", nil
	}
	if s == nil || s.llm == nil {
		return "", "", fmt.Errorf("config is not loaded")
	}

	messages := []teacherTitleMessage{
		{Role: "system", Content: teacherNameCleanSystemPrompt},
		{Role: "user", Content: teacherName},
	}
	log.Debug("Cleaning teacher name %q with single-turn chat", teacherName)
	msg, err := s.llm.Chat(messages, nil)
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

// ResolveTitle 通过 OpenAI 兼容的 Chat Completion 接口运行一个小型 Agent，
// 仅提供联网搜索与网页抓取两个工具，尽力查明指定教师在华东师范大学的职称。
// 查询上下文中可附带课程名称与开课院系，用于排除不同学院的重名教师干扰。
//
// 返回值优先为 teacherTitleAllowedSuggestedTitles 中的一项，可信来源中的职称不在列表内时
// 原样返回；若无法确认或达到工具调用轮次上限仍没有可信职称则返回空字符串
// （宁缺毋滥，不强制给出结论）。
// error 仅表示参数缺失、接口调用失败等过程性错误。
func (s *TeacherTitleService) ResolveTitle(teacherName, courseName, department string) (string, error) {
	teacherName = strings.TrimSpace(teacherName)
	courseName = strings.TrimSpace(courseName)
	department = strings.TrimSpace(department)
	if teacherName == "" {
		return "", fmt.Errorf("teacher name is empty")
	}
	if s == nil || s.llm == nil || s.web == nil {
		return "", fmt.Errorf("config is not loaded")
	}

	oriQuestion := fmt.Sprintf("华东师范大学教师%s的职称", teacherName)
	if department != "" {
		oriQuestion = fmt.Sprintf("华东师范大学%s教师%s的职称", department, teacherName)
	}
	oriQuestion = teacherTitleTruncateRunes(oriQuestion, 128)

	tools := teacherTitleToolDefinitions()
	messages := []teacherTitleMessage{
		{Role: "system", Content: teacherTitleSystemPrompt},
		{Role: "user", Content: teacherTitleUserMessage(teacherName, courseName, department)},
	}

	maxToolRounds := s.maxToolRounds
	if maxToolRounds <= 0 {
		maxToolRounds = teacherTitleMaxToolRounds
	}
	for round := 0; round < maxToolRounds; round++ {
		log.Debug("Teacher title query for %q: chat round %d (messages=%d)", teacherName, round+1, len(messages))
		msg, err := s.llm.Chat(messages, tools)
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
			result := s.runTool(call, oriQuestion)
			messages = append(messages, teacherTitleMessage{
				Role:       "tool",
				ToolCallID: call.ID,
				Content:    result,
			})
		}
	}

	// 到达工具调用轮次上限仍没有可信职称，直接留空，不强制模型给出结论（宁缺毋滥）
	log.Warn("Teacher title query for %q reached max tool rounds (%d) without a trustworthy title, leaving empty", teacherName, maxToolRounds)
	return "", nil
}

func teacherTitleToolDefinitions() []teacherTitleTool {
	return []teacherTitleTool{
		{
			Type: "function",
			Function: &teacherTitleFunctionDefinition{
				Name:        "web_search",
				Description: "联网搜索网页，返回标题、链接、摘要等结构化结果。query 支持 site:example.com、-site:example.com、\"精确短语\"、lang:zh,en 等搜索语法。",
				Parameters: map[string]any{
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
			Type: "function",
			Function: &teacherTitleFunctionDefinition{
				Name:        "fetch_url",
				Description: "抓取单个网页并以 Markdown 文本返回页面正文。",
				Parameters: map[string]any{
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

// runTool 执行模型发起的一次工具调用，返回给模型的 JSON 字符串。
func (s *TeacherTitleService) runTool(call teacherTitleToolCall, oriQuestion string) string {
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
		searchQuery := strings.TrimSpace(args.Query)
		if searchQuery == "" {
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
		results, err := s.web.WebSearch(searchQuery, count, args.NeedContent, oriQuestion)
		if err != nil {
			log.Error("Teacher title web_search failed: %s", err)
			return teacherTitleErrorJSON(err)
		}
		log.Debug("Teacher title web_search %q returned %d result(s): %s", searchQuery, len(results), describeSearchResults(results, 5))
		outputs := make([]webSearchResult, 0, len(results))
		for _, r := range results {
			item := webSearchResult{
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
		targetURL := strings.TrimSpace(args.URL)
		lower := strings.ToLower(targetURL)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			log.Warn("fetch_url called with invalid url %q", targetURL)
			return teacherTitleErrorJSON(fmt.Errorf("url must be http or https"))
		}

		title, content, err := s.web.FetchURL(targetURL)
		if err != nil {
			log.Error("Teacher title fetch_url %q failed: %s", targetURL, err)
			return teacherTitleErrorJSON(err)
		}
		log.Debug("Teacher title fetch_url %q succeeded (%d chars)", targetURL, utf8.RuneCountInString(content))
		data, err := json.Marshal(map[string]any{
			"title":   title,
			"content": teacherTitleTruncateRunes(content, teacherTitleFetchMaxRunes),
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

func teacherTitleErrorJSON(err error) string {
	data, _ := json.Marshal(map[string]any{"error": err.Error()})
	return string(data)
}

func teacherTitleTruncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max]) + "…"
}
