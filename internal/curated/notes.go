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

	MaxTitleBytes     = 256
	MaxBodyBytes      = 64 * 1024
	MaxPinnedFiles    = 64
	MaxRecordBytes    = 256 * 1024
	MaxNotesFileBytes = 16 * 1024 * 1024
	MaxActiveNotes    = 2000
	maxFutureSkew     = 5 * time.Minute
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

func validateNoteBounds(n *Note, checkFuture bool) error {
	n.Title = strings.TrimSpace(n.Title)
	n.BodyMD = strings.TrimSpace(n.BodyMD)
	if n.Title == "" || n.BodyMD == "" {
		return errors.New("note title and body_md are required")
	}
	if len(n.Title) > MaxTitleBytes {
		return fmt.Errorf("note title exceeds %d bytes", MaxTitleBytes)
	}
	if len(n.BodyMD) > MaxBodyBytes {
		return fmt.Errorf("note body_md exceeds %d bytes", MaxBodyBytes)
	}
	if len(n.PinnedFiles) > MaxPinnedFiles {
		return fmt.Errorf("note pinned_files exceeds %d entries", MaxPinnedFiles)
	}
	switch n.Scope {
	case "":
		n.Scope = "repo"
	case "repo", "feature", "symbol":
	default:
		return fmt.Errorf("invalid note scope %q (must be repo, feature, or symbol)", n.Scope)
	}
	switch n.Status {
	case "":
		n.Status = StatusVerified
	case StatusVerified, StatusNeedsReview, StatusObsolete:
	default:
		return fmt.Errorf("invalid note status %q", n.Status)
	}
	if n.UpdatedAt != "" {
		ts, err := time.Parse(time.RFC3339Nano, n.UpdatedAt)
		if err != nil {
			return fmt.Errorf("invalid note updated_at %q: %w", n.UpdatedAt, err)
		}
		if checkFuture && ts.UTC().After(time.Now().UTC().Add(maxFutureSkew)) {
			return fmt.Errorf("note updated_at %q is too far in the future", n.UpdatedAt)
		}
		n.UpdatedAt = ts.UTC().Format(time.RFC3339Nano)
	}
	return nil
}

// AppendNote validates bounds and appends a single JSONL record to notes.jsonl (owner-only 0600).
func AppendNote(path string, n Note) (Note, error) {
	if err := validateNoteBounds(&n, false); err != nil {
		return n, err
	}
	if n.ID == "" {
		n.ID = NewNoteID()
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
	if info, err := os.Stat(path); err == nil && info.Size()+int64(len(line))+1 > MaxNotesFileBytes {
		return n, fmt.Errorf("notes file exceeds maximum size of %d bytes", MaxNotesFileBytes)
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

// LoadNotes streams JSONL records, validates per-record bounds and RFC3339Nano timestamps,
// and folds them deterministically by (id, updated_at) without buffering full uncompacted history.
func LoadNotes(path string, includeDeleted bool) ([]Note, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if info.Size() > MaxNotesFileBytes {
		return nil, fmt.Errorf("notes file %s exceeds maximum size of %d bytes", path, MaxNotesFileBytes)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	byID := make(map[string]Note)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), MaxRecordBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var n Note
		if err := json.Unmarshal([]byte(line), &n); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		if n.ID == "" {
			continue
		}
		if err := validateNoteBounds(&n, true); err != nil {
			continue
		}
		prev, ok := byID[n.ID]
		if !ok {
			if len(byID) >= MaxActiveNotes {
				continue
			}
			byID[n.ID] = n
		} else if isNewer(n, prev) {
			byID[n.ID] = n
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan %s: %w", path, err)
	}

	out := make([]Note, 0, len(byID))
	for _, n := range byID {
		if !includeDeleted && n.Deleted {
			continue
		}
		out = append(out, n)
	}
	sortNotes(out)
	return out, nil
}

// ParseNotesBytes parses JSONL bytes (e.g. decrypted from cloud storage) into validated merged notes.
func ParseNotesBytes(data []byte, includeDeleted bool) ([]Note, error) {
	if len(data) > MaxNotesFileBytes {
		return nil, fmt.Errorf("notes payload exceeds maximum size of %d bytes", MaxNotesFileBytes)
	}
	byID := make(map[string]Note)
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	sc.Buffer(make([]byte, 32*1024), MaxRecordBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var n Note
		if err := json.Unmarshal([]byte(line), &n); err != nil {
			return nil, fmt.Errorf("parse notes bytes: %w", err)
		}
		if n.ID == "" {
			continue
		}
		if err := validateNoteBounds(&n, true); err != nil {
			continue
		}
		prev, ok := byID[n.ID]
		if !ok {
			if len(byID) >= MaxActiveNotes {
				continue
			}
			byID[n.ID] = n
		} else if isNewer(n, prev) {
			byID[n.ID] = n
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	out := make([]Note, 0, len(byID))
	for _, n := range byID {
		if !includeDeleted && n.Deleted {
			continue
		}
		out = append(out, n)
	}
	sortNotes(out)
	return out, nil
}

// WriteNotesAtomic compacts and atomically replaces notes.jsonl with 0600 permissions.
func WriteNotesAtomic(path string, notes []Note) ([]byte, error) {
	merged := MergeNotes(notes)
	var b strings.Builder
	for _, n := range merged {
		if err := validateNoteBounds(&n, false); err != nil {
			continue
		}
		line, err := json.Marshal(n)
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
	tmp, err := os.CreateTemp(filepath.Dir(path), ".notes-*.tmp")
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

// MergeNotes folds multiple note streams deterministically: newest parsed UTC UpdatedAt wins per ID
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
	sortNotes(out)
	return out
}

func sortNotes(out []Note) {
	sort.Slice(out, func(i, j int) bool {
		ti, oki := parseNoteTime(out[i].UpdatedAt)
		tj, okj := parseNoteTime(out[j].UpdatedAt)
		if oki && okj && !ti.Equal(tj) {
			return ti.After(tj)
		}
		if oki != okj {
			return oki
		}
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID < out[j].ID
	})
}

func parseNoteTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func isNewer(cand, prev Note) bool {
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
