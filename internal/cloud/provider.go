package cloud

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/codic-yeeshu/vecmesh/internal/config"
)

var (
	ErrNotFound     = errors.New("cloud object not found")
	ErrSyncDisabled = errors.New("cloud sync is disabled (provider=none); run 'vecmesh config set sync.provider s3|r2|gcs|minio'")
)

const maxDownloadBytes = 256 * 1024 * 1024

// StorageProvider abstracts object storage for none | s3 | r2 | gcs | minio (ADR-010).
type StorageProvider interface {
	Name() string
	Get(ctx context.Context, key string) ([]byte, error)
	Put(ctx context.Context, key string, data []byte, contentType string) error
	Delete(ctx context.Context, key string) error
}

// NewProvider constructs the configured StorageProvider from workspace SyncConfig.
func NewProvider(cfg config.SyncConfig) (StorageProvider, error) {
	prov := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if prov == "" || prov == "none" {
		return &NoopProvider{}, nil
	}
	switch prov {
	case "s3", "r2", "gcs", "minio":
		return NewS3Provider(prov, cfg)
	default:
		return nil, fmt.Errorf("unsupported sync.provider %q (supported: none, s3, r2, gcs, minio)", cfg.Provider)
	}
}

type NoopProvider struct{}

func (n *NoopProvider) Name() string { return "none" }
func (n *NoopProvider) Get(context.Context, string) ([]byte, error) {
	return nil, ErrSyncDisabled
}
func (n *NoopProvider) Put(context.Context, string, []byte, string) error {
	return ErrSyncDisabled
}
func (n *NoopProvider) Delete(context.Context, string) error {
	return ErrSyncDisabled
}

// S3Provider implements S3-compatible object operations (AWS S3, Cloudflare R2, GCS S3-interop, MinIO)
// using pure Go stdlib AWS Signature Version 4 (AWS4-HMAC-SHA256) with zero external SDK bloat.
type S3Provider struct {
	provider     string
	bucket       string
	endpoint     string
	region       string
	prefix       string
	accessKey    string
	secretKey    string
	sessionToken string
	client       *http.Client
	now          func() time.Time
}

func NewS3Provider(provider string, cfg config.SyncConfig) (*S3Provider, error) {
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, fmt.Errorf("sync.bucket is required for provider %q (run 'vecmesh config set sync.bucket <name>')", provider)
	}
	region := strings.TrimSpace(cfg.Region)
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")

	switch provider {
	case "s3":
		if region == "" {
			region = firstEnv("AWS_REGION", "AWS_DEFAULT_REGION")
			if region == "" {
				region = "us-east-1"
			}
		}
		if endpoint == "" {
			endpoint = fmt.Sprintf("https://s3.%s.amazonaws.com", region)
		}
	case "r2":
		if region == "" {
			region = "auto"
		}
		if endpoint == "" {
			return nil, errors.New("sync.endpoint is required for Cloudflare R2 (e.g. https://<account-id>.r2.cloudflarestorage.com)")
		}
	case "gcs":
		if region == "" {
			region = "auto"
		}
		if endpoint == "" {
			endpoint = "https://storage.googleapis.com"
		}
	case "minio":
		if region == "" {
			region = "us-east-1"
		}
		if endpoint == "" {
			return nil, errors.New("sync.endpoint is required for MinIO (e.g. http://127.0.0.1:9000)")
		}
	}

	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("invalid sync.endpoint %q", endpoint)
	}

	accessKey := firstEnv("VECMESH_S3_ACCESS_KEY", "AWS_ACCESS_KEY_ID", "R2_ACCESS_KEY_ID", "GCS_ACCESS_KEY_ID")
	secretKey := firstEnv("VECMESH_S3_SECRET_KEY", "AWS_SECRET_ACCESS_KEY", "R2_SECRET_ACCESS_KEY", "GCS_SECRET_ACCESS_KEY")
	sessionToken := firstEnv("AWS_SESSION_TOKEN")
	if accessKey == "" || secretKey == "" {
		return nil, fmt.Errorf("missing S3 credentials for provider %q: export AWS_ACCESS_KEY_ID & AWS_SECRET_ACCESS_KEY (or VECMESH_S3_ACCESS_KEY & VECMESH_S3_SECRET_KEY)", provider)
	}

	return &S3Provider{
		provider:     provider,
		bucket:       bucket,
		endpoint:     endpoint,
		region:       region,
		prefix:       strings.Trim(strings.TrimSpace(cfg.Prefix), "/"),
		accessKey:    accessKey,
		secretKey:    secretKey,
		sessionToken: sessionToken,
		client: &http.Client{
			Timeout: 90 * time.Second,
			// Never follow redirects on signed S3 requests (prevents auth header leakage & SSRF).
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now: time.Now,
	}, nil
}

