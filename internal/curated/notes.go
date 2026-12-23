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
	StatusVerified    = "verified"
	StatusNeedsReview = "needs_review"
	StatusObsolete    = "obsolete"

	MaxTitleBytes  = 256
	MaxBodyBytes   = 64 * 1024
	MaxPinnedFiles = 64
	MaxRecordBytes = 256 * 1024
)

type PinnedFile struct {
	Path        string `json:"path"`
	ContentHash string `json:"content_hash"`
}

// Note is an append-only curated finding stored in curated/notes.jsonl (ADR-009, ADR-010).
type Note struct {
	ID          string       `json:"id"`
	Repo        string       `json:"repo"`
	Scope       string       `json:"scope"` // repo|feature|symbol
	Title       string       `json:"title"`
	BodyMD      string       `json:"body_md"`
	PinnedFiles []PinnedFile `json:"pinned_files"`
	Status      string       `json:"status"` // verified|needs_review|obsolete
	UpdatedAt   string       `json:"updated_at"`
	Deleted     bool         `json:"deleted,omitempty"`
}

func NewNoteID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "note_" + hex.EncodeToString(b[:])
}

// AppendNote validates bounds and appends a single JSONL record to notes.jsonl (owner-only 0600).
func AppendNote(path string, n Note) (Note, error) {
	n.Title = strings.TrimSpace(n.Title)
	n.BodyMD = strings.TrimSpace(n.BodyMD)
	if n.Title == "" || n.BodyMD == "" {
		return n, errors.New("note title and body_md are required")
	}
	if len(n.Title) > MaxTitleBytes {
		return n, fmt.Errorf("note title exceeds %d bytes", MaxTitleBytes)
	}
	if len(n.BodyMD) > MaxBodyBytes {
		return n, fmt.Errorf("note body_md exceeds %d bytes", MaxBodyBytes)
	}
	if len(n.PinnedFiles) > MaxPinnedFiles {
		return n, fmt.Errorf("note pinned_files exceeds %d entries", MaxPinnedFiles)
	}
	if n.ID == "" {
		n.ID = NewNoteID()
	}
	switch n.Scope {
	case "":
		n.Scope = "repo"
	case "repo", "feature", "symbol":
	default:
		return n, fmt.Errorf("invalid note scope %q (must be repo, feature, or symbol)", n.Scope)
	}
	if n.Status == "" {
		n.Status = StatusVerified
	}
	if n.UpdatedAt == "" {
		n.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return n, fmt.Errorf("create curated dir: %w", err)
	}
	line, err := json.Marshal(n)
	if err != nil {
		return n, fmt.Errorf("marshal note: %w", err)
	}
	if len(line) > MaxRecordBytes {
		return n, fmt.Errorf("serialized note exceeds %d bytes", MaxRecordBytes)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return n, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	if _, err := f.Write(append(line, '\n')); err != nil {
		return n, fmt.Errorf("append note to %s: %w", path, err)
	}
	return n, nil
}

// LoadNotes reads all JSONL records and folds them deterministically by (id, updated_at),
// omitting tombstoned (Deleted=true) entries unless includeDeleted is true.
func LoadNotes(path string, includeDeleted bool) ([]Note, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	var raw []Note
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var n Note
		if err := json.Unmarshal([]byte(line), &n); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		raw = append(raw, n)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan %s: %w", path, err)
	}

	merged := MergeNotes(raw)
	if includeDeleted {
		return merged, nil
	}
	var active []Note
	for _, n := range merged {
		if !n.Deleted {
			active = append(active, n)
		}
	}
	return active, nil
}

// MergeNotes folds multiple note streams deterministically: newest UpdatedAt wins per ID
// (with tombstone tie-breaking so deletes never resurrect).
func MergeNotes(streams ...[]Note) []Note {
	byID := make(map[string]Note)
	for _, list := range streams {
		for _, n := range list {
			if n.ID == "" {
				continue
			}
			prev, ok := byID[n.ID]
			if !ok || isNewer(n, prev) {
				byID[n.ID] = n
			}
		}
	}
	out := make([]Note, 0, len(byID))
	for _, n := range byID {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func isNewer(cand, prev Note) bool {
	if cand.UpdatedAt != prev.UpdatedAt {
		return cand.UpdatedAt > prev.UpdatedAt
	}
	return cand.Deleted && !prev.Deleted
}
