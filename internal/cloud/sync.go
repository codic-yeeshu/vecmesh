package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/curated"
	"github.com/codic-yeeshu/vecmesh/internal/git"
	"github.com/codic-yeeshu/vecmesh/internal/mesh"
	"github.com/codic-yeeshu/vecmesh/internal/store"
)

// Manifest tracks the latest immutable snapshot per repo in cloud storage (ADR-010).
type Manifest struct {
	Workspace string                       `json:"workspace"`
	UpdatedAt string                       `json:"updated_at"`
	Repos     map[string]RepoManifestEntry `json:"repos"`
}

type RepoManifestEntry struct {
	LatestSHA         string `json:"latest_sha"`
	SnapshotKey       string `json:"snapshot_key"`
	SHA256            string `json:"sha256"`
	SizeBytes         int64  `json:"size_bytes"`
	EmbeddingProvider string `json:"embedding_provider,omitempty"`
	EmbeddingModel    string `json:"embedding_model,omitempty"`
	EmbeddingDims     string `json:"embedding_dims,omitempty"`
	UpdatedAt         string `json:"updated_at"`
}

type PushResult struct {
	SnapshotsUploaded int
	SnapshotsSkipped  int
	NotesMerged       int
	LinksMerged       int
	BytesUploaded     int64
}

type PullResult struct {
	SnapshotsRestored int
	SnapshotsSkipped  int
	NotesMerged       int
	LinksMerged       int
	BytesDownloaded   int64
}

func manifestKey(wsName string) string {
	return fmt.Sprintf("workspaces/%s/manifest.json", wsName)
}

func snapshotKey(wsName, repoName, sha string) string {
	return fmt.Sprintf("workspaces/%s/snapshots/%s-%s.db.zst.age", wsName, repoName, sha)
}

func curatedNotesKey(wsName string) string {
	return fmt.Sprintf("workspaces/%s/curated/notes.jsonl.age", wsName)
}

func curatedLinksKey(wsName string) string {
	return fmt.Sprintf("workspaces/%s/curated/links.jsonl.age", wsName)
}

