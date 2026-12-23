package git

import (
	"path"
	"strings"
)

var defaultIgnoredDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	".next":        true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	".pytest_cache": true,
	".mypy_cache":  true,
	"coverage":     true,
}

var defaultIgnoredFiles = map[string]bool{
	"package-lock.json": true,
	"yarn.lock":         true,
	"pnpm-lock.yaml":    true,
	"go.sum":            true,
	"cargo.lock":        true,
	"poetry.lock":       true,
	"credentials.json":  true,
}

var defaultIgnoredExts = map[string]bool{
	".lock":  true,
	".map":   true,
	".png":   true,
	".jpg":   true,
	".jpeg":  true,
	".gif":   true,
	".webp":  true,
	".ico":   true,
	".pdf":   true,
	".zip":   true,
	".tar":   true,
	".gz":    true,
	".zst":   true,
	".woff":  true,
	".woff2": true,
	".ttf":   true,
	".otf":   true,
	".eot":   true,
	".mp3":   true,
	".mp4":   true,
	".mov":   true,
	".wasm":  true,
	".exe":   true,
	".dll":   true,
	".so":    true,
	".dylib": true,
	".db":    true,
	".sqlite": true,
}

// IgnoreFilter applies hard secret exclusions, default noise ignores, and optional .vecmeshignore globs.
type IgnoreFilter struct {
	patterns []string
}

const (
	maxIgnorePatterns     = 512
	maxIgnorePatternBytes = 512
)

func NewIgnoreFilter(vecmeshignore []byte) *IgnoreFilter {
	f := &IgnoreFilter{}
	for _, line := range strings.Split(string(vecmeshignore), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || len(line) > maxIgnorePatternBytes {
			continue
		}
		f.patterns = append(f.patterns, strings.TrimPrefix(line, "/"))
		if len(f.patterns) >= maxIgnorePatterns {
			break
		}
	}
	return f
}

func (f *IgnoreFilter) ShouldIgnore(filePath string) bool {
	p := strings.TrimPrefix(path.Clean(filePath), "./")
	base := path.Base(p)
	lowerBase := strings.ToLower(base)

	// Hard-exclude secrets regardless of .gitignore or .vecmeshignore.
	if IsSecretPath(p) {
		return true
	}

	if defaultIgnoredFiles[lowerBase] {
		return true
	}
	if strings.HasSuffix(lowerBase, ".min.js") || strings.HasSuffix(lowerBase, ".min.css") {
		return true
	}
	if defaultIgnoredExts[strings.ToLower(path.Ext(lowerBase))] {
		return true
	}

	for _, seg := range strings.Split(p, "/") {
		if defaultIgnoredDirs[seg] {
			return true
		}
	}

	if f == nil {
		return false
	}
	for _, pat := range f.patterns {
		if strings.HasSuffix(pat, "/") {
			prefix := strings.TrimSuffix(pat, "/")
			if p == prefix || strings.HasPrefix(p, prefix+"/") || strings.Contains(p, "/"+prefix+"/") {
				return true
			}
			continue
		}
		if ok, _ := path.Match(pat, p); ok {
			return true
		}
		if ok, _ := path.Match(pat, base); ok {
			return true
		}
	}
	return false
}

// IsSecretPath hard-excludes credential and key files per CONVENTIONS.md.
func IsSecretPath(filePath string) bool {
	base := strings.ToLower(path.Base(filePath))
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	if base == "credentials.json" || strings.HasPrefix(base, "id_rsa") {
		return true
	}
	switch strings.ToLower(path.Ext(base)) {
	case ".pem", ".key", ".age":
		return true
	}
	return false
}
