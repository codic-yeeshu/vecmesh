package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(status int, v any) *http.Response {
	b, _ := json.Marshal(v)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func TestGeminiEmbedAndSummarize(t *testing.T) {
	ctx := context.Background()
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("x-goog-api-key") != "test-key" {
			return jsonResponse(http.StatusUnauthorized, map[string]string{"error": "missing key"}), nil
		}
		switch r.URL.Path {
		case "/v1beta/models/gemini-embedding-2:batchEmbedContents":
			var req struct {
				Requests []struct {
					TaskType             string `json:"taskType"`
					OutputDimensionality int    `json:"outputDimensionality"`
				} `json:"requests"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				return jsonResponse(400, map[string]string{"error": err.Error()}), nil
			}
			if len(req.Requests) != 2 || req.Requests[0].OutputDimensionality != 4 || req.Requests[0].TaskType != "RETRIEVAL_DOCUMENT" {
				return jsonResponse(400, map[string]string{"error": "unexpected request"}), nil
			}
			return jsonResponse(200, map[string]any{
				"embeddings": []map[string]any{
					{"values": []float32{3, 4, 0, 0}},
					{"values": []float32{0, 0, 3, 4}},
				},
			}), nil
		case "/v1/interactions":
			var req struct {
				Model string `json:"model"`
				Store bool   `json:"store"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Model != "gemini-3.5-flash-lite" || req.Store {
				return jsonResponse(400, map[string]string{"error": "unexpected interaction params"}), nil
			}
			return jsonResponse(200, map[string]any{
				"steps": []map[string]any{
					{"type": "model_output", "content": []map[string]any{{"type": "text", "text": "Handles checkout billing."}}},
				},
				"usage": map[string]any{"total_tokens": 42},
			}), nil
		default:
			return jsonResponse(404, map[string]string{"error": "not found"}), nil
		}
	})}

	emb := NewGeminiEmbedder("test-key", "gemini-embedding-2", 4, "https://mock.local")
	emb.client = client
	vecs, _, err := emb.Embed(ctx, []string{"a", "b"}, TaskDocument)
	if err != nil {
		t.Fatalf("Gemini Embed: %v", err)
	}
	if len(vecs) != 2 || math.Abs(float64(vecs[0][0])-0.6) > 1e-5 || math.Abs(float64(vecs[0][1])-0.8) > 1e-5 {
		t.Fatalf("expected L2-normalized [0.6 0.8 0 0], got %v", vecs)
	}

	sum := NewGeminiSummarizer("test-key", "gemini-3.5-flash-lite", "https://mock.local")
	sum.client = client
	text, tokens, err := sum.Summarize(ctx, "Be concise.", "Summarize orders.go")
	if err != nil {
		t.Fatalf("Gemini Summarize: %v", err)
	}
	if text != "Handles checkout billing." || tokens != 42 {
		t.Fatalf("got text=%q tokens=%d", text, tokens)
	}
}

func TestOpenAIAndOllamaProviders(t *testing.T) {
	ctx := context.Background()
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1/embeddings":
			return jsonResponse(200, map[string]any{
				"data":  []map[string]any{{"index": 0, "embedding": []float32{0.5, 0.5}}},
				"usage": map[string]any{"total_tokens": 10},
			}), nil
		case "/v1/chat/completions":
			return jsonResponse(200, map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": "OpenAI summary"}}},
				"usage":   map[string]any{"total_tokens": 15},
			}), nil
		case "/api/embed":
			return jsonResponse(200, map[string]any{
				"embeddings": [][]float32{{0.1, 0.2, 0.3}},
			}), nil
		case "/api/chat":
			return jsonResponse(200, map[string]any{
				"message":           map[string]any{"content": "Ollama summary"},
				"prompt_eval_count": 8,
				"eval_count":        4,
			}), nil
		default:
			return jsonResponse(404, map[string]string{"error": "not found"}), nil
		}
	})}

	oe := NewOpenAIEmbedder("k", "https://mock.local", "text-embedding-3-small", 2)
	oe.client = client
	if vecs, tok, err := oe.Embed(ctx, []string{"hi"}, TaskQuery); err != nil || len(vecs) != 1 || tok != 10 {
		t.Fatalf("OpenAI Embed: vecs=%v tok=%d err=%v", vecs, tok, err)
	}
	os := NewOpenAISummarizer("k", "https://mock.local", "gpt-4o-mini")
	os.client = client
	if txt, tok, err := os.Summarize(ctx, "sys", "usr"); err != nil || txt != "OpenAI summary" || tok != 15 {
		t.Fatalf("OpenAI Summarize: txt=%q tok=%d err=%v", txt, tok, err)
	}

	le := NewOllamaEmbedder("http://mock.local", "nomic-embed-text", 3)
	le.client = client
	if vecs, _, err := le.Embed(ctx, []string{"hi"}, TaskDocument); err != nil || len(vecs) != 1 || len(vecs[0]) != 3 {
		t.Fatalf("Ollama Embed: vecs=%v err=%v", vecs, err)
	}
	ls := NewOllamaSummarizer("http://mock.local", "qwen2.5-coder:7b")
	ls.client = client
	if txt, tok, err := ls.Summarize(ctx, "sys", "usr"); err != nil || txt != "Ollama summary" || tok != 12 {
		t.Fatalf("Ollama Summarize: txt=%q tok=%d err=%v", txt, tok, err)
	}

	// Verify defaultHTTPClient never follows HTTP redirects (prevents x-goog-api-key leak).
	c := defaultHTTPClient()
	if err := c.CheckRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatalf("expected CheckRedirect to return ErrUseLastResponse, got %v", err)
	}
}

