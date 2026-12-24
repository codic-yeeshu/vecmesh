package curated

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	MaxLinkDetailBytes = 1024
	MaxLinksFileBytes  = 4 * 1024 * 1024
	MaxActiveLinks     = 2000
)

var allowedLinkProtocols = map[string]bool{
	"http":    true,
	"graphql": true,
	"grpc":    true,
	"queue":   true,
	"db":      true,
	"package": true,
	"rpc":     true,
	"event":   true,
	"other":   true,
}

// Link is an append-only manually/chat-declared cross-repo link stored in curated/links.jsonl (ADR-008, ADR-010).
type Link struct {
	ID        string `json:"id"`
	SrcRepo   string `json:"src_repo"`
	DstRepo   string `json:"dst_repo"`
	Protocol  string `json:"protocol"` // http|graphql|grpc|queue|db|package|rpc|event|other
	Detail    string `json:"detail"`   // e.g. "POST /api/v1/orders/{param} -> OrderService"
	Source    string `json:"source"`   // chat|cli|workspace_yaml
	UpdatedAt string `json:"updated_at"`
	Deleted   bool   `json:"deleted,omitempty"`
}

func NewLinkID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "link_" + hex.EncodeToString(b[:])
}

func validateLink(l *Link, checkFuture bool) error {
	l.SrcRepo = strings.TrimSpace(l.SrcRepo)
	l.DstRepo = strings.TrimSpace(l.DstRepo)
	l.Protocol = strings.ToLower(strings.TrimSpace(l.Protocol))
	l.Detail = strings.TrimSpace(l.Detail)
	l.Source = strings.TrimSpace(l.Source)

	if l.SrcRepo == "" || l.DstRepo == "" {
		return errors.New("src_repo and dst_repo are required")
	}
	if l.SrcRepo == l.DstRepo {
		return fmt.Errorf("src_repo and dst_repo must differ (%q)", l.SrcRepo)
	}
	if l.Protocol == "" {
		l.Protocol = "http"
	}
	if !allowedLinkProtocols[l.Protocol] {
		return fmt.Errorf("invalid link protocol %q", l.Protocol)
	}
	if l.Detail == "" {
		return errors.New("link detail is required")
	}
	if len(l.Detail) > MaxLinkDetailBytes {
		return fmt.Errorf("link detail exceeds %d bytes", MaxLinkDetailBytes)
	}
	if l.Source == "" {
		l.Source = "chat"
	}
	if l.UpdatedAt != "" {
		ts, err := time.Parse(time.RFC3339Nano, l.UpdatedAt)
		if err != nil {
			return fmt.Errorf("invalid link updated_at %q: %w", l.UpdatedAt, err)
		}
		if checkFuture && ts.UTC().After(time.Now().UTC().Add(maxFutureSkew)) {
			return fmt.Errorf("link updated_at %q is too far in the future", l.UpdatedAt)
		}
		l.UpdatedAt = ts.UTC().Format(time.RFC3339Nano)
	}
	return nil
}

