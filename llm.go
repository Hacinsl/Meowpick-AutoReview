package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Hacinsl/Meowpick-AutoReview/log"
	openai "github.com/sashabaranov/go-openai"
)

const (
	// llmDefaultModel 调用 OpenAI 兼容 Chat Completion 接口时使用的模型
	llmDefaultModel = "deepseek-chat"
	// llmHTTPTimeout LLM 请求超时时间
	llmHTTPTimeout = 90 * time.Second
	// llmMaxRetry 网络/限流错误时的最大尝试次数
	llmMaxRetry = 3
	// llmNearZeroTemperature go-openai 的 Temperature 带 omitempty，无法显式发送 0，
	// 使用极小非零值近似 temperature=0，保持输出稳定。
	llmNearZeroTemperature = 1e-6
)

type teacherTitleMessage = openai.ChatCompletionMessage
type teacherTitleToolCall = openai.ToolCall
type teacherTitleTool = openai.Tool
type teacherTitleFunctionDefinition = openai.FunctionDefinition

// LLMClient 封装 OpenAI 兼容的 Chat Completion 接口。
type LLMClient struct {
	cfg        *Config
	model      string
	httpClient *http.Client
	maxRetry   int
}

// NewLLMClient 创建 OpenAI 兼容聊天客户端。
func NewLLMClient(cfg *Config) *LLMClient {
	return &LLMClient{
		cfg:        cfg,
		model:      llmDefaultModel,
		httpClient: &http.Client{Timeout: llmHTTPTimeout},
		maxRetry:   llmMaxRetry,
	}
}

func (c *LLMClient) newOpenAIClient() (*openai.Client, error) {
	if c == nil {
		return nil, fmt.Errorf("config is not loaded")
	}
	apiKey, base, err := c.cfg.versionedAPIBase()
	if err != nil {
		return nil, err
	}
	clientCfg := openai.DefaultConfig(apiKey)
	clientCfg.BaseURL = base
	clientCfg.HTTPClient = c.httpClient
	return openai.NewClientWithConfig(clientCfg), nil
}

// Chat 发起一次 Chat Completion 请求，返回助手消息。tools 为 nil 时禁用工具调用。
func (c *LLMClient) Chat(messages []teacherTitleMessage, tools []teacherTitleTool) (teacherTitleMessage, error) {
	client, err := c.newOpenAIClient()
	if err != nil {
		return teacherTitleMessage{}, err
	}

	req := openai.ChatCompletionRequest{
		Model:       c.model,
		Messages:    messages,
		Temperature: llmNearZeroTemperature,
	}
	if len(tools) > 0 {
		req.Tools = tools
		req.ToolChoice = "auto"
	}

	maxRetry := c.maxRetry
	if maxRetry <= 0 {
		maxRetry = llmMaxRetry
	}
	var resp openai.ChatCompletionResponse
	for attempt := 1; attempt <= maxRetry; attempt++ {
		resp, err = client.CreateChatCompletion(context.Background(), req)
		if err == nil {
			break
		}
		if !llmRetryableError(err) || attempt >= maxRetry {
			return teacherTitleMessage{}, fmt.Errorf("chat completion failed: %w", err)
		}
		log.Warn("Chat completion failed (attempt %d/%d): %s, retrying", attempt, maxRetry, err)
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	if len(resp.Choices) == 0 {
		return teacherTitleMessage{}, fmt.Errorf("chat completion returned no choices")
	}
	log.Debug("Teacher title chat response: finish_reason=%q, tool_calls=%d",
		resp.Choices[0].FinishReason, len(resp.Choices[0].Message.ToolCalls))
	return resp.Choices[0].Message, nil
}

func llmRetryableError(err error) bool {
	var apiErr *openai.APIError
	if errors.As(err, &apiErr) {
		return llmRetryableStatus(apiErr.HTTPStatusCode)
	}
	var reqErr *openai.RequestError
	if errors.As(err, &reqErr) && reqErr.HTTPStatusCode > 0 {
		return llmRetryableStatus(reqErr.HTTPStatusCode)
	}
	return true
}

func llmRetryableStatus(code int) bool {
	return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500
}
