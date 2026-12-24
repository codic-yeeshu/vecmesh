package extract

import (
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/codic-yeeshu/vecmesh/internal/store"
)

const (
	maxContractsPerFile = 200
	maxSnippetBytes     = 160
)

// ContractExtractor is the pluggable service-boundary extraction interface per ARCHITECTURE.md §7.
type ContractExtractor interface {
	Name() string
	Matches(filePath string, language string) bool
	ExtractContracts(filePath string, content []byte, syms []store.SymbolRecord) ([]store.ContractRecord, error)
}

func defaultContractExtractors() []ContractExtractor {
	return []ContractExtractor{
		&tsContractExtractor{},
		&goContractExtractor{},
		&pyContractExtractor{},
		&specContractExtractor{},
	}
}

var (
	reTemplateBase  = regexp.MustCompile(`^\$\{([^}]+)\}`)
	reHTTPParam     = regexp.MustCompile(`(\$\{[^}]+\}|\{[^}]+\}|<[^>]+>|:[A-Za-z_][A-Za-z0-9_]*|\[(?:\.\.\.)?[A-Za-z_][A-Za-z0-9_]*\])`)
	reMultiSlash    = regexp.MustCompile(`/+`)
	reURLSchemeHost = regexp.MustCompile(`^https?://[^/\s"'` + "`" + `]+`)
)

// NormalizeHTTPPath normalizes dynamic HTTP route templates and client URLs into one canonical form:
//
//	"/api/v1/orders/${id}?expand=1" -> "/api/v1/orders/{param}"
//	"/api/v1/orders/:id"            -> "/api/v1/orders/{param}"
//	"/api/v1/orders/{order_id}"     -> "/api/v1/orders/{param}"
//	"/api/v1/orders/<int:id>"       -> "/api/v1/orders/{param}"
//	"app/api/orders/[id]/route.ts"  -> "/api/orders/{param}"
//
// Returns (normalizedPath, baseHint, ok) where baseHint is any leading env var or origin URL
// (used with workspace.yaml base_url_map to disambiguate target services).
func NormalizeHTTPPath(raw string) (string, string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}

	var baseHint string
	if m := reTemplateBase.FindStringSubmatch(s); len(m) == 2 {
		baseHint = extractEnvHint(m[1])
		s = strings.TrimPrefix(s, m[0])
	}
	if m := reURLSchemeHost.FindString(s); m != "" {
		if u, err := url.Parse(s); err == nil {
			if baseHint == "" {
				baseHint = strings.ToLower(u.Scheme + "://" + u.Host)
			}
			s = u.Path
		} else {
			if baseHint == "" {
				baseHint = strings.ToLower(m)
			}
			s = strings.TrimPrefix(s, m)
		}
	}

	// Strip query string and fragment.
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if s == "" || !strings.HasPrefix(s, "/") {
		// Allow bare relative API segments only when a baseHint was stripped (e.g., "${API_URL}orders").
		if baseHint != "" && s != "" && !strings.ContainsAny(s, " \t\n") {
			s = "/" + s
		} else {
			return "", "", false
		}
	}
	// Reject obvious non-URL strings (comments, spaces, regexes).
	if strings.ContainsAny(s, " \t\r\n") {
		return "", "", false
	}

	s = reHTTPParam.ReplaceAllString(s, "{param}")
	s = reMultiSlash.ReplaceAllString(s, "/")
	if len(s) > 1 {
		s = strings.TrimRight(s, "/")
	}
	s = strings.ToLower(s)
	if s == "" {
		return "", "", false
	}
	return s, baseHint, true
}