// AppendLink validates and appends a cross-repo link record to curated/links.jsonl (owner-only 0600).
func AppendLink(path string, l Link) (Link, error) {
	if err := validateLink(&l, false); err != nil {
		return l, err
	}
	if l.ID == "" {
		l.ID = NewLinkID()
	}
	if l.UpdatedAt == "" {
		l.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return l, fmt.Errorf("create curated dir: %w", err)
	}
	line, err := json.Marshal(l)
	if err != nil {
		return l, fmt.Errorf("marshal link: %w", err)
	}
	if len(line) > MaxRecordBytes {
		return l, fmt.Errorf("serialized link exceeds %d bytes", MaxRecordBytes)
	}
	if info, err := os.Stat(path); err == nil && info.Size()+int64(len(line))+1 > MaxLinksFileBytes {
		return l, fmt.Errorf("links file exceeds maximum size of %d bytes", MaxLinksFileBytes)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return l, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	if _, err := f.Write(append(line, '\n')); err != nil {
		return l, fmt.Errorf("append link to %s: %w", path, err)
	}
	return l, nil
}

// LoadLinks streams curated/links.jsonl and folds records deterministically by (id, updated_at).
func LoadLinks(path string, includeDeleted bool) ([]Link, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if info.Size() > MaxLinksFileBytes {
		return nil, fmt.Errorf("links file %s exceeds maximum size of %d bytes", path, MaxLinksFileBytes)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	byID := make(map[string]Link)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), MaxRecordBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var l Link
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		if l.ID == "" {
			continue
		}
		if err := validateLink(&l, true); err != nil {
			continue
		}
		prev, ok := byID[l.ID]
		if !ok {
			if len(byID) >= MaxActiveLinks {
				continue
			}
			byID[l.ID] = l
		} else if isNewerLink(l, prev) {
			byID[l.ID] = l
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan %s: %w", path, err)
	}

	out := make([]Link, 0, len(byID))
	for _, l := range byID {
		if !includeDeleted && l.Deleted {
			continue
		}
		out = append(out, l)
	}
	sortLinks(out)
	return out, nil
}

// ParseLinksBytes parses JSONL bytes (e.g. decrypted from cloud storage) into validated merged links.
func ParseLinksBytes(data []byte, includeDeleted bool) ([]Link, error) {
	if len(data) > MaxLinksFileBytes {
		return nil, fmt.Errorf("links payload exceeds maximum size of %d bytes", MaxLinksFileBytes)
	}
	byID := make(map[string]Link)
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	sc.Buffer(make([]byte, 32*1024), MaxRecordBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var l Link
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			return nil, fmt.Errorf("parse links bytes: %w", err)
		}
		if l.ID == "" {
			continue
		}
		if err := validateLink(&l, true); err != nil {
			continue
		}
		prev, ok := byID[l.ID]
		if !ok {
			if len(byID) >= MaxActiveLinks {
				continue
			}
			byID[l.ID] = l
		} else if isNewerLink(l, prev) {
			byID[l.ID] = l
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	out := make([]Link, 0, len(byID))
	for _, l := range byID {
		if !includeDeleted && l.Deleted {
			continue
		}
		out = append(out, l)
	}
	sortLinks(out)
	return out, nil
}

// WriteLinksAtomic compacts and atomically replaces links.jsonl with 0600 permissions.
func WriteLinksAtomic(path string, links []Link) ([]byte, error) {
	merged := MergeLinks(links)
	var b strings.Builder
	for _, l := range merged {
		if err := validateLink(&l, false); err != nil {
			continue
		}
		line, err := json.Marshal(l)
		if err != nil {
			return nil, err
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	raw := []byte(b.String())
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".links-*.tmp")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return nil, err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return nil, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return nil, err
	}
	return raw, nil
}

// MergeLinks folds multiple link streams deterministically (newest parsed UTC UpdatedAt wins per ID).
func MergeLinks(streams ...[]Link) []Link {
	byID := make(map[string]Link)
	for _, list := range streams {
		for _, l := range list {
			if l.ID == "" {
				continue
			}
			prev, ok := byID[l.ID]
			if !ok || isNewerLink(l, prev) {
				byID[l.ID] = l
			}
		}
	}
	out := make([]Link, 0, len(byID))
	for _, l := range byID {
		out = append(out, l)
	}
	sortLinks(out)
	return out
}

func sortLinks(out []Link) {
	sort.Slice(out, func(i, j int) bool {
		ti, oki := parseNoteTime(out[i].UpdatedAt)
		tj, okj := parseNoteTime(out[j].UpdatedAt)
		if oki && okj && !ti.Equal(tj) {
			return ti.After(tj)
		}
		if oki != okj {
			return oki
		}
		return out[i].ID < out[j].ID
	})
}

func isNewerLink(cand, prev Link) bool {
	tc, okc := parseNoteTime(cand.UpdatedAt)
	tp, okp := parseNoteTime(prev.UpdatedAt)
	if okc && okp {
		if !tc.Equal(tp) {
			return tc.After(tp)
		}
		return cand.Deleted && !prev.Deleted
	}
	if okc != okp {
		return okc
	}
	if cand.UpdatedAt != prev.UpdatedAt {
		return cand.UpdatedAt > prev.UpdatedAt
	}
	return cand.Deleted && !prev.Deleted
}
