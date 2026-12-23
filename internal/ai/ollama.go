package ai

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

type OllamaEmbedder struct {
	host   string
	model  string
	dims   int
	client *http.Client
}

func NewOllamaEmbedder(host, model string, dims int) *OllamaEmbedder {
	if host == "" {
		host = "http://localhost:11434"
	}
	if model == "" {
		model = "nomic-embed-text"
	}
	if dims <= 0 {
		dims = 768
	}
	return &OllamaEmbedder{
		host:   strings.TrimRight(host, "/"),
		model:  model,
		dims:   dims,
		client: defaultHTTPClient(),
	}
}

func (o *OllamaEmbedder) Provider() string { return "ollama" }
func (o *OllamaEmbedder) Model() string    { return o.model }
func (o *OllamaEmbedder) Dims() int        { return o.dims }

func (o *OllamaEmbedder) Embed(ctx context.Context, texts []string, _ string) ([][]float32, int, error) {
	if len(texts) == 0 {
		return nil, 0, nil
	}
	var resp struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	reqBody := map[string]any{"model": o.model, "input": texts}
	if err := postJSON(ctx, o.client, o.host+"/api/embed", nil, reqBody, &resp); err != nil {
		return nil, 0, fmt.Errorf("ollama embed (%s): %w", o.model, err)
	}
	if len(resp.Embeddings) != len(texts) {
		return nil, 0, fmt.Errorf("ollama embed: got %d embeddings for %d inputs", len(resp.Embeddings), len(texts))
	}
	if len(resp.Embeddings[0]) > 0 {
		o.dims = len(resp.Embeddings[0])
	}
	return resp.Embeddings, estimateTokens(texts...), nil
}

type OllamaSummarizer struct {
	host   string
	model  string
	client *http.Client
}

func NewOllamaSummarizer(host, model string) *OllamaSummarizer {
	if host == "" {
		host = "http://localhost:11434"
	}
	if model == "" {
		model = "qwen2.5-coder:7b"
	}
	return &OllamaSummarizer{
		host:   strings.TrimRight(host, "/"),
		model:  model,
		client: defaultHTTPClient(),
	}
}

func (o *OllamaSummarizer) Provider() string { return "ollama" }
func (o *OllamaSummarizer) Model() string    { return o.model }

func (o *OllamaSummarizer) Summarize(ctx context.Context, systemPrompt, userPrompt string) (string, int, error) {
	var msgs []map[string]string
	if strings.TrimSpace(systemPrompt) != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": systemPrompt})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": userPrompt})

	var resp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		PromptEvalCount int `json:"prompt_eval_count"`
		EvalCount       int `json:"eval_count"`
	}
	reqBody := map[string]any{"model": o.model, "messages": msgs, "stream": false}
	if err := postJSON(ctx, o.client, o.host+"/api/chat", nil, reqBody, &resp); err != nil {
		return "", 0, fmt.Errorf("ollama summarize (%s): %w", o.model, err)
	}
	text := strings.TrimSpace(resp.Message.Content)
	tokens := 0
	if resp.PromptEvalCount >= 0 && resp.EvalCount >= 0 {
		tokens = resp.PromptEvalCount + resp.EvalCount
	}
	if tokens <= 0 {
		tokens = estimateTokens(systemPrompt, userPrompt, text)
	}
	return text, tokens, nil
}