func extractEnvHint(expr string) string {
	expr = strings.TrimSpace(expr)
	// e.g. process.env.ORDER_API_URL, import.meta.env.VITE_API_URL, os.Getenv("ORDER_API_URL")
	for _, sep := range []string{".", `"`, `'`, "(", ")"} {
		expr = strings.ReplaceAll(expr, sep, " ")
	}
	parts := strings.Fields(expr)
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

// enclosingSymbolIndex finds the innermost symbol whose line range contains line (1-indexed), or -1.
func enclosingSymbolIndex(syms []store.SymbolRecord, line int) int {
	best := -1
	bestSpan := int(^uint(0) >> 1)
	for i, s := range syms {
		if line >= s.StartLine && line <= s.EndLine {
			span := s.EndLine - s.StartLine
			if span < bestSpan {
				best = i
				bestSpan = span
			}
		}
	}
	return best
}

// nextSymbolIndex finds the first symbol starting on or shortly after line (useful for decorators).
func nextSymbolIndex(syms []store.SymbolRecord, line int) int {
	for i, s := range syms {
		if s.StartLine >= line && s.StartLine <= line+5 {
			return i
		}
	}
	return enclosingSymbolIndex(syms, line)
}

// handlerSymbolIndex resolves a handler identifier referenced on a route-registration line
// (e.g. `r.POST("/orders/:id", CreateOrderHandler)` -> CreateOrderHandler instead of SetupRoutes).
func handlerSymbolIndex(syms []store.SymbolRecord, lineText string, lineNum int) int {
	// Look only after the first comma where route handlers are passed.
	if comma := strings.IndexByte(lineText, ','); comma >= 0 {
		rest := lineText[comma+1:]
		for i, s := range syms {
			if s.Name == "" {
				continue
			}
			if idx := strings.Index(rest, s.Name); idx >= 0 {
				beforeOK := idx == 0 || !isIdentChar(rest[idx-1])
				afterIdx := idx + len(s.Name)
				afterOK := afterIdx == len(rest) || !isIdentChar(rest[afterIdx])
				if beforeOK && afterOK {
					return i
				}
			}
		}
	}
	return enclosingSymbolIndex(syms, lineNum)
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func appendUniqueContract(out []store.ContractRecord, seen map[string]bool, c store.ContractRecord) []store.ContractRecord {
	if len(out) >= maxContractsPerFile || c.NormalizedTarget == "" {
		return out
	}
	if len(c.SchemaSnippet) > maxSnippetBytes {
		c.SchemaSnippet = c.SchemaSnippet[:maxSnippetBytes]
	}
	key := c.Direction + "|" + c.Protocol + "|" + c.Method + "|" + c.NormalizedTarget + "|" + strings.TrimSpace(c.SchemaSnippet)
	if seen[key] {
		return out
	}
	seen[key] = true
	return append(out, c)
}

// ---------------- TypeScript / JavaScript Contract Extractor ----------------

type tsContractExtractor struct{}

func (e *tsContractExtractor) Name() string { return "ts-js" }
func (e *tsContractExtractor) Matches(_ string, lang string) bool {
	switch lang {
	case "typescript", "tsx", "javascript", "jsx":
		return true
	}
	return false
}

var (
	reTSExpressRoute  = regexp.MustCompile(`\b(?:app|router|fastify|server)\.(get|post|put|patch|delete|all)\s*\(\s*['"` + "`" + `]([^'"` + "`" + `]+)['"` + "`" + `]`)
	reTSNestCtrl      = regexp.MustCompile(`@Controller\s*\(\s*['"]([^'"]*)['"]\s*\)`)
	reTSNestMethod    = regexp.MustCompile(`@(Get|Post|Put|Patch|Delete|All)\s*\(\s*(?:['"]([^'"]*)['"])?\s*\)`)
	reTSFetch         = regexp.MustCompile(`\bfetch\s*\(\s*['"` + "`" + `]([^'"` + "`" + `]+)['"` + "`" + `]`)
	reTSFetchMethod   = regexp.MustCompile(`method\s*:\s*['"]([A-Za-z]+)['"]`)
	reTSAxiosMethod   = regexp.MustCompile(`\baxios\.(get|post|put|patch|delete)\s*(?:<[^>]*>)?\s*\(\s*['"` + "`" + `]([^'"` + "`" + `]+)['"` + "`" + `]`)
	reTSAxiosObjURL   = regexp.MustCompile(`\burl\s*:\s*['"` + "`" + `]([^'"` + "`" + `]+)['"` + "`" + `]`)
	reTSTRPCClient    = regexp.MustCompile(`\btrpc\.([A-Za-z0-9_.]+)\.(useQuery|useMutation|query|mutate)\b`)
	reTSTRPCProc      = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*:\s*(?:publicProcedure|protectedProcedure|procedure)\b[^;\n]*\.(query|mutation)\b`)
	reTSNextExport    = regexp.MustCompile(`export\s+(?:async\s+)?function\s+(GET|POST|PUT|PATCH|DELETE)\b`)
	reTSServerAction  = regexp.MustCompile(`export\s+(?:async\s+)?function\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reTSGraphQLOp     = regexp.MustCompile(`\b(query|mutation)\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
)

func (e *tsContractExtractor) ExtractContracts(filePath string, content []byte, syms []store.SymbolRecord) ([]store.ContractRecord, error) {
	lines := strings.Split(string(content), "\n")
	var out []store.ContractRecord
	seen := make(map[string]bool)
	normPath := strings.TrimPrefix(path.Clean(filePath), "./")

	// 1. Next.js App Router: app/api/.../route.{ts,js}
	if nextRoute, ok := nextAppAPIRoute(normPath); ok {
		for i, line := range lines {
			if m := reTSNextExport.FindStringSubmatch(line); len(m) == 2 {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "http",
					Method:           strings.ToUpper(m[1]),
					NormalizedTarget: nextRoute,
					SymbolIndex:      enclosingSymbolIndex(syms, i+1),
					FilePath:         filePath,
					Line:             i + 1,
				})
			}
		}
	}

	// 2. Next.js Pages Router: pages/api/.../*.{ts,js}
	if pagesRoute, ok := nextPagesAPIRoute(normPath); ok {
		out = appendUniqueContract(out, seen, store.ContractRecord{
			Direction:        "provides",
			Protocol:         "http",
			Method:           "ANY",
			NormalizedTarget: pagesRoute,
			SymbolIndex:      firstExportedOrZero(syms),
			FilePath:         filePath,
			Line:             1,
		})
	}

	// 3. Next.js Server Actions ('use server')
	isServerAction := len(lines) > 0 && (strings.Contains(lines[0], `'use server'`) || strings.Contains(lines[0], `"use server"`))
	if isServerAction {
		for i, line := range lines {
			if m := reTSServerAction.FindStringSubmatch(line); len(m) == 2 {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "rpc",
					Method:           "ACTION",
					NormalizedTarget: "action:" + m[1],
					SymbolIndex:      enclosingSymbolIndex(syms, i+1),
					FilePath:         filePath,
					Line:             i + 1,
				})
			}
		}
	}

	nestPrefix := ""
	for i, line := range lines {
		ln := i + 1
		// NestJS controller prefix
		if m := reTSNestCtrl.FindStringSubmatch(line); len(m) == 2 {
			nestPrefix = "/" + strings.Trim(m[1], "/")
			if nestPrefix == "/" {
				nestPrefix = ""
			}
		}
		if m := reTSNestMethod.FindStringSubmatch(line); len(m) == 3 {
			raw := nestPrefix + "/" + strings.TrimPrefix(m[2], "/")
			if p, _, ok := NormalizeHTTPPath(raw); ok {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "http",
					Method:           strings.ToUpper(m[1]),
					NormalizedTarget: p,
					SymbolIndex:      nextSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln,
				})
			}
		}

		// Express / Fastify route handlers
		if m := reTSExpressRoute.FindStringSubmatch(line); len(m) == 3 {
			if p, _, ok := NormalizeHTTPPath(m[2]); ok {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "http",
					Method:           strings.ToUpper(m[1]),
					NormalizedTarget: p,
					SymbolIndex:      handlerSymbolIndex(syms, line, ln),
					FilePath:         filePath,
					Line:             ln,
				})
			}
		}

		// Outbound fetch(...)
		if m := reTSFetch.FindStringSubmatch(line); len(m) == 2 {
			if p, hint, ok := NormalizeHTTPPath(m[1]); ok {
				method := "GET"
				// Inspect current and next 4 lines for method: 'POST' etc.
				window := joinLines(lines, i, 5)
				if mm := reTSFetchMethod.FindStringSubmatch(window); len(mm) == 2 {
					method = strings.ToUpper(mm[1])
				}
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "consumes",
					Protocol:         "http",
					Method:           method,
					NormalizedTarget: p,
					SymbolIndex:      enclosingSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln,
					SchemaSnippet:    hint,
				})
			}
		}

		// Outbound axios.<method>(...)
		if m := reTSAxiosMethod.FindStringSubmatch(line); len(m) == 3 {
			if p, hint, ok := NormalizeHTTPPath(m[2]); ok {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "consumes",
					Protocol:         "http",
					Method:           strings.ToUpper(m[1]),
					NormalizedTarget: p,
					SymbolIndex:      enclosingSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln,
					SchemaSnippet:    hint,
				})
			}
		} else if strings.Contains(line, "axios(") {
			window := joinLines(lines, i, 5)
			if um := reTSAxiosObjURL.FindStringSubmatch(window); len(um) == 2 {
				if p, hint, ok := NormalizeHTTPPath(um[1]); ok {
					method := "GET"
					if mm := reTSFetchMethod.FindStringSubmatch(window); len(mm) == 2 {
						method = strings.ToUpper(mm[1])
					}
					out = appendUniqueContract(out, seen, store.ContractRecord{
						Direction:        "consumes",
						Protocol:         "http",
						Method:           method,
						NormalizedTarget: p,
						SymbolIndex:      enclosingSymbolIndex(syms, ln),
						FilePath:         filePath,
						Line:             ln,
						SchemaSnippet:    hint,
					})
				}
			}
		}

		// tRPC client/server
		if m := reTSTRPCClient.FindStringSubmatch(line); len(m) == 3 {
			op := "QUERY"
			if strings.Contains(strings.ToLower(m[2]), "mutat") {
				op = "MUTATION"
			}
			out = appendUniqueContract(out, seen, store.ContractRecord{
				Direction:        "consumes",
				Protocol:         "rpc",
				Method:           op,
				NormalizedTarget: "trpc:" + strings.ToLower(m[1]),
				SymbolIndex:      enclosingSymbolIndex(syms, ln),
				FilePath:         filePath,
				Line:             ln,
			})
		}
		if m := reTSTRPCProc.FindStringSubmatch(line); len(m) == 3 {
			out = appendUniqueContract(out, seen, store.ContractRecord{
				Direction:        "provides",
				Protocol:         "rpc",
				Method:           strings.ToUpper(m[2]),
				NormalizedTarget: "trpc:" + strings.ToLower(m[1]),
				SymbolIndex:      enclosingSymbolIndex(syms, ln),
				FilePath:         filePath,
				Line:             ln,
			})
		}

		// GraphQL client operations inside gql`...`
		if strings.Contains(line, "gql`") || strings.Contains(line, "graphql(") {
			window := joinLines(lines, i, 6)
			if m := reTSGraphQLOp.FindStringSubmatch(window); len(m) == 3 {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "consumes",
					Protocol:         "graphql",
					Method:           strings.ToUpper(m[1]),
					NormalizedTarget: strings.ToLower(m[2]),
					SymbolIndex:      enclosingSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln,
				})
			}
		}
	}
	return out, nil
}