// PushWorkspace exports each repo DB via VACUUM INTO -> zstd -> age encryption,
// performs deterministic 3-way ID merge on curated/notes.jsonl & curated/links.jsonl,
// and publishes updated manifest.json (ADR-010).
func PushWorkspace(ctx context.Context, home string, ws config.WorkspaceConfig, prov StorageProvider) (PushResult, error) {
	var res PushResult
	if prov == nil || prov.Name() == "none" {
		return res, ErrSyncDisabled
	}

	id, err := LoadOrCreateIdentity(home)
	if err != nil {
		return res, err
	}
	recipient := id.Recipient()

	manifest := Manifest{
		Workspace: ws.Name,
		Repos:     make(map[string]RepoManifestEntry),
	}
	if raw, err := prov.Get(ctx, manifestKey(ws.Name)); err == nil {
		_ = json.Unmarshal(raw, &manifest)
		if manifest.Repos == nil {
			manifest.Repos = make(map[string]RepoManifestEntry)
		}
	} else if !errors.Is(err, ErrNotFound) {
		return res, fmt.Errorf("fetch remote manifest: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "vecmesh-push-*")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(tmpDir)

	for _, repo := range ws.Repos {
		dbPath := config.RepoDBPath(home, ws.Name, repo.Name)
		st, err := store.OpenReadOnly(ctx, dbPath)
		if err != nil {
			continue
		}
		stats, statsErr := st.Stats(ctx)
		if statsErr != nil || !git.IsValidSHA(stats.LastASTSHA) {
			st.Close()
			continue
		}

		// Skip upload if remote manifest already holds this exact commit SHA.
		if prev, ok := manifest.Repos[repo.Name]; ok && prev.LatestSHA == stats.LastASTSHA && prev.SHA256 != "" {
			st.Close()
			res.SnapshotsSkipped++
			continue
		}

		vacPath := filepath.Join(tmpDir, repo.Name+".db")
		if err := st.VacuumInto(ctx, vacPath); err != nil {
			st.Close()
			return res, fmt.Errorf("snapshot %s: %w", repo.Name, err)
		}
		st.Close()

		plainDB, err := os.ReadFile(vacPath)
		if err != nil {
			return res, fmt.Errorf("read snapshot %s: %w", repo.Name, err)
		}
		cipherDB, err := CompressAndEncrypt(plainDB, recipient)
		if err != nil {
			return res, fmt.Errorf("encrypt snapshot %s: %w", repo.Name, err)
		}
		key := snapshotKey(ws.Name, repo.Name, stats.LastASTSHA)
		if err := prov.Put(ctx, key, cipherDB, "application/octet-stream"); err != nil {
			return res, fmt.Errorf("upload snapshot %s: %w", repo.Name, err)
		}

		manifest.Repos[repo.Name] = RepoManifestEntry{
			LatestSHA:         stats.LastASTSHA,
			SnapshotKey:       key,
			SHA256:            SHA256Hex(cipherDB),
			SizeBytes:         int64(len(cipherDB)),
			EmbeddingProvider: stats.EmbeddingProvider,
			EmbeddingModel:    stats.EmbeddingModel,
			EmbeddingDims:     stats.EmbeddingDims,
			UpdatedAt:         time.Now().UTC().Format(time.RFC3339),
		}
		res.SnapshotsUploaded++
		res.BytesUploaded += int64(len(cipherDB))
	}

	// 3-way ID merge for curated/notes.jsonl.
	notesCount, notesBytes, err := mergeAndPushNotes(ctx, home, ws, prov, id)
	if err != nil {
		return res, err
	}
	res.NotesMerged = notesCount
	res.BytesUploaded += notesBytes

	// 3-way ID merge for curated/links.jsonl.
	linksCount, linksBytes, err := mergeAndPushLinks(ctx, home, ws, prov, id)
	if err != nil {
		return res, err
	}
	res.LinksMerged = linksCount
	res.BytesUploaded += linksBytes

	// Publish manifest last so partial pushes never expose broken references.
	manifest.Workspace = ws.Name
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	mBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return res, err
	}
	if err := prov.Put(ctx, manifestKey(ws.Name), mBytes, "application/json"); err != nil {
		return res, fmt.Errorf("upload manifest: %w", err)
	}
	res.BytesUploaded += int64(len(mBytes))
	return res, nil
}

// PullWorkspace restores newest derived snapshots from cloud storage (verifying SHA-256,
// decrypting with local age identity, and decompressing zstd) and 3-way merges curated JSONL.
func PullWorkspace(ctx context.Context, home string, ws config.WorkspaceConfig, prov StorageProvider) (PullResult, error) {
	var res PullResult
	if prov == nil || prov.Name() == "none" {
		return res, ErrSyncDisabled
	}

	id, err := LoadOrCreateIdentity(home)
	if err != nil {
		return res, err
	}

	rawManifest, err := prov.Get(ctx, manifestKey(ws.Name))
	if err != nil {
		return res, fmt.Errorf("fetch remote manifest: %w", err)
	}
	res.BytesDownloaded += int64(len(rawManifest))

	var manifest Manifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return res, fmt.Errorf("parse remote manifest: %w", err)
	}

	dataDir := filepath.Join(config.WorkspaceDir(home, ws.Name), "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return res, err
	}

	for repoName, entry := range manifest.Repos {
		if err := config.ValidateSlug("repo name", repoName); err != nil {
			continue
		}
		if !git.IsValidSHA(entry.LatestSHA) || entry.SnapshotKey == "" {
			continue
		}

		dbPath := config.RepoDBPath(home, ws.Name, repoName)
		if st, err := store.OpenReadOnly(ctx, dbPath); err == nil {
			localSHA, _ := st.GetMeta(ctx, "last_ast_sha")
			st.Close()
			if localSHA == entry.LatestSHA {
				res.SnapshotsSkipped++
				continue
			}
		}

		cipherDB, err := prov.Get(ctx, entry.SnapshotKey)
		if err != nil {
			return res, fmt.Errorf("download snapshot %s: %w", repoName, err)
		}
		res.BytesDownloaded += int64(len(cipherDB))

		if entry.SHA256 != "" && SHA256Hex(cipherDB) != entry.SHA256 {
			return res, fmt.Errorf("snapshot %s checksum mismatch (expected %s)", repoName, entry.SHA256)
		}
		plainDB, err := DecryptAndDecompress(cipherDB, id, MaxSnapshotPlainBytes)
		if err != nil {
			return res, fmt.Errorf("decrypt snapshot %s: %w", repoName, err)
		}

		tmp, err := os.CreateTemp(dataDir, ".pull-*.db.tmp")
		if err != nil {
			return res, err
		}
		tmpName := tmp.Name()
		if err := tmp.Chmod(0o600); err != nil {
			tmp.Close()
			os.Remove(tmpName)
			return res, err
		}
		if _, err := tmp.Write(plainDB); err != nil {
			tmp.Close()
			os.Remove(tmpName)
			return res, err
		}
		if err := tmp.Close(); err != nil {
			os.Remove(tmpName)
			return res, err
		}
		// Remove stale WAL/SHM sidecars before swapping the new DB file in place.
		_ = os.Remove(dbPath + "-wal")
		_ = os.Remove(dbPath + "-shm")
		if err := os.Rename(tmpName, dbPath); err != nil {
			os.Remove(tmpName)
			return res, err
		}
		res.SnapshotsRestored++
	}

	// Pull & 3-way merge curated/notes.jsonl.
	if remoteCipher, err := prov.Get(ctx, curatedNotesKey(ws.Name)); err == nil {
		res.BytesDownloaded += int64(len(remoteCipher))
		remotePlain, err := DecryptBytes(remoteCipher, id, MaxCuratedPlainBytes)
		if err != nil {
			return res, fmt.Errorf("decrypt remote notes.jsonl: %w", err)
		}
		remoteNotes, err := curated.ParseNotesBytes(remotePlain, true)
		if err != nil {
			return res, err
		}
		notesPath := config.CuratedNotesPath(home, ws.Name)
		localNotes, err := curated.LoadNotes(notesPath, true)
		if err != nil {
			return res, err
		}
		merged := curated.MergeNotes(localNotes, remoteNotes)
		if _, err := curated.WriteNotesAtomic(notesPath, merged); err != nil {
			return res, err
		}
		materializeMergedNotes(ctx, home, ws, merged)
		res.NotesMerged = countActiveNotes(merged)
	} else if !errors.Is(err, ErrNotFound) {
		return res, fmt.Errorf("fetch remote notes: %w", err)
	}

	// Pull & 3-way merge curated/links.jsonl.
	if remoteCipher, err := prov.Get(ctx, curatedLinksKey(ws.Name)); err == nil {
		res.BytesDownloaded += int64(len(remoteCipher))
		remotePlain, err := DecryptBytes(remoteCipher, id, MaxCuratedPlainBytes)
		if err != nil {
			return res, fmt.Errorf("decrypt remote links.jsonl: %w", err)
		}
		remoteLinks, err := curated.ParseLinksBytes(remotePlain, true)
		if err != nil {
			return res, err
		}
		linksPath := config.CuratedLinksPath(home, ws.Name)
		localLinks, err := curated.LoadLinks(linksPath, true)
		if err != nil {
			return res, err
		}
		merged := curated.MergeLinks(localLinks, remoteLinks)
		if _, err := curated.WriteLinksAtomic(linksPath, merged); err != nil {
			return res, err
		}
		res.LinksMerged = countActiveLinks(merged)
	} else if !errors.Is(err, ErrNotFound) {
		return res, fmt.Errorf("fetch remote links: %w", err)
	}

	// Rebuild workspace-links.db from restored repo DBs + merged curated links.
	_, _ = mesh.RebuildWorkspaceLinks(ctx, home, ws)
	return res, nil
}

