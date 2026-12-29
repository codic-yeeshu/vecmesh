package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

var validSlugRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// MachineConfig lives at ~/.vecmesh/config.yaml and is never synced to cloud.
type MachineConfig struct {
	DefaultWorkspace    string   `yaml:"default_workspace,omitempty"`
	UseDefaultWorkspace bool     `yaml:"use_default_workspace"`
	AI                  AIConfig `yaml:"ai"`
}

type AIConfig struct {
	EmbeddingProvider  string `yaml:"embedding_provider"`
	EmbeddingModel     string `yaml:"embedding_model"`
	EmbeddingDims      int    `yaml:"embedding_dims"`
	SummarizerProvider string `yaml:"summarizer_provider"`
	SummarizerModel    string `yaml:"summarizer_model,omitempty"`
	OllamaHost         string `yaml:"ollama_host,omitempty"`
	OpenAIBaseURL      string `yaml:"openai_base_url,omitempty"`
	GeminiAPIKey       string `yaml:"gemini_api_key,omitempty"`
	OpenAIAPIKey       string `yaml:"openai_api_key,omitempty"`
}

func (a AIConfig) EffectiveGeminiKey() string {
	if v := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")); v != "" {
		return v
	}
	return strings.TrimSpace(a.GeminiAPIKey)
}

func (a AIConfig) EffectiveOpenAIKey() string {
	if v := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); v != "" {
		return v
	}
	return strings.TrimSpace(a.OpenAIAPIKey)
}

func (a AIConfig) EffectiveOpenAIBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(a.OpenAIBaseURL); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://api.openai.com"
}