func nextAppAPIRoute(normPath string) (string, bool) {
	base := path.Base(normPath)
	if !strings.HasPrefix(base, "route.") {
		return "", false
	}
	idx := strings.Index(normPath, "app/api/")
	if idx < 0 {
		return "", false
	}
	sub := normPath[idx+len("app"):]
	sub = strings.TrimSuffix(sub, "/"+base)
	p, _, ok := NormalizeHTTPPath(sub)
	return p, ok
}

func nextPagesAPIRoute(normPath string) (string, bool) {
	idx := strings.Index(normPath, "pages/api/")
	if idx < 0 {
		return "", false
	}
	sub := normPath[idx+len("pages"):]
	ext := path.Ext(sub)
	sub = strings.TrimSuffix(sub, ext)
	sub = strings.TrimSuffix(sub, "/index")
	p, _, ok := NormalizeHTTPPath(sub)
	return p, ok
}

func firstExportedOrZero(syms []store.SymbolRecord) int {
	for i, s := range syms {
		if s.Exported {
			return i
		}
	}
	if len(syms) > 0 {
		return 0
	}
	return -1
}

// ---------------- Go Contract Extractor ----------------

type goContractExtractor struct{}

func (e *goContractExtractor) Name() string               { return "go" }
func (e *goContractExtractor) Matches(_ string, l string) bool { return l == "go" }