func mergeAndPushNotes(ctx context.Context, home string, ws config.WorkspaceConfig, prov StorageProvider, id *age.X25519Identity) (int, int64, error) {
	notesPath := config.CuratedNotesPath(home, ws.Name)
	localNotes, err := curated.LoadNotes(notesPath, true)
	if err != nil {
		return 0, 0, fmt.Errorf("load local notes: %w", err)
	}
	var remoteNotes []curated.Note
	if remoteCipher, err := prov.Get(ctx, curatedNotesKey(ws.Name)); err == nil {
		remotePlain, decErr := DecryptBytes(remoteCipher, id, MaxCuratedPlainBytes)
		if decErr != nil {
			return 0, 0, fmt.Errorf("decrypt remote notes.jsonl: %w", decErr)
		}
		remoteNotes, err = curated.ParseNotesBytes(remotePlain, true)
		if err != nil {
			return 0, 0, err
		}
	} else if !errors.Is(err, ErrNotFound) {
		return 0, 0, fmt.Errorf("fetch remote notes: %w", err)
	}

	merged := curated.MergeNotes(localNotes, remoteNotes)
	if len(merged) == 0 {
		return 0, 0, nil
	}
	raw, err := curated.WriteNotesAtomic(notesPath, merged)
	if err != nil {
		return 0, 0, err
	}
	materializeMergedNotes(ctx, home, ws, merged)

	cipher, err := EncryptBytes(raw, id.Recipient())
	if err != nil {
		return 0, 0, fmt.Errorf("encrypt notes.jsonl: %w", err)
	}
	if err := prov.Put(ctx, curatedNotesKey(ws.Name), cipher, "application/octet-stream"); err != nil {
		return 0, 0, fmt.Errorf("upload notes.jsonl.age: %w", err)
	}
	return countActiveNotes(merged), int64(len(cipher)), nil
}