func (a AIConfig) EffectiveOllamaHost() string {
	if v := strings.TrimSpace(os.Getenv("OLLAMA_HOST")); v != "" {
		return strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(a.OllamaHost); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "http://localhost:11434"
}

// WorkspaceConfig lives at ~/.vecmesh/workspaces/<name>/workspace.yaml.
type WorkspaceConfig struct {
	Name       string            `yaml:"name"`
	Repos      []RepoConfig      `yaml:"repos"`
	Sync       SyncConfig        `yaml:"sync"`
	Policy     PolicyConfig      `yaml:"policy"`
	BaseURLMap map[string]string `yaml:"base_url_map,omitempty"` // env var or base URL prefix -> target repo name
}

type RepoConfig struct {
	Name   string `yaml:"name"`
	Path   string `yaml:"path"`
	Branch string `yaml:"branch"`
	Role   string `yaml:"role,omitempty"`
}

type SyncConfig struct {
	Provider   string `yaml:"provider"`             // none|s3|r2|gcs|minio
	Bucket     string `yaml:"bucket,omitempty"`
	Endpoint   string `yaml:"endpoint,omitempty"`   // custom S3-compatible endpoint (R2/MinIO/GCS)
	Region     string `yaml:"region,omitempty"`     // S3 region (default us-east-1 or auto for R2/GCS)
	Prefix     string `yaml:"prefix,omitempty"`     // optional bucket key prefix
	Encryption string `yaml:"encryption,omitempty"` // age
	AutoPush   bool   `yaml:"auto_push"`
}

type PolicyConfig struct {
	RecentMerges      int `yaml:"recent_merges"`
	DiffJumpThreshold int `yaml:"diff_jump_threshold"`
	DailyTokenBudget  int `yaml:"daily_token_budget,omitempty"`
}

// HomeDir returns VECMESH_HOME if set, else ~/.vecmesh.
func HomeDir() (string, error) {
	if v := strings.TrimSpace(os.Getenv("VECMESH_HOME")); v != "" {
		return filepath.Abs(v)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".vecmesh"), nil
}

func DefaultMachineConfig() MachineConfig {
	return MachineConfig{
		AI: AIConfig{
			EmbeddingProvider:  "gemini",
			EmbeddingModel:     "gemini-embedding-2",
			EmbeddingDims:      1536,
			SummarizerProvider: "gemini",
			SummarizerModel:    "gemini-3.5-flash-lite",
		},
	}
}

func DefaultWorkspaceConfig(name string) WorkspaceConfig {
	return WorkspaceConfig{
		Name: name,
		Sync: SyncConfig{
			Provider:   "none",
			Encryption: "age",
			AutoPush:   false,
		},
		Policy: PolicyConfig{
			RecentMerges:      20,
			DiffJumpThreshold: 50,
		},
	}
}

func ValidateSlug(label, s string) error {
	if !validSlugRe.MatchString(s) || strings.Contains(s, "..") {
		return fmt.Errorf("invalid %s %q: must match %s and contain no '..'", label, s, validSlugRe.String())
	}
	return nil
}

func MachineConfigPath(home string) string {
	return filepath.Join(home, "config.yaml")
}

func IdentityKeyPath(home string) string {
	return filepath.Join(home, "keys", "identity.age")
}

func WorkspaceDir(home, workspace string) string {
	return filepath.Join(home, "workspaces", workspace)
}

func WorkspaceConfigPath(home, workspace string) string {
	return filepath.Join(WorkspaceDir(home, workspace), "workspace.yaml")
}

func RepoDBPath(home, workspace, repoName string) string {
	return filepath.Join(WorkspaceDir(home, workspace), "data", repoName+".db")
}

func CuratedNotesPath(home, workspace string) string {
	return filepath.Join(WorkspaceDir(home, workspace), "curated", "notes.jsonl")
}

func CuratedLinksPath(home, workspace string) string {
	return filepath.Join(WorkspaceDir(home, workspace), "curated", "links.jsonl")
}

func WorkspaceLinksDBPath(home, workspace string) string {
	return filepath.Join(WorkspaceDir(home, workspace), "workspace-links.db")
}

func WorkerLogPath(home, workspace string) string {
	return filepath.Join(WorkspaceDir(home, workspace), "worker.log")
}

func LoadMachineConfig(home string) (MachineConfig, error) {
	cfg := DefaultMachineConfig()
	data, err := os.ReadFile(MachineConfigPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("read machine config: %w", err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse machine config: %w", err)
	}
	if cfg.AI.EmbeddingModel == "" {
		cfg.AI.EmbeddingModel = "gemini-embedding-2"
	}
	if cfg.AI.EmbeddingDims == 0 {
		cfg.AI.EmbeddingDims = 1536
	}
	if cfg.AI.EmbeddingProvider == "" {
		cfg.AI.EmbeddingProvider = "gemini"
	}
	if cfg.AI.SummarizerProvider == "" {
		cfg.AI.SummarizerProvider = "gemini"
	}
	if cfg.AI.SummarizerModel == "" && cfg.AI.SummarizerProvider == "gemini" {
		cfg.AI.SummarizerModel = "gemini-3.5-flash-lite"
	}
	return cfg, nil
}

func SaveMachineConfig(home string, cfg MachineConfig) error {
	return writeYAMLAtomic(MachineConfigPath(home), cfg, 0o600)
}

func InitWorkspace(home, name string) (WorkspaceConfig, error) {
	if err := ValidateSlug("workspace name", name); err != nil {
		return WorkspaceConfig{}, err
	}
	wsPath := WorkspaceConfigPath(home, name)
	if _, err := os.Stat(wsPath); err == nil {
		return WorkspaceConfig{}, fmt.Errorf("workspace %q already exists", name)
	}

	wsDir := WorkspaceDir(home, name)
	for _, sub := range []string{"data", "curated"} {
		if err := os.MkdirAll(filepath.Join(wsDir, sub), 0o700); err != nil {
			return WorkspaceConfig{}, fmt.Errorf("create workspace dir: %w", err)
		}
	}

	ws := DefaultWorkspaceConfig(name)
	if err := SaveWorkspace(home, ws); err != nil {
		return WorkspaceConfig{}, err
	}

	// Ensure machine config exists on disk without silently hijacking default_workspace.
	if _, err := os.Stat(MachineConfigPath(home)); errors.Is(err, os.ErrNotExist) {
		mc, err := LoadMachineConfig(home)
		if err != nil {
			return WorkspaceConfig{}, err
		}
		if err := SaveMachineConfig(home, mc); err != nil {
			return WorkspaceConfig{}, err
		}
	}
	return ws, nil
}

func LoadWorkspace(home, name string) (WorkspaceConfig, error) {
	if err := ValidateSlug("workspace name", name); err != nil {
		return WorkspaceConfig{}, err
	}
	data, err := os.ReadFile(WorkspaceConfigPath(home, name))
	if err != nil {
		return WorkspaceConfig{}, fmt.Errorf("read workspace %q: %w", name, err)
	}
	ws := DefaultWorkspaceConfig(name)
	if err := yaml.Unmarshal(data, &ws); err != nil {
		return WorkspaceConfig{}, fmt.Errorf("parse workspace %q: %w", name, err)
	}
	if ws.Name == "" {
		ws.Name = name
	}
	for i := range ws.Repos {
		if ws.Repos[i].Branch == "" {
			ws.Repos[i].Branch = "main"
		}
	}
	return ws, nil
}

func SaveWorkspace(home string, ws WorkspaceConfig) error {
	if err := ValidateSlug("workspace name", ws.Name); err != nil {
		return err
	}
	return writeYAMLAtomic(WorkspaceConfigPath(home, ws.Name), ws, 0o600)
}

func ListWorkspaces(home string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(home, "workspaces"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(WorkspaceConfigPath(home, e.Name())); err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// AddRepo registers a local git repository path in the workspace (idempotent update if name exists).
func (ws *WorkspaceConfig) AddRepo(repo RepoConfig) error {
	absPath, err := filepath.Abs(repo.Path)
	if err != nil {
		return fmt.Errorf("resolve repo path %q: %w", repo.Path, err)
	}
	if resolved, err := filepath.EvalSymlinks(absPath); err == nil {
		absPath = resolved
	}
	info, err := os.Stat(absPath)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("repo path %q is not an accessible directory", absPath)
	}
	if _, err := os.Stat(filepath.Join(absPath, ".git")); err != nil {
		return fmt.Errorf("repo path %q is not a git repository (missing .git)", absPath)
	}

	if repo.Name == "" {
		repo.Name = filepath.Base(absPath)
	}
	if err := ValidateSlug("repo name", repo.Name); err != nil {
		return err
	}
	if repo.Branch == "" {
		repo.Branch = "main"
	}
	repo.Path = absPath

	for i, existing := range ws.Repos {
		if existing.Name == repo.Name {
			ws.Repos[i] = repo
			return nil
		}
		if existing.Path == repo.Path {
			return fmt.Errorf("repo path %q already registered as %q", repo.Path, existing.Name)
		}
	}
	ws.Repos = append(ws.Repos, repo)
	return nil
}

func (ws WorkspaceConfig) FindRepo(name string) (RepoConfig, bool) {
	for _, r := range ws.Repos {
		if r.Name == name {
			return r, true
		}
	}
	return RepoConfig{}, false
}

// ResolveWorkspace finds the workspace to operate on using:
//  1. Explicit --workspace name (always wins).
//  2. Unambiguous match of cwd against a registered repository path.
//  3. Opt-in default_workspace fallback (only when use_default_workspace is true).
func ResolveWorkspace(home, explicit, cwd string) (WorkspaceConfig, string, error) {
	if explicit != "" {
		ws, err := LoadWorkspace(home, explicit)
		return ws, matchRepoForDir(ws, cwd), err
	}

	if cwd != "" {
		absCwd, err := filepath.Abs(cwd)
		if err == nil {
			if resolved, err := filepath.EvalSymlinks(absCwd); err == nil {
				absCwd = resolved
			}
			names, err := ListWorkspaces(home)
			if err == nil {
				type cwdMatch struct {
					ws       WorkspaceConfig
					repoName string
				}
				var matches []cwdMatch
				for _, name := range names {
					ws, err := LoadWorkspace(home, name)
					if err != nil {
						continue
					}
					if repoName := matchRepoForDir(ws, absCwd); repoName != "" {
						matches = append(matches, cwdMatch{ws: ws, repoName: repoName})
					}
				}
				if len(matches) == 1 {
					return matches[0].ws, matches[0].repoName, nil
				}
				if len(matches) > 1 {
					wsNames := make([]string, len(matches))
					for i, m := range matches {
						wsNames[i] = m.ws.Name
					}
					return WorkspaceConfig{}, "", fmt.Errorf(
						"repository %q belongs to multiple workspaces (%s); pass --workspace <name> (e.g. --workspace %s)",
						absCwd, strings.Join(wsNames, ", "), wsNames[0],
					)
				}
			}
		}
	}

	mc, err := LoadMachineConfig(home)
	if err != nil {
		return WorkspaceConfig{}, "", err
	}
	if mc.UseDefaultWorkspace && mc.DefaultWorkspace != "" {
		ws, err := LoadWorkspace(home, mc.DefaultWorkspace)
		if err == nil {
			return ws, matchRepoForDir(ws, cwd), nil
		}
	}

	names, err := ListWorkspaces(home)
	if err != nil {
		return WorkspaceConfig{}, "", err
	}
	if len(names) == 0 {
		return WorkspaceConfig{}, "", errors.New("no workspaces found; run 'vecmesh init <name>' first")
	}

	exampleWS := names[0]
	return WorkspaceConfig{}, "", fmt.Errorf(
		"not inside any registered VecMesh workspace repository.\n"+
			"Available workspaces: %s\n\n"+
			"Choose a workspace using one of:\n"+
			"  1. Pass --workspace <name>   (e.g. vecmesh status --workspace %s)\n"+
			"  2. cd into a registered repository directory\n"+
			"  3. Enable default workspace fallback:\n"+
			"       vecmesh config set default_workspace %s\n"+
			"       vecmesh config set use_default_workspace true",
		strings.Join(names, ", "), exampleWS, exampleWS,
	)
}

func matchRepoForDir(ws WorkspaceConfig, cwd string) string {
	if cwd == "" {
		return ""
	}
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(absCwd); err == nil {
		absCwd = resolved
	}
	bestLen := -1
	bestName := ""
	for _, r := range ws.Repos {
		rp := filepath.Clean(r.Path)
		if absCwd == rp || strings.HasPrefix(absCwd, rp+string(filepath.Separator)) {
			if len(rp) > bestLen {
				bestLen = len(rp)
				bestName = r.Name
			}
		}
	}
	return bestName
}

func writeYAMLAtomic(path string, v any, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create dir %s: %w", dir, err)
	}
	data, err := yaml.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal yaml %s: %w", path, err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}