var (
	reGoGroup        = regexp.MustCompile(`\.Group\s*\(\s*"([^"]+)"`)
	reGoHandleFunc   = regexp.MustCompile(`\.(?:HandleFunc|Handle)\s*\(\s*"([^"]+)"`)
	reGoMuxRoute     = regexp.MustCompile(`\.(GET|POST|PUT|PATCH|DELETE|Get|Post|Put|Patch|Delete)\s*\(\s*"([^"]+)"`)
	reGoHTTPClient   = regexp.MustCompile(`\bhttp\.(Get|Post)\s*\(\s*(?:([A-Za-z0-9_.\(\)"]+)\s*\+\s*)?"([^"]+)"`)
	reGoHTTPNewReq   = regexp.MustCompile(`\bhttp\.NewRequest(?:WithContext)?\s*\([^,]*,?\s*(?:http\.Method(Get|Post|Put|Patch|Delete)|"(GET|POST|PUT|PATCH|DELETE)")\s*,\s*(?:([A-Za-z0-9_.\(\)"]+)\s*\+\s*)?"([^"]+)"`)
	reGoGRPCProvide  = regexp.MustCompile(`\bRegister([A-Za-z0-9_]+)Server\s*\(`)
	reGoGRPCConsume  = regexp.MustCompile(`\bNew([A-Za-z0-9_]+)Client\s*\(`)
)

