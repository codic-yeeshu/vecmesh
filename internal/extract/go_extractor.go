package extract

import (
	"fmt"
	"strings"
	"unicode"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tsgo "github.com/tree-sitter/tree-sitter-go/bindings/go"

	"github.com/codic-yeeshu/vecmesh/internal/store"
)

type GoExtractor struct{}

func (e *GoExtractor) Languages() []string { return []string{"go"} }

func (e *GoExtractor) Extract(filePath string, content []byte) (ExtractResult, error) {
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(sitter.NewLanguage(tsgo.Language())); err != nil {
		return ExtractResult{}, fmt.Errorf("set go grammar: %w", err)
	}
	tree := parser.Parse(content, nil)
	if tree == nil {
		return ExtractResult{}, fmt.Errorf("parse go %s: nil tree", filePath)
	}
	defer tree.Close()

	root := tree.RootNode()
	pkgName := ""
	var res ExtractResult

	count := root.NamedChildCount()
	for i := uint(0); i < count; i++ {
		child := root.NamedChild(i)
		switch child.Kind() {
		case "package_clause":
			if id := findFirstKind(child, "package_identifier"); id != nil {
				pkgName = nodeText(id, content)
			}

		case "function_declaration":
			nameNode := child.ChildByFieldName("name")
			name := nodeText(nameNode, content)
			if name == "" {
				continue
			}
			qual := qualify(pkgName, name)
			symIdx := len(res.Symbols)
			res.Symbols = append(res.Symbols, store.SymbolRecord{
				FilePath:  filePath,
				Name:      name,
				Qualified: qual,
				Kind:      "func",
				Signature: firstLine(nodeText(child, content)),
				StartLine: int(child.StartPosition().Row) + 1,
				EndLine:   int(child.EndPosition().Row) + 1,
				Exported:  isGoExported(name),
			})
			collectGoCalls(child.ChildByFieldName("body"), content, filePath, symIdx, &res.Edges)

		case "method_declaration":
			nameNode := child.ChildByFieldName("name")
			name := nodeText(nameNode, content)
			if name == "" {
				continue
			}
			recv := extractGoReceiverType(child.ChildByFieldName("receiver"), content)
			qual := name
			if recv != "" {
				qual = recv + "." + name
			}
			qual = qualify(pkgName, qual)
			symIdx := len(res.Symbols)
			res.Symbols = append(res.Symbols, store.SymbolRecord{
				FilePath:  filePath,
				Name:      name,
				Qualified: qual,
				Kind:      "method",
				Signature: firstLine(nodeText(child, content)),
				StartLine: int(child.StartPosition().Row) + 1,
				EndLine:   int(child.EndPosition().Row) + 1,
				Exported:  isGoExported(name),
			})
			collectGoCalls(child.ChildByFieldName("body"), content, filePath, symIdx, &res.Edges)

		case "type_declaration":
			for j := uint(0); j < child.NamedChildCount(); j++ {
				spec := child.NamedChild(j)
				if spec.Kind() != "type_spec" {
					continue
				}
				name := nodeText(spec.ChildByFieldName("name"), content)
				if name == "" {
					continue
				}
				kind := "type"
				if tnode := spec.ChildByFieldName("type"); tnode != nil {
					switch tnode.Kind() {
					case "struct_type":
						kind = "struct"
					case "interface_type":
						kind = "interface"
					}
				}
				res.Symbols = append(res.Symbols, store.SymbolRecord{
					FilePath:  filePath,
					Name:      name,
					Qualified: qualify(pkgName, name),
					Kind:      kind,
					Signature: firstLine(nodeText(spec, content)),
					StartLine: int(spec.StartPosition().Row) + 1,
					EndLine:   int(spec.EndPosition().Row) + 1,
					Exported:  isGoExported(name),
				})
			}
		}
	}

	return res, nil
}

func collectGoCalls(body *sitter.Node, src []byte, filePath string, symIdx int, edges *[]store.EdgeRecord) {
	if body == nil {
		return
	}
	seen := make(map[string]bool)
	walkNode(body, func(n *sitter.Node) bool {
		if n.Kind() != "call_expression" {
			return true
		}
		fn := n.ChildByFieldName("function")
		if fn == nil {
			return true
		}
		var dst string
		switch fn.Kind() {
		case "identifier":
			dst = nodeText(fn, src)
		case "selector_expression":
			dst = nodeText(fn.ChildByFieldName("field"), src)
		}
		if dst != "" {
			line := int(n.StartPosition().Row) + 1
			key := fmt.Sprintf("%s:%d", dst, line)
			if !seen[key] {
				seen[key] = true
				*edges = append(*edges, store.EdgeRecord{
					SrcSymbolIndex: symIdx,
					DstName:        dst,
					EdgeType:       "CALLS",
					FilePath:       filePath,
					Line:           line,
				})
			}
		}
		return true
	})
}

func extractGoReceiverType(recv *sitter.Node, src []byte) string {
	if recv == nil {
		return ""
	}
	var out string
	walkNode(recv, func(n *sitter.Node) bool {
		if n.Kind() == "type_identifier" && out == "" {
			out = nodeText(n, src)
			return false
		}
		return true
	})
	return out
}

func findFirstKind(n *sitter.Node, kind string) *sitter.Node {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c.Kind() == kind {
			return c
		}
	}
	return nil
}

func isGoExported(name string) bool {
	for _, r := range name {
		return unicode.IsUpper(r)
	}
	return false
}

func qualify(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

func isUpperStart(s string) bool {
	s = strings.TrimSpace(s)
	for _, r := range s {
		return unicode.IsUpper(r)
	}
	return false
}
