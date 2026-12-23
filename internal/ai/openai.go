package ai

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

type OpenAIEmbedder struct {
	apiKey  string
	baseURL string
	model   string
	dims    int
	client  *http.Client
}

func NewOpenAIEmbedder(apiKey, baseURL, model string, dims int) *OpenAIEmbedder {
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	if model == "" {
		model = "text-embedding-3-small"
	}
	if dims <= 0 {
		dims = 1536
	}
	return &OpenAIEmbedder{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		model:   model,
		dims:    dims,
		client:  defaultHTTPClient(),
	}
}

func (o *OpenAIEmbedder) Provider() string { return "openai" }
func (o *OpenAIEmbedder) Model() string    { return o.model }
func (o *OpenAIEmbedder) Dims() int        { return o.dims }

func (o *OpenAIEmbedder) Embed(ctx context.Context, texts []string, _ string) ([][]float32, int, error) {
	if len(texts) == 0 {
		return nil, 0, nil
	}
	reqBody := map[string]any{
		"model": o.model,
		"input": texts,
	}
	if o.dims > 0 && strings.HasPrefix(o.model, "text-embedding-3") {
		reqBody["dimensions"] = o.dims
	}

	var resp struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}

	headers := map[string]string{"Authorization": "Bearer " + o.apiKey}
	if err := postJSON(ctx, o.client, o.baseURL+"/v1/embeddings", headers, reqBody, &resp); err != nil {
		return nil, 0, fmt.Errorf("openai embed (%s): %w", o.model, err)
	}
	if len(resp.Data) != len(texts) {
		return nil, 0, fmt.Errorf("openai embed: got %d embeddings for %d inputs", len(resp.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	for _, d := range resp.Data {
		if d.Index < 0 || d.Index >= len(out) {
			return nil, 0, fmt.Errorf("openai embed: out-of-range index %d", d.Index)
		}
		out[d.Index] = d.Embedding
	}
	tokens := resp.Usage.TotalTokens
	if tokens == 0 {
		tokens = estimateTokens(texts...)
	}
	return out, tokens, nil
}

type OpenAISummarizer struct {
	apiKey  string
	baseURL string
	model   string
	client  *http.Client
}

func NewOpenAISummarizer(apiKey, baseURL, model string) *OpenAISummarizer {
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	if model == "" {
		model = "gpt-4o-mini"
	}
	return &OpenAISummarizer{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		model:   model,
		client:  defaultHTTPClient(),
	}
}

func (o *OpenAISummarizer) Provider() string { return "openai" }
func (o *OpenAISummarizer) Model() string    { return o.model }

func (o *OpenAISummarizer) Summarize(ctx context.Context, systemPrompt, userPrompt string) (string, int, error) {
	var msgs []map[string]string
	if strings.TrimSpace(systemPrompt) != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": systemPrompt})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": userPrompt})

	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}

	headers := map[string]string{"Authorization": "Bearer " + o.apiKey}
	reqBody := map[string]any{"model": o.model, "messages": msgs}
	if err := postJSON(ctx, o.client, o.baseURL+"/v1/chat/completions", headers, reqBody, &resp); err != nil {
		return "", 0, fmt.Errorf("openai summarize (%s): %w", o.model, err)
	}
	if len(resp.Choices) == 0 {
		return "", 0, fmt.Errorf("openai summarize: empty choices")
	}
	text := strings.TrimSpace(resp.Choices[0].Message.Content)
	tokens := resp.Usage.TotalTokens
	if tokens == 0 {
		tokens = estimateTokens(systemPrompt, userPrompt, text)
	}
	return text, tokens, nil
}
