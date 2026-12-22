package extract

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/codic-yeeshu/vecmesh/internal/store"
)

const (
	maxChunkLines     = 120
	chunkWindowLines  = 100
	chunkOverlapLines = 10
)

type ExtractResult struct {
	Language string
	Symbols  []store.SymbolRecord
	Edges    []store.EdgeRecord
	Chunks   []store.ChunkRecord
}

// SymbolExtractor is the pluggable language extraction interface per ARCHITECTURE.md.
type SymbolExtractor interface {
	Languages() []string
	Extract(filePath string, content []byte) (ExtractResult, error)
}

type Registry struct {
	byLang map[string]SymbolExtractor
}

func DefaultRegistry() *Registry {
	r := &Registry{byLang: make(map[string]SymbolExtractor)}
	r.Register(&GoExtractor{})
	r.Register(&TSExtractor{})
	r.Register(&PythonExtractor{})
	return r
}

func (r *Registry) Register(ext SymbolExtractor) {
	for _, lang := range ext.Languages() {
		r.byLang[lang] = ext
	}
}

func DetectLanguage(filePath string) string {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".go":
		return "go"
	case ".ts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".jsx":
		return "jsx"
	case ".py":
		return "python"
	case ".md", ".mdx":
		return "markdown"
	case ".sql":
		return "sql"
	case ".yaml", ".yml":
		return "yaml"
	case ".json":
		return "json"
	case ".toml":
		return "toml"
	case ".proto":
		return "protobuf"
	case ".graphql", ".gql":
		return "graphql"
	case ".prisma":
		return "prisma"
	case ".sh", ".bash", ".zsh":
		return "shell"
	default:
		base := strings.ToLower(filepath.Base(filePath))
		if base == "dockerfile" || base == "makefile" {
			return base
		}
		return ""
	}
}

// ExtractFile runs a registered Tree-sitter extractor if available, or falls back to
// line-bounded text chunking for supported text/config/doc files.
func (r *Registry) ExtractFile(filePath string, content []byte) (ExtractResult, bool, error) {
	lang := DetectLanguage(filePath)
	if lang == "" {
		return ExtractResult{}, false, nil
	}
	if ext, ok := r.byLang[lang]; ok {
		res, err := ext.Extract(filePath, content)
		if err != nil {
			return ExtractResult{}, false, err
		}
		res.Language = lang
		res.Chunks = buildChunks(filePath, content, res.Symbols)
		return res, true, nil
	}
	// Non-AST text/doc/spec files still get indexed into FTS5 chunks.
	res := ExtractResult{
		Language: lang,
		Chunks:   buildFallbackChunks(filePath, content),
	}
	return res, true, nil
}

func ContentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func buildChunks(filePath string, content []byte, symbols []store.SymbolRecord) []store.ChunkRecord {
	lines := strings.Split(string(content), "\n")
	if len(symbols) == 0 {
		return buildFallbackChunks(filePath, content)
	}

	var chunks []store.ChunkRecord
	for i, sym := range symbols {
		start := sym.StartLine
		end := sym.EndLine
		if start < 1 {
			start = 1
		}
		if end > len(lines) {
			end = len(lines)
		}
		if start > end {
			continue
		}
		if end-start+1 <= maxChunkLines {
			text := strings.Join(lines[start-1:end], "\n")
			chunks = append(chunks, store.ChunkRecord{
				FilePath:    filePath,
				SymbolIndex: i,
				ContentHash: ContentHash([]byte(text)),
				StartLine:   start,
				EndLine:     end,
				Text:        text,
			})
			continue
		}
		for cur := start; cur <= end; cur += chunkWindowLines - chunkOverlapLines {
			winEnd := cur + chunkWindowLines - 1
			if winEnd > end {
				winEnd = end
			}
			text := strings.Join(lines[cur-1:winEnd], "\n")
			chunks = append(chunks, store.ChunkRecord{
				FilePath:    filePath,
				SymbolIndex: i,
				ContentHash: ContentHash([]byte(text)),
				StartLine:   cur,
				EndLine:     winEnd,
				Text:        text,
			})
			if winEnd == end {
				break
			}
		}
	}
	if len(chunks) == 0 {
		return buildFallbackChunks(filePath, content)
	}
	return chunks
}

func buildFallbackChunks(filePath string, content []byte) []store.ChunkRecord {
	text := strings.TrimSpace(string(content))
	if text == "" {
		return nil
	}
	lines := strings.Split(string(content), "\n")
	var chunks []store.ChunkRecord
	const window = 80
	const overlap = 10
	for start := 1; start <= len(lines); start += window - overlap {
		end := start + window - 1
		if end > len(lines) {
			end = len(lines)
		}
		part := strings.TrimSpace(strings.Join(lines[start-1:end], "\n"))
		if part != "" {
			chunks = append(chunks, store.ChunkRecord{
				FilePath:    filePath,
				SymbolIndex: -1,
				ContentHash: ContentHash([]byte(part)),
				StartLine:   start,
				EndLine:     end,
				Text:        part,
			})
		}
		if end == len(lines) {
			break
		}
	}
	return chunks
}

func nodeText(n *sitter.Node, src []byte) string {
	if n == nil {
		return ""
	}
	start, end := n.StartByte(), n.EndByte()
	if end > uint(len(src)) || start > end {
		return ""
	}
	return string(src[start:end])
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if len(s) > 160 {
		return s[:160] + "..."
	}
	return s
}

func walkNode(n *sitter.Node, fn func(*sitter.Node) bool) {
	if n == nil || !fn(n) {
		return
	}
	count := n.NamedChildCount()
	for i := uint(0); i < count; i++ {
		walkNode(n.NamedChild(i), fn)
	}
}
