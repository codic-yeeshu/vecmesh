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
	Language  string
	Symbols   []store.SymbolRecord
	Edges     []store.EdgeRecord
	Chunks    []store.ChunkRecord
	Contracts []store.ContractRecord
}

// SymbolExtractor is the pluggable language extraction interface per ARCHITECTURE.md.
type SymbolExtractor interface {
	Languages() []string
	Extract(filePath string, content []byte) (ExtractResult, error)
}

type Registry struct {
	byLang            map[string]SymbolExtractor
	contractExtractor []ContractExtractor
}

func DefaultRegistry() *Registry {
	r := &Registry{
		byLang:            make(map[string]SymbolExtractor),
		contractExtractor: defaultContractExtractors(),
	}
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

func (r *Registry) RegisterContractExtractor(ext ContractExtractor) {
	r.contractExtractor = append(r.contractExtractor, ext)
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
	var res ExtractResult
	if ext, ok := r.byLang[lang]; ok {
		var err error
		res, err = ext.Extract(filePath, content)
		if err != nil {
			return ExtractResult{}, false, err
		}
		res.Language = lang
		res.Chunks = buildChunks(filePath, content, res.Symbols)
	} else {
		// Non-AST text/doc/spec files still get indexed into FTS5 chunks.
		res = ExtractResult{
			Language: lang,
			Chunks:   buildFallbackChunks(filePath, content),
		}
	}
	for _, ce := range r.contractExtractor {
		if !ce.Matches(filePath, lang) {
			continue
		}
		if cs, err := ce.ExtractContracts(filePath, content, res.Symbols); err == nil && len(cs) > 0 {
			res.Contracts = append(res.Contracts, cs...)
		}
	}
	return res, true, nil
}

func ContentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

const (
	maxChunkBytes        = 8 * 1024
	maxChunksPerFile     = 200
	maxChunkBytesPerFile = 512 * 1024
)

func capChunkText(s string) string {
	if len(s) <= maxChunkBytes {
		return s
	}
	return s[:maxChunkBytes]
}

func buildChunks(filePath string, content []byte, symbols []store.SymbolRecord) []store.ChunkRecord {
	lines := strings.Split(string(content), "\n")
	if len(symbols) == 0 {
		return buildFallbackChunks(filePath, content)
	}

	var chunks []store.ChunkRecord
	totalBytes := 0
	appendChunk := func(symIdx, start, end int, text string) bool {
		if len(chunks) >= maxChunksPerFile || totalBytes >= maxChunkBytesPerFile {
			return false
		}
		text = capChunkText(text)
		chunks = append(chunks, store.ChunkRecord{
			FilePath:    filePath,
			SymbolIndex: symIdx,
			ContentHash: ContentHash([]byte(text)),
			StartLine:   start,
			EndLine:     end,
			Text:        text,
		})
		totalBytes += len(text)
		return true
	}

	for i, sym := range symbols {
		if len(chunks) >= maxChunksPerFile || totalBytes >= maxChunkBytesPerFile {
			break
		}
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
		// For container classes wrapping nested symbols, emit only the class header up to its first child
		// to prevent quadratic chunk amplification on deeply nested classes.
		if sym.Kind == "class" {
			firstChildStart := 0
			for j := i + 1; j < len(symbols); j++ {
				if symbols[j].StartLine > start && symbols[j].EndLine <= end {
					firstChildStart = symbols[j].StartLine
					break
				}
			}
			if firstChildStart > start {
				end = firstChildStart - 1
			}
		}
		if end-start+1 <= maxChunkLines {
			text := strings.Join(lines[start-1:end], "\n")
			if !appendChunk(i, start, end, text) {
				break
			}
			continue
		}
		for cur := start; cur <= end; cur += chunkWindowLines - chunkOverlapLines {
			winEnd := cur + chunkWindowLines - 1
			if winEnd > end {
				winEnd = end
			}
			text := strings.Join(lines[cur-1:winEnd], "\n")
			if !appendChunk(i, cur, winEnd, text) {
				break
			}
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
	totalBytes := 0
	const window = 80
	const overlap = 10
	for start := 1; start <= len(lines); start += window - overlap {
		if len(chunks) >= maxChunksPerFile || totalBytes >= maxChunkBytesPerFile {
			break
		}
		end := start + window - 1
		if end > len(lines) {
			end = len(lines)
		}
		part := capChunkText(strings.TrimSpace(strings.Join(lines[start-1:end], "\n")))
		if part != "" {
			chunks = append(chunks, store.ChunkRecord{
				FilePath:    filePath,
				SymbolIndex: -1,
				ContentHash: ContentHash([]byte(part)),
				StartLine:   start,
				EndLine:     end,
				Text:        part,
			})
			totalBytes += len(part)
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
	for i := range n.NamedChildCount() {
		walkNode(n.NamedChild(i), fn)
	}
}