func TestPostJSONRetriesTransientErrors(t *testing.T) {
	orig := retryBackoffs
	retryBackoffs = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { retryBackoffs = orig }()

	ctx := context.Background()

	// Network timeout -> 503 -> 200 succeeds on attempt 3.
	attempts := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		switch attempts {
		case 1:
			return nil, errors.New("temporary i/o timeout")
		case 2:
			return jsonResponse(http.StatusServiceUnavailable, map[string]string{"error": "overloaded"}), nil
		default:
			return jsonResponse(http.StatusOK, map[string]string{"ok": "yes"}), nil
		}
	})}
	var out map[string]string
	if err := postJSON(ctx, client, "https://mock.local/test", nil, map[string]string{"a": "b"}, &out); err != nil {
		t.Fatalf("expected retry success, got %v", err)
	}
	if attempts != 3 || out["ok"] != "yes" {
		t.Fatalf("attempts=%d out=%v", attempts, out)
	}

	// 429 retries and succeeds on attempt 2.
	attempts = 0
	client429 := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return jsonResponse(http.StatusTooManyRequests, map[string]string{"error": "rate limited"}), nil
		}
		return jsonResponse(http.StatusOK, map[string]string{"ok": "after429"}), nil
	})}
	out = nil
	if err := postJSON(ctx, client429, "https://mock.local/test", nil, map[string]string{}, &out); err != nil || attempts != 2 || out["ok"] != "after429" {
		t.Fatalf("429 retry failed: attempts=%d out=%v err=%v", attempts, out, err)
	}

	// 401 fails immediately without retrying.
	attempts = 0
	client401 := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		return jsonResponse(http.StatusUnauthorized, map[string]string{"error": "bad key"}), nil
	})}
	if err := postJSON(ctx, client401, "https://mock.local/test", nil, map[string]string{}, &out); err == nil || attempts != 1 {
		t.Fatalf("expected immediate 401 failure without retries: attempts=%d err=%v", attempts, err)
	}
}

func TestNegativeProviderTokenCountsFallBackToEstimate(t *testing.T) {
	ctx := context.Background()
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1/embeddings":
			return jsonResponse(200, map[string]any{
				"data":  []map[string]any{{"index": 0, "embedding": []float32{0.5, 0.5}}},
				"usage": map[string]any{"total_tokens": -999},
			}), nil
		case "/api/chat":
			return jsonResponse(200, map[string]any{
				"message":           map[string]any{"content": "ok"},
				"prompt_eval_count": -50,
				"eval_count":        10,
			}), nil
		default:
			return jsonResponse(404, map[string]string{"error": "not found"}), nil
		}
	})}

	oe := NewOpenAIEmbedder("k", "https://mock.local", "text-embedding-3-small", 2)
	oe.client = client
	if _, tok, err := oe.Embed(ctx, []string{"hello world"}, TaskQuery); err != nil || tok <= 0 {
		t.Fatalf("expected positive fallback tokens on negative OpenAI usage, got tok=%d err=%v", tok, err)
	}

	ls := NewOllamaSummarizer("http://mock.local", "qwen2.5-coder:7b")
	ls.client = client
	if _, tok, err := ls.Summarize(ctx, "sys", "usr"); err != nil || tok <= 0 {
		t.Fatalf("expected positive fallback tokens on negative Ollama usage, got tok=%d err=%v", tok, err)
	}
}