func mergeAndPushLinks(ctx context.Context, home string, ws config.WorkspaceConfig, prov StorageProvider, id *age.X25519Identity) (int, int64, error) {
	linksPath := config.CuratedLinksPath(home, ws.Name)
	localLinks, err := curated.LoadLinks(linksPath, true)
	if err != nil {
		return 0, 0, fmt.Errorf("load local links: %w", err)
	}
	var remoteLinks []curated.Link
	if remoteCipher, err := prov.Get(ctx, curatedLinksKey(ws.Name)); err == nil {
		remotePlain, decErr := DecryptBytes(remoteCipher, id, MaxCuratedPlainBytes)
		if decErr != nil {
			return 0, 0, fmt.Errorf("decrypt remote links.jsonl: %w", decErr)
		}
		remoteLinks, err = curated.ParseLinksBytes(remotePlain, true)
		if err != nil {
			return 0, 0, err
		}
	} else if !errors.Is(err, ErrNotFound) {
		return 0, 0, fmt.Errorf("fetch remote links: %w", err)
	}

	merged := curated.MergeLinks(localLinks, remoteLinks)
	if len(merged) == 0 {
		return 0, 0, nil
	}
	raw, err := curated.WriteLinksAtomic(linksPath, merged)
	if err != nil {
		return 0, 0, err
	}
	_, _ = mesh.RebuildWorkspaceLinks(ctx, home, ws)

	cipher, err := EncryptBytes(raw, id.Recipient())
	if err != nil {
		return 0, 0, fmt.Errorf("encrypt links.jsonl: %w", err)
	}
	if err := prov.Put(ctx, curatedLinksKey(ws.Name), cipher, "application/octet-stream"); err != nil {
		return 0, 0, fmt.Errorf("upload links.jsonl.age: %w", err)
	}
	return countActiveLinks(merged), int64(len(cipher)), nil
}

func materializeMergedNotes(ctx context.Context, home string, ws config.WorkspaceConfig, merged []curated.Note) {
	var active []curated.Note
	for _, n := range merged {
		if !n.Deleted {
			active = append(active, n)
		}
	}
	for _, r := range ws.Repos {
		dbPath := config.RepoDBPath(home, ws.Name, r.Name)
		if _, err := os.Stat(dbPath); err != nil {
			continue
		}
		st, err := store.Open(ctx, dbPath)
		if err != nil {
			continue
		}
		_ = st.MaterializeNotes(ctx, r.Name, active)
		st.Close()
	}
}

func countActiveNotes(notes []curated.Note) int {
	n := 0
	for _, x := range notes {
		if !x.Deleted {
			n++
		}
	}
	return n
}

func countActiveLinks(links []curated.Link) int {
	n := 0
	for _, x := range links {
		if !x.Deleted {
			n++
		}
	}
	return n
}
