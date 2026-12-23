package ai

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

const defaultGeminiBaseURL = "https://generativelanguage.googleapis.com"

type GeminiEmbedder struct {
	apiKey  string
	model   string
	dims    int
	baseURL string
	client  *http.Client
}

func NewGeminiEmbedder(apiKey, model string, dims int, baseURL string) *GeminiEmbedder {
	if baseURL == "" {
		baseURL = defaultGeminiBaseURL
	}
	if model == "" {
		model = "gemini-embedding-2"
	}
	if dims <= 0 {
		dims = 1536
	}
	return &GeminiEmbedder{
		apiKey:  apiKey,
		model:   strings.TrimPrefix(model, "models/"),
		dims:    dims,
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  defaultHTTPClient(),
	}
}

func (g *GeminiEmbedder) Provider() string { return "gemini" }
func (g *GeminiEmbedder) Model() string    { return g.model }
func (g *GeminiEmbedder) Dims() int        { return g.dims }

func (g *GeminiEmbedder) Embed(ctx context.Context, texts []string, task string) ([][]float32, int, error) {
	if len(texts) == 0 {
		return nil, 0, nil
	}
	taskType := "RETRIEVAL_DOCUMENT"
	if task == TaskQuery {
		taskType = "RETRIEVAL_QUERY"
	}

	type part struct {
		Text string `json:"text"`
	}
	type content struct {
		Parts []part `json:"parts"`
	}
	type embedReq struct {
		Model                string  `json:"model"`
		Content              content `json:"content"`
		TaskType             string  `json:"taskType,omitempty"`
		OutputDimensionality int     `json:"outputDimensionality,omitempty"`
	}

	reqs := make([]embedReq, len(texts))
	modelPath := "models/" + g.model
	for i, t := range texts {
		reqs[i] = embedReq{
			Model:                modelPath,
			Content:              content{Parts: []part{{Text: t}}},
			TaskType:             taskType,
			OutputDimensionality: g.dims,
		}
	}

	var resp struct {
		Embeddings []struct {
			Values []float32 `json:"values"`
		} `json:"embeddings"`
	}

	endpoint := fmt.Sprintf("%s/v1beta/%s:batchEmbedContents", g.baseURL, modelPath)
	headers := map[string]string{"x-goog-api-key": g.apiKey}
	if err := postJSON(ctx, g.client, endpoint, headers, map[string]any{"requests": reqs}, &resp); err != nil {
		return nil, 0, fmt.Errorf("gemini embed (%s): %w", g.model, err)
	}
	if len(resp.Embeddings) != len(texts) {
		return nil, 0, fmt.Errorf("gemini embed: got %d embeddings for %d inputs", len(resp.Embeddings), len(texts))
	}

	out := make([][]float32, len(resp.Embeddings))
	for i, emb := range resp.Embeddings {
		v := emb.Values
		if g.dims < 3072 {
			v = l2Normalize(v)
		}
		out[i] = v
	}
	return out, estimateTokens(texts...), nil
}

type GeminiSummarizer struct {
	apiKey  string
	model   string
	baseURL string
	client  *http.Client
}

func NewGeminiSummarizer(apiKey, model, baseURL string) *GeminiSummarizer {
	if baseURL == "" {
		baseURL = defaultGeminiBaseURL
	}
	if model == "" {
		model = "gemini-3.5-flash-lite"
	}
	return &GeminiSummarizer{
		apiKey:  apiKey,
		model:   strings.TrimPrefix(model, "models/"),
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  defaultHTTPClient(),
	}
}

func (g *GeminiSummarizer) Provider() string { return "gemini" }
func (g *GeminiSummarizer) Model() string    { return g.model }

// Summarize calls the Gemini Interactions API (`POST /v1/interactions`) with store=false.
func (g *GeminiSummarizer) Summarize(ctx context.Context, systemPrompt, userPrompt string) (string, int, error) {
	reqBody := map[string]any{
		"model": g.model,
		"input": userPrompt,
		"store": false,
	}
	if strings.TrimSpace(systemPrompt) != "" {
		reqBody["system_instruction"] = systemPrompt
	}

	var resp struct {
		Steps []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"steps"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}

	endpoint := fmt.Sprintf("%s/v1/interactions", g.baseURL)
	headers := map[string]string{"x-goog-api-key": g.apiKey}
	if err := postJSON(ctx, g.client, endpoint, headers, reqBody, &resp); err != nil {
		return "", 0, fmt.Errorf("gemini summarize (%s): %w", g.model, err)
	}

	var parts []string
	for _, step := range resp.Steps {
		if step.Type != "model_output" {
			continue
		}
		for _, c := range step.Content {
			if c.Type == "text" && c.Text != "" {
				parts = append(parts, c.Text)
			}
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	tokens := resp.Usage.TotalTokens
	if tokens <= 0 {
		tokens = estimateTokens(systemPrompt, userPrompt, text)
	}
	return text, tokens, nil
}
