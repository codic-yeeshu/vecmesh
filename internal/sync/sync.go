package sync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/codic-yeeshu/vecmesh/internal/config"
	"github.com/codic-yeeshu/vecmesh/internal/extract"
	"github.com/codic-yeeshu/vecmesh/internal/git"
	"github.com/codic-yeeshu/vecmesh/internal/store"
)

const batchCommitSize = 100

type Options struct {
	Fetch     bool
	ForceFull bool
}

type Result struct {
	RepoName     string
	Ref          string
	PrevSHA      string
	TargetSHA    string
	Mode         string // noop | incremental | full
	FilesIndexed int
	FilesDeleted int
	Symbols      int
	Chunks       int
	Contracts    int
	StaleNotes   int
	Duration     time.Duration
}

// SyncRepo runs Track A structural + FTS5 syncing against origin/<branch> without touching the working tree.
func SyncRepo(ctx context.Context, home, wsName string, repo config.RepoConfig, opts Options) (Result, error) {
	started := time.Now()
	res := Result{RepoName: repo.Name}

	target, err := git.ResolveTarget(ctx, repo.Path, repo.Branch, opts.Fetch)
	if err != nil {
		return res, fmt.Errorf("sync %s: %w", repo.Name, err)
	}
	res.Ref = target.Ref
	res.TargetSHA = target.SHA

	dbPath := config.RepoDBPath(home, wsName, repo.Name)
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		return res, fmt.Errorf("sync %s: %w", repo.Name, err)
	}
	defer st.Close()

	if err := st.SetMeta(ctx, "repo_name", repo.Name); err != nil {
		return res, err
	}
	if err := st.SetMeta(ctx, "branch", repo.Branch); err != nil {
		return res, err
	}

	prevSHA, err := st.GetMeta(ctx, "last_ast_sha")
	if err != nil {
		return res, err
	}
	res.PrevSHA = prevSHA

	if !opts.ForceFull && prevSHA == target.SHA {
		res.StaleNotes, _ = ReverifyNotes(ctx, st, config.CuratedNotesPath(home, wsName), repo.Name)
		res.Mode = "noop"
		res.Duration = time.Since(started)
		return res, nil
	}

	shortSHA := target.SHA
	if len(shortSHA) > 12 {
		shortSHA = shortSHA[:12]
	}
	job := store.SyncJob{
		JobID:  "ast:" + shortSHA,
		Stage:  "ast",
		Cursor: target.SHA,
		Status: "running",
	}
	_ = st.UpsertSyncJob(ctx, job)

	failJob := func(cause error) (Result, error) {
		job.Status = "failed"
		job.LastError = cause.Error()
		_ = st.UpsertSyncJob(ctx, job)
		return res, fmt.Errorf("sync %s: %w", repo.Name, cause)
	}

	ignoreBytes, _ := git.ReadBlob(ctx, repo.Path, target.SHA, ".vecmeshignore")
	filter := git.NewIgnoreFilter(ignoreBytes)
	reg := extract.DefaultRegistry()

	var toIndex, toDelete []string
	fullSync := opts.ForceFull || prevSHA == ""

	if !fullSync {
		changes, err := git.DiffFiles(ctx, repo.Path, prevSHA, target.SHA)
		if errors.Is(err, git.ErrCommitNotFound) {
			fullSync = true
		} else if err != nil {
			return failJob(err)
		} else {
			// If .vecmeshignore changed, switch to a full sync so newly excluded files are purged.
			for _, ch := range changes {
				if ch.Path == ".vecmeshignore" || ch.OldPath == ".vecmeshignore" {
					fullSync = true
					break
				}
			}
		}
		if !fullSync {
			res.Mode = "incremental"
			for _, ch := range changes {
				switch ch.Status {
				case "D":
					toDelete = append(toDelete, ch.Path)
				case "R":
					toDelete = append(toDelete, ch.OldPath)
					if !filter.ShouldIgnore(ch.Path) && extract.DetectLanguage(ch.Path) != "" {
						toIndex = append(toIndex, ch.Path)
					}
				default:
					if !filter.ShouldIgnore(ch.Path) && extract.DetectLanguage(ch.Path) != "" {
						toIndex = append(toIndex, ch.Path)
					} else {
						// File may now be ignored or unsupported; ensure stale rows are removed.
						toDelete = append(toDelete, ch.Path)
					}
				}
			}
		}
	}

	if fullSync {
		res.Mode = "full"
		allFiles, err := git.ListFiles(ctx, repo.Path, target.SHA)
		if err != nil {
			return failJob(err)
		}
		keepSet := make(map[string]bool, len(allFiles))
		for _, p := range allFiles {
			if filter.ShouldIgnore(p) || extract.DetectLanguage(p) == "" {
				continue
			}
			keepSet[p] = true
			toIndex = append(toIndex, p)
		}
		existing, err := listIndexedFiles(ctx, st)
		if err != nil {
			return failJob(err)
		}
		for _, oldPath := range existing {
			if !keepSet[oldPath] {
				toDelete = append(toDelete, oldPath)
			}
		}
	}

	// Tombstone deleted/renamed files first in one transaction.
	if len(toDelete) > 0 {
		tx, err := st.BeginTx(ctx)
		if err != nil {
			return failJob(err)
		}
		for _, p := range toDelete {
			if err := tx.DeleteFile(ctx, p); err != nil {
				tx.Rollback()
				return failJob(err)
			}
			res.FilesDeleted++
		}
		if err := tx.Commit(); err != nil {
			return failJob(err)
		}
	}

	// Stream blobs from git and ingest in bounded transactions to keep peak RAM flat.
	if len(toIndex) > 0 {
		tx, err := st.BeginTx(ctx)
		if err != nil {
			return failJob(err)
		}
		inBatch := 0

		streamErr := git.StreamBlobs(ctx, repo.Path, target.SHA, toIndex, git.MaxFileBytes, func(filePath string, content []byte) error {
			extracted, ok, err := reg.ExtractFile(filePath, content)
			if err != nil {
				return fmt.Errorf("extract %s: %w", filePath, err)
			}
			if !ok {
				return nil
			}
			frec := store.FileRecord{
				Path:          filePath,
				ContentHash:   extract.ContentHash(content),
				Language:      extracted.Language,
				SizeBytes:     len(content),
				LastCommitSHA: target.SHA,
			}
			if err := tx.ReplaceFileWithContracts(ctx, frec, extracted.Symbols, extracted.Edges, extracted.Chunks, extracted.Contracts); err != nil {
				return err
			}
			res.FilesIndexed++
			res.Symbols += len(extracted.Symbols)
			res.Chunks += len(extracted.Chunks)
			res.Contracts += len(extracted.Contracts)
			inBatch++

			if inBatch >= batchCommitSize {
				if err := tx.Commit(); err != nil {
					return err
				}
				tx, err = st.BeginTx(ctx)
				if err != nil {
					return err
				}
				inBatch = 0
			}
			return nil
		})
		if streamErr != nil {
			tx.Rollback()
			return failJob(streamErr)
		}
		if err := tx.Commit(); err != nil {
			return failJob(err)
		}
	}

	if err := st.ResolveEdges(ctx); err != nil {
		return failJob(err)
	}
	if err := st.SetMeta(ctx, "last_ast_sha", target.SHA); err != nil {
		return failJob(err)
	}

	staleCount, err := ReverifyNotes(ctx, st, config.CuratedNotesPath(home, wsName), repo.Name)
	if err != nil {
		return failJob(err)
	}
	res.StaleNotes = staleCount

	job.Status = "done"
	job.LastError = ""
	_ = st.UpsertSyncJob(ctx, job)

	res.Duration = time.Since(started)
	return res, nil
}

func listIndexedFiles(ctx context.Context, st *store.Store) ([]string, error) {
	rows, err := st.DB().QueryContext(ctx, `SELECT path FROM files`)
	if err != nil {
		return nil, fmt.Errorf("list indexed files: %w", err)
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	return paths, rows.Err()
}