func (e *goContractExtractor) ExtractContracts(filePath string, content []byte, syms []store.SymbolRecord) ([]store.ContractRecord, error) {
	lines := strings.Split(string(content), "\n")
	var out []store.ContractRecord
	seen := make(map[string]bool)

	groupPrefix := ""
	for i, line := range lines {
		ln := i + 1
		if m := reGoGroup.FindStringSubmatch(line); len(m) == 2 {
			groupPrefix = "/" + strings.Trim(m[1], "/")
			if groupPrefix == "/" {
				groupPrefix = ""
			}
		}

		// net/http HandleFunc / Handle (supports Go 1.22 "POST /orders/{id}" syntax)
		if m := reGoHandleFunc.FindStringSubmatch(line); len(m) == 2 {
			method, rawPath := splitGoHTTPPattern(m[1])
			if p, _, ok := NormalizeHTTPPath(rawPath); ok {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "http",
					Method:           method,
					NormalizedTarget: p,
					SymbolIndex:      handlerSymbolIndex(syms, line, ln),
					FilePath:         filePath,
					Line:             ln,
				})
			}
		}

		// Gin / Echo / Chi routes
		if m := reGoMuxRoute.FindStringSubmatch(line); len(m) == 3 {
			rawPath := m[2]
			if groupPrefix != "" && !strings.HasPrefix(rawPath, groupPrefix) {
				rawPath = groupPrefix + "/" + strings.TrimPrefix(rawPath, "/")
			}
			if p, _, ok := NormalizeHTTPPath(rawPath); ok {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "http",
					Method:           strings.ToUpper(m[1]),
					NormalizedTarget: p,
					SymbolIndex:      handlerSymbolIndex(syms, line, ln),
					FilePath:         filePath,
					Line:             ln,
				})
			}
		}

		// Outbound http.Get / http.Post
		if m := reGoHTTPClient.FindStringSubmatch(line); len(m) == 4 {
			if p, hint, ok := NormalizeHTTPPath(m[3]); ok {
				if hint == "" && m[2] != "" {
					hint = extractEnvHint(m[2])
				}
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "consumes",
					Protocol:         "http",
					Method:           strings.ToUpper(m[1]),
					NormalizedTarget: p,
					SymbolIndex:      enclosingSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln,
					SchemaSnippet:    hint,
				})
			}
		}

		// Outbound http.NewRequest / http.NewRequestWithContext
		if m := reGoHTTPNewReq.FindStringSubmatch(line); len(m) == 5 {
			method := strings.ToUpper(m[1])
			if method == "" {
				method = strings.ToUpper(m[2])
			}
			if p, hint, ok := NormalizeHTTPPath(m[4]); ok {
				if hint == "" && m[3] != "" {
					hint = extractEnvHint(m[3])
				}
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "consumes",
					Protocol:         "http",
					Method:           method,
					NormalizedTarget: p,
					SymbolIndex:      enclosingSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln,
					SchemaSnippet:    hint,
				})
			}
		}

		// gRPC server & client registrations
		if m := reGoGRPCProvide.FindStringSubmatch(line); len(m) == 2 {
			out = appendUniqueContract(out, seen, store.ContractRecord{
				Direction:        "provides",
				Protocol:         "grpc",
				Method:           "RPC",
				NormalizedTarget: "grpc:" + strings.ToLower(m[1]),
				SymbolIndex:      enclosingSymbolIndex(syms, ln),
				FilePath:         filePath,
				Line:             ln,
			})
		}
		if m := reGoGRPCConsume.FindStringSubmatch(line); len(m) == 2 {
			out = appendUniqueContract(out, seen, store.ContractRecord{
				Direction:        "consumes",
				Protocol:         "grpc",
				Method:           "RPC",
				NormalizedTarget: "grpc:" + strings.ToLower(m[1]),
				SymbolIndex:      enclosingSymbolIndex(syms, ln),
				FilePath:         filePath,
				Line:             ln,
			})
		}
	}
	return out, nil
}

func splitGoHTTPPattern(pattern string) (string, string) {
	fields := strings.Fields(pattern)
	if len(fields) == 2 {
		switch strings.ToUpper(fields[0]) {
		case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
			return strings.ToUpper(fields[0]), fields[1]
		}
	}
	return "ANY", pattern
}

