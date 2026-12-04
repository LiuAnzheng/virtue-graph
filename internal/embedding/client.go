package embedding

import (
	"context"
	"fmt"

	openai "github.com/sashabaranov/go-openai"

	"github.com/LiuAnzheng/virtue-graph-build/internal/config"
)

type Client struct {
	api   *openai.Client
	model string
}

func New(cfg config.EmbeddingConfig) (*Client, error) {
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("embedding api_key 为空")
	}
	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("embedding base_url 为空")
	}
	if cfg.Model == "" {
		return nil, fmt.Errorf("embedding model 为空")
	}
	apiCfg := openai.DefaultConfig(cfg.APIKey)
	apiCfg.BaseURL = cfg.BaseURL
	return &Client{api: openai.NewClientWithConfig(apiCfg), model: cfg.Model}, nil
}

func (c *Client) Model() string { return c.model }

func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	const batchSize = 25
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += batchSize {
		end := min(start+batchSize, len(texts))
		resp, err := c.api.CreateEmbeddings(ctx, openai.EmbeddingRequest{
			Model: openai.EmbeddingModel(c.model),
			Input: texts[start:end],
		})
		if err != nil {
			return nil, fmt.Errorf("调用 embedding 接口失败 (批次 %d-%d): %w", start, end, err)
		}
		for _, d := range resp.Data {
			out = append(out, d.Embedding)
		}
	}
	return out, nil
}
