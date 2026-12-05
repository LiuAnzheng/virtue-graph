package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	openai "github.com/sashabaranov/go-openai"

	"github.com/LiuAnzheng/virtue-graph/internal/config"
)

const temperature = 0.01

type Client struct {
	api   *openai.Client
	model string
}

func New(cfg config.LLMConfig) (*Client, error) {
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("llm api_key 为空")
	}
	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("llm base_url 为空")
	}
	if cfg.Model == "" {
		return nil, fmt.Errorf("llm model 为空")
	}
	apiCfg := openai.DefaultConfig(cfg.APIKey)
	apiCfg.BaseURL = cfg.BaseURL
	return &Client{api: openai.NewClientWithConfig(apiCfg), model: cfg.Model}, nil
}

func (c *Client) Model() string { return c.model }

func (c *Client) Chat(ctx context.Context, system, user string) (string, error) {
	var messages []openai.ChatCompletionMessage
	if system != "" {
		messages = append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleSystem, Content: system})
	}
	messages = append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: user})
	return c.chat(ctx, messages)
}

func (c *Client) ChatJSON(ctx context.Context, system, user string, out any) error {
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleSystem, Content: system + "\n只输出 JSON, 不要输出代码块、解释或其他文字。"},
		{Role: openai.ChatMessageRoleUser, Content: user},
	}
	var lastErr error
	for range 2 {
		text, err := c.chat(ctx, messages)
		if err != nil {
			return err
		}
		if lastErr = json.Unmarshal([]byte(extractJSON(text)), out); lastErr == nil {
			return nil
		}

		messages = append(messages,
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: text},
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: "上面的输出不是合法的 JSON, 请重新输出"},
		)
	}
	return fmt.Errorf("llm 两次都没有输出合法 JSON: %w", lastErr)
}

func (c *Client) chat(ctx context.Context, messages []openai.ChatCompletionMessage) (string, error) {
	resp, err := c.api.CreateChatCompletion(ctx, openai.ChatCompletionRequest{
		Model:       c.model,
		Messages:    messages,
		Temperature: temperature,
	})
	if err != nil {
		return "", fmt.Errorf("调用 llm 接口失败: %w", err)
	}
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("llm 没有返回内容")
	}
	return resp.Choices[0].Message.Content, nil
}

func extractJSON(s string) string {
	start := strings.IndexAny(s, "[{")
	end := strings.LastIndexAny(s, "]}")
	if start < 0 || end < start {
		return s
	}
	return s[start : end+1]
}