// ---------------- Python Contract Extractor ----------------

type pyContractExtractor struct{}

func (e *pyContractExtractor) Name() string               { return "python" }
func (e *pyContractExtractor) Matches(_ string, l string) bool { return l == "python" }

var (
	rePyFastAPI      = regexp.MustCompile(`@[A-Za-z_][A-Za-z0-9_]*\.(get|post|put|patch|delete)\s*\(\s*['"]([^'"]+)['"]`)
	rePyFlaskRoute   = regexp.MustCompile(`@[A-Za-z_][A-Za-z0-9_]*\.route\s*\(\s*['"]([^'"]+)['"](.*)`)
	rePyMethods      = regexp.MustCompile(`['"](GET|POST|PUT|PATCH|DELETE)['"]`)
	rePyRouterPrefix = regexp.MustCompile(`APIRouter\s*\([^)]*prefix\s*=\s*['"]([^'"]+)['"]`)
	rePyDjangoURL    = regexp.MustCompile(`\b(?:re_)?path\s*\(\s*r?['"]([^'"]+)['"]`)
	rePyHTTPClient   = regexp.MustCompile(`\b(?:requests|httpx|client)\.(get|post|put|patch|delete)\s*\(\s*f?['"]([^'"]+)['"]`)
	rePyKafkaProd    = regexp.MustCompile(`\.send\s*\(\s*['"]([A-Za-z0-9_.-]+)['"]`)
	rePyKafkaCons    = regexp.MustCompile(`KafkaConsumer\s*\(\s*['"]([A-Za-z0-9_.-]+)['"]`)
	rePyCeleryTask   = regexp.MustCompile(`@[A-Za-z_][A-Za-z0-9_]*\.task\b`)
	rePyCeleryDef    = regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	rePyCeleryCall   = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\.(?:delay|apply_async)\s*\(`)
)

func (e *pyContractExtractor) ExtractContracts(filePath string, content []byte, syms []store.SymbolRecord) ([]store.ContractRecord, error) {
	lines := strings.Split(string(content), "\n")
	var out []store.ContractRecord
	seen := make(map[string]bool)

	routerPrefix := ""
	isDjangoURLs := strings.HasSuffix(filePath, "urls.py")
	for i, line := range lines {
		ln := i + 1
		if m := rePyRouterPrefix.FindStringSubmatch(line); len(m) == 2 {
			routerPrefix = "/" + strings.Trim(m[1], "/")
			if routerPrefix == "/" {
				routerPrefix = ""
			}
		}

		// FastAPI / Flask decorators
		if m := rePyFastAPI.FindStringSubmatch(line); len(m) == 3 {
			raw := m[2]
			if routerPrefix != "" && !strings.HasPrefix(raw, routerPrefix) {
				raw = routerPrefix + "/" + strings.TrimPrefix(raw, "/")
			}
			if p, _, ok := NormalizeHTTPPath(raw); ok {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "http",
					Method:           strings.ToUpper(m[1]),
					NormalizedTarget: p,
					SymbolIndex:      nextSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln,
				})
			}
		}
		if m := rePyFlaskRoute.FindStringSubmatch(line); len(m) == 3 {
			if p, _, ok := NormalizeHTTPPath(m[1]); ok {
				methods := rePyMethods.FindAllStringSubmatch(m[2], -1)
				if len(methods) == 0 {
					out = appendUniqueContract(out, seen, store.ContractRecord{
						Direction:        "provides",
						Protocol:         "http",
						Method:           "GET",
						NormalizedTarget: p,
						SymbolIndex:      nextSymbolIndex(syms, ln),
						FilePath:         filePath,
						Line:             ln,
					})
				} else {
					for _, mm := range methods {
						out = appendUniqueContract(out, seen, store.ContractRecord{
							Direction:        "provides",
							Protocol:         "http",
							Method:           strings.ToUpper(mm[1]),
							NormalizedTarget: p,
							SymbolIndex:      nextSymbolIndex(syms, ln),
							FilePath:         filePath,
							Line:             ln,
						})
					}
				}
			}
		}

		// Django urls.py
		if isDjangoURLs {
			if m := rePyDjangoURL.FindStringSubmatch(line); len(m) == 2 {
				raw := "/" + strings.TrimLeft(m[1], "^/")
				raw = strings.TrimRight(raw, "$")
				if p, _, ok := NormalizeHTTPPath(raw); ok {
					out = appendUniqueContract(out, seen, store.ContractRecord{
						Direction:        "provides",
						Protocol:         "http",
						Method:           "ANY",
						NormalizedTarget: p,
						SymbolIndex:      handlerSymbolIndex(syms, line, ln),
						FilePath:         filePath,
						Line:             ln,
					})
				}
			}
		}

		// Outbound requests / httpx
		if m := rePyHTTPClient.FindStringSubmatch(line); len(m) == 3 {
			raw := m[2]
			// Convert Python f-string leading "{base_url}/orders/{id}" into "${base_url}/orders/{id}" so baseHint is captured.
			if strings.HasPrefix(raw, "{") {
				if closeIdx := strings.Index(raw, "}"); closeIdx > 1 && closeIdx+1 < len(raw) && raw[closeIdx+1] == '/' {
					raw = "$" + raw
				}
			}
			if p, hint, ok := NormalizeHTTPPath(raw); ok {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "consumes",
					Protocol:         "http",
					Method:           strings.ToUpper(m[1]),
					NormalizedTarget: p,
					SymbolIndex:      enclosingSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln,
					SchemaSnippet:    hint,
				})
			}
		}

		// Kafka producer / consumer
		if strings.Contains(line, "producer") || strings.Contains(line, "Producer") || strings.Contains(line, "kafka") {
			if m := rePyKafkaProd.FindStringSubmatch(line); len(m) == 2 {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "consumes", // publishes event to downstream subscribers
					Protocol:         "queue",
					Method:           "PUBLISH",
					NormalizedTarget: "topic:" + strings.ToLower(m[1]),
					SymbolIndex:      enclosingSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln,
				})
			}
		}
		if m := rePyKafkaCons.FindStringSubmatch(line); len(m) == 2 {
			out = appendUniqueContract(out, seen, store.ContractRecord{
				Direction:        "provides", // handles/consumes topic messages
				Protocol:         "queue",
				Method:           "SUBSCRIBE",
				NormalizedTarget: "topic:" + strings.ToLower(m[1]),
				SymbolIndex:      enclosingSymbolIndex(syms, ln),
				FilePath:         filePath,
				Line:             ln,
			})
		}

		// Celery tasks
		if rePyCeleryTask.MatchString(line) && i+1 < len(lines) {
			if dm := rePyCeleryDef.FindStringSubmatch(lines[i+1]); len(dm) == 2 {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "queue",
					Method:           "TASK",
					NormalizedTarget: "task:" + strings.ToLower(dm[1]),
					SymbolIndex:      nextSymbolIndex(syms, ln),
					FilePath:         filePath,
					Line:             ln + 1,
				})
			}
		}
		if m := rePyCeleryCall.FindStringSubmatch(line); len(m) == 2 {
			out = appendUniqueContract(out, seen, store.ContractRecord{
				Direction:        "consumes",
				Protocol:         "queue",
				Method:           "TASK",
				NormalizedTarget: "task:" + strings.ToLower(m[1]),
				SymbolIndex:      enclosingSymbolIndex(syms, ln),
				FilePath:         filePath,
				Line:             ln,
			})
		}
	}
	return out, nil
}

// ---------------- Protocol Specs Extractor (OpenAPI / Proto / GraphQL / SQL / Prisma) ----------------

type specContractExtractor struct{}

func (e *specContractExtractor) Name() string { return "specs" }
func (e *specContractExtractor) Matches(_ string, lang string) bool {
	switch lang {
	case "yaml", "json", "protobuf", "graphql", "sql", "prisma":
		return true
	}
	return false
}

var (
	reProtoService = regexp.MustCompile(`^\s*service\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reProtoRPC     = regexp.MustCompile(`^\s*rpc\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reGQLType      = regexp.MustCompile(`^\s*(?:extend\s+)?type\s+(Query|Mutation|Subscription)\b`)
	reGQLField     = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*(?:\([^)]*\))?\s*:`)
	reSQLTable     = regexp.MustCompile(`(?i)\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?["` + "`" + `]?([A-Za-z_][A-Za-z0-9_.]*)["` + "`" + `]?`)
	rePrismaModel  = regexp.MustCompile(`^\s*model\s+([A-Za-z_][A-Za-z0-9_]*)\s*\{`)
)

func (e *specContractExtractor) ExtractContracts(filePath string, content []byte, _ []store.SymbolRecord) ([]store.ContractRecord, error) {
	var out []store.ContractRecord
	seen := make(map[string]bool)
	lang := DetectLanguage(filePath)

	switch lang {
	case "yaml", "json":
		return extractOpenAPIContracts(filePath, content, lang), nil
	case "protobuf":
		lines := strings.Split(string(content), "\n")
		curSvc := ""
		for i, line := range lines {
			if m := reProtoService.FindStringSubmatch(line); len(m) == 2 {
				curSvc = strings.ToLower(m[1])
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "grpc",
					Method:           "RPC",
					NormalizedTarget: "grpc:" + curSvc,
					SymbolIndex:      -1,
					FilePath:         filePath,
					Line:             i + 1,
				})
				continue
			}
			if curSvc != "" {
				if m := reProtoRPC.FindStringSubmatch(line); len(m) == 2 {
					out = appendUniqueContract(out, seen, store.ContractRecord{
						Direction:        "provides",
						Protocol:         "grpc",
						Method:           "RPC",
						NormalizedTarget: "grpc:" + curSvc + "/" + strings.ToLower(m[1]),
						SymbolIndex:      -1,
						FilePath:         filePath,
						Line:             i + 1,
					})
				}
			}
		}
	case "graphql":
		lines := strings.Split(string(content), "\n")
		curOp := ""
		for i, line := range lines {
			if m := reGQLType.FindStringSubmatch(line); len(m) == 2 {
				curOp = strings.ToUpper(m[1])
				continue
			}
			if strings.Contains(line, "}") {
				curOp = ""
				continue
			}
			if curOp != "" {
				if m := reGQLField.FindStringSubmatch(line); len(m) == 2 {
					out = appendUniqueContract(out, seen, store.ContractRecord{
						Direction:        "provides",
						Protocol:         "graphql",
						Method:           curOp,
						NormalizedTarget: strings.ToLower(m[1]),
						SymbolIndex:      -1,
						FilePath:         filePath,
						Line:             i + 1,
					})
				}
			}
		}
	case "sql":
		lines := strings.Split(string(content), "\n")
		for i, line := range lines {
			if m := reSQLTable.FindStringSubmatch(line); len(m) == 2 {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "db",
					Method:           "TABLE",
					NormalizedTarget: "table:" + strings.ToLower(m[1]),
					SymbolIndex:      -1,
					FilePath:         filePath,
					Line:             i + 1,
				})
			}
		}
	case "prisma":
		lines := strings.Split(string(content), "\n")
		for i, line := range lines {
			if m := rePrismaModel.FindStringSubmatch(line); len(m) == 2 {
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "db",
					Method:           "TABLE",
					NormalizedTarget: "table:" + strings.ToLower(m[1]),
					SymbolIndex:      -1,
					FilePath:         filePath,
					Line:             i + 1,
				})
			}
		}
	}
	return out, nil
}