func (s *S3Provider) Name() string { return s.provider }

func (s *S3Provider) objectURL(key string) (string, string) {
	fullKey := strings.TrimLeft(key, "/")
	if s.prefix != "" {
		fullKey = s.prefix + "/" + fullKey
	}
	parts := strings.Split(fullKey, "/")
	escaped := make([]string, len(parts))
	for i, p := range parts {
		escaped[i] = awsURIEncode(p)
	}
	canonicalPath := "/" + awsURIEncode(s.bucket) + "/" + strings.Join(escaped, "/")
	return s.endpoint + canonicalPath, canonicalPath
}

func (s *S3Provider) Get(ctx context.Context, key string) ([]byte, error) {
	status, body, err := s.doSigned(ctx, http.MethodGet, key, nil, "")
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("%s GET %s: HTTP %d: %s", s.provider, key, status, trimErr(body))
	}
	return body, nil
}

func (s *S3Provider) Put(ctx context.Context, key string, data []byte, contentType string) error {
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	status, body, err := s.doSigned(ctx, http.MethodPut, key, data, contentType)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("%s PUT %s: HTTP %d: %s", s.provider, key, status, trimErr(body))
	}
	return nil
}

func (s *S3Provider) Delete(ctx context.Context, key string) error {
	status, body, err := s.doSigned(ctx, http.MethodDelete, key, nil, "")
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || (status >= 200 && status < 300) {
		return nil
	}
	return fmt.Errorf("%s DELETE %s: HTTP %d: %s", s.provider, key, status, trimErr(body))
}

func (s *S3Provider) doSigned(ctx context.Context, method, key string, payload []byte, contentType string) (int, []byte, error) {
	rawURL, canonicalPath := s.objectURL(key)
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return 0, nil, err
	}

	payloadHash := SHA256Hex(payload)
	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.ContentLength = int64(len(payload))
	req.Host = parsedURL.Host

	headers := map[string]string{
		"host":                 parsedURL.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if contentType != "" {
		headers["content-type"] = contentType
	}
	if s.sessionToken != "" {
		headers["x-amz-security-token"] = s.sessionToken
	}

	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var canonHeaders strings.Builder
	for _, k := range keys {
		val := strings.TrimSpace(headers[k])
		canonHeaders.WriteString(k + ":" + val + "\n")
		if k != "host" {
			req.Header.Set(k, val)
		}
	}
	signedHeaders := strings.Join(keys, ";")

	canonicalRequest := strings.Join([]string{
		method,
		canonicalPath,
		"", // no query params on object CRUD
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		SHA256Hex([]byte(canonicalRequest)),
	}, "\n")

	signingKey := deriveSigV4Key(s.secretKey, dateStamp, s.region, "s3")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))
	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.accessKey, scope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s %s: %w", s.provider, method, key, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadBytes))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read %s response: %w", s.provider, err)
	}
	return resp.StatusCode, body, nil
}

func deriveSigV4Key(secret, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

func hmacSHA256(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))
	return mac.Sum(nil)
}

func awsURIEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	return ""
}

func trimErr(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}
