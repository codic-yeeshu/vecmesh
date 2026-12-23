package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/codic-yeeshu/vecmesh/internal/config"
)

const (
	TaskDocument = "document"
	TaskQuery    = "query"
)

// Embedder converts batches of code/doc strings into fixed-dimension float32 vectors.
type Embedder interface {
	Provider() string
	Model() string
	Dims() int
	Embed(ctx context.Context, texts []string, task string) (vectors [][]float32, tokensUsed int, err error)
}

// Summarizer generates concise architectural/commit summaries and reports tokens consumed.
type Summarizer interface {
	Provider() string
	Model() string
	Summarize(ctx context.Context, systemPrompt, userPrompt string) (text string, tokensUsed int, err error)
}

// NewEmbedder constructs an Embedder from machine config.
// Returns (nil, nil) when provider is "none" or required API credentials are not configured
// so VecMesh degrades cleanly to FTS5-only mode.
func NewEmbedder(cfg config.AIConfig) (Embedder, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.EmbeddingProvider)) {
	case "", "none":
		return nil, nil
	case "gemini":
		key := cfg.EffectiveGeminiKey()
		if key == "" {
			return nil, nil
		}
		model := cfg.EmbeddingModel
		if model == "" {
			model = "gemini-embedding-2"
		}
		dims := cfg.EmbeddingDims
		if dims <= 0 {
			dims = 1536
		}
		return NewGeminiEmbedder(key, model, dims, ""), nil
	case "openai":
		key := cfg.EffectiveOpenAIKey()
		if key == "" {
			return nil, nil
		}
		model := cfg.EmbeddingModel
		if model == "" {
			model = "text-embedding-3-small"
		}
		return NewOpenAIEmbedder(key, cfg.EffectiveOpenAIBaseURL(), model, cfg.EmbeddingDims), nil
	case "ollama":
		model := cfg.EmbeddingModel
		if model == "" {
			model = "nomic-embed-text"
		}
		return NewOllamaEmbedder(cfg.EffectiveOllamaHost(), model, cfg.EmbeddingDims), nil
	default:
		return nil, fmt.Errorf("unsupported embedding_provider %q (supported: gemini, openai, ollama, none)", cfg.EmbeddingProvider)
	}
}

// NewSummarizer constructs a Summarizer from machine config.
// Returns (nil, nil) when provider is "none" or required API credentials are not configured.
func NewSummarizer(cfg config.AIConfig) (Summarizer, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.SummarizerProvider)) {
	case "", "none":
		return nil, nil
	case "gemini":
		key := cfg.EffectiveGeminiKey()
		if key == "" {
			return nil, nil
		}
		model := cfg.SummarizerModel
		if model == "" {
			model = "gemini-3.5-flash-lite"
		}
		return NewGeminiSummarizer(key, model, ""), nil
	case "openai":
		key := cfg.EffectiveOpenAIKey()
		if key == "" {
			return nil, nil
		}
		model := cfg.SummarizerModel
		if model == "" {
			model = "gpt-4o-mini"
		}
		return NewOpenAISummarizer(key, cfg.EffectiveOpenAIBaseURL(), model), nil
	case "ollama":
		model := cfg.SummarizerModel
		if model == "" {
			model = "qwen2.5-coder:7b"
		}
		return NewOllamaSummarizer(cfg.EffectiveOllamaHost(), model), nil
	default:
		return nil, fmt.Errorf("unsupported summarizer_provider %q (supported: gemini, openai, ollama, none)", cfg.SummarizerProvider)
	}
}

func defaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 60 * time.Second,
		// Never follow redirects on authenticated JSON API calls (prevents cross-origin API key leaks & redirect SSRF).
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// retryBackoffs controls delays between retry attempts for transient HTTP errors (timeouts, 429, 5xx).
var retryBackoffs = []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}

func postJSON(ctx context.Context, client *http.Client, endpoint string, headers map[string]string, reqBody, respBody any) error {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("marshal request: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt <= len(retryBackoffs); attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(retryBackoffs[attempt-1])
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}

		resp, err := client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("http post %s: %w", endpoint, err)
			if ctx.Err() != nil {
				return lastErr
			}
			continue
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("read response: %w", readErr)
			if ctx.Err() != nil {
				return lastErr
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := strings.TrimSpace(string(body))
			if len(msg) > 400 {
				msg = msg[:400] + "..."
			}
			lastErr = fmt.Errorf("provider HTTP %d: %s", resp.StatusCode, msg)
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				continue
			}
			return lastErr
		}
		if err := json.Unmarshal(body, respBody); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		return nil
	}
	return lastErr
}

// l2Normalize normalizes MRL-truncated embeddings so cosine and L2 rankings match in sqlite-vec.
func l2Normalize(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	norm := math.Sqrt(sum)
	if norm == 0 {
		return v
	}
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(float64(x) / norm)
	}
	return out
}

func estimateTokens(texts ...string) int {
	chars := 0
	for _, t := range texts {
		chars += len(t)
	}
	if chars == 0 {
		return 0
	}
	return (chars + 3) / 4
}