func extractOpenAPIContracts(filePath string, content []byte, lang string) []store.ContractRecord {
	// Quick pre-check so arbitrary config YAML/JSON files skip parsing.
	if !strings.Contains(string(content), "openapi") && !strings.Contains(string(content), "swagger") {
		return nil
	}
	var doc struct {
		OpenAPI string                            `yaml:"openapi" json:"openapi"`
		Swagger string                            `yaml:"swagger" json:"swagger"`
		Paths   map[string]map[string]interface{} `yaml:"paths" json:"paths"`
	}
	var err error
	if lang == "json" {
		err = json.Unmarshal(content, &doc)
	} else {
		err = yaml.Unmarshal(content, &doc)
	}
	if err != nil || (doc.OpenAPI == "" && doc.Swagger == "") || len(doc.Paths) == 0 {
		return nil
	}
	var out []store.ContractRecord
	seen := make(map[string]bool)
	for rawPath, ops := range doc.Paths {
		p, _, ok := NormalizeHTTPPath(rawPath)
		if !ok {
			continue
		}
		for method := range ops {
			m := strings.ToUpper(method)
			switch m {
			case "GET", "POST", "PUT", "PATCH", "DELETE":
				out = appendUniqueContract(out, seen, store.ContractRecord{
					Direction:        "provides",
					Protocol:         "http",
					Method:           m,
					NormalizedTarget: p,
					SymbolIndex:      -1,
					FilePath:         filePath,
					Line:             1,
				})
			}
		}
	}
	return out
}

func joinLines(lines []string, start, count int) string {
	end := start + count
	if end > len(lines) {
		end = len(lines)
	}
	return strings.Join(lines[start:end], "\n")
}
