package main

import (
	"fmt"
	"strings"

	httputils "github.com/Hacinsl/httpUtils"
)

type webSearchResult struct {
	RerankScore float64 `json:"rerank_score,omitempty"`
	Title       string  `json:"title,omitempty"`
	URL         string  `json:"url,omitempty"`
	Snippet     string  `json:"snippet,omitempty"`
	Summary     string  `json:"summary,omitempty"`
	Content     string  `json:"content,omitempty"`
	SiteName    string  `json:"site_name,omitempty"`
	Date        string  `json:"date,omitempty"`
	Authority   int     `json:"authority,omitempty"`
}

type webSearchResponse struct {
	Results []webSearchResult `json:"results"`
}

type webFetchResponse struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}

// WebSearchClient 封装联网搜索与网页抓取接口（当前实现对应 DeepSeek 的 tools 接口）。
type WebSearchClient struct {
	cfg *Config
}

// NewWebSearchClient 创建联网搜索客户端。
func NewWebSearchClient(cfg *Config) *WebSearchClient {
	return &WebSearchClient{cfg: cfg}
}

func (c *WebSearchClient) webToolEndpoints() (apiKey, searchURL, fetchURL string, err error) {
	if c == nil {
		return "", "", "", fmt.Errorf("config is not loaded")
	}
	apiKey, base, err := c.cfg.versionedAPIBase()
	if err != nil {
		return "", "", "", err
	}
	return apiKey, base + "/tools/search", base + "/tools/fetch", nil
}

func webToolHeaders(apiKey string) *map[string]string {
	headers := map[string]string{
		"Authorization": "Bearer " + apiKey,
		"Content-Type":  "application/json",
	}
	return &headers
}

// WebSearch 调用联网搜索接口。
func (c *WebSearchClient) WebSearch(query string, count int, needContent bool, oriQuestion string) ([]webSearchResult, error) {
	apiKey, searchURL, _, err := c.webToolEndpoints()
	if err != nil {
		return nil, err
	}
	reqBody := map[string]any{
		"query":        query,
		"count":        count,
		"ori_question": oriQuestion,
		"need_content": needContent,
	}
	resp, err := httputils.PostJSON[webSearchResponse](searchURL, reqBody, nil, webToolHeaders(apiKey))
	if err != nil {
		return nil, fmt.Errorf("web search request: %w", err)
	}
	return resp.Results, nil
}

// FetchURL 调用网页抓取接口，返回标题与 Markdown 正文。
func (c *WebSearchClient) FetchURL(targetURL string) (title, content string, err error) {
	apiKey, _, fetchURL, err := c.webToolEndpoints()
	if err != nil {
		return "", "", err
	}
	resp, err := httputils.PostJSON[webFetchResponse](fetchURL, map[string]any{"url": targetURL}, nil, webToolHeaders(apiKey))
	if err != nil {
		return "", "", fmt.Errorf("fetch url request: %w", err)
	}
	return resp.Title, resp.Content, nil
}

// describeSearchResults 拼接至多 max 条搜索结果的标题与链接，用于 debug 日志
func describeSearchResults(results []webSearchResult, max int) string {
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
