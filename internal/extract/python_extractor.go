package extract

import (
	"fmt"
	"path/filepath"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tspy "github.com/tree-sitter/tree-sitter-python/bindings/go"

	"github.com/codic-yeeshu/vecmesh/internal/store"
)

type PythonExtractor struct{}

func (e *PythonExtractor) Languages() []string { return []string{"python"} }

func (e *PythonExtractor) Extract(filePath string, content []byte) (ExtractResult, error) {
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(sitter.NewLanguage(tspy.Language())); err != nil {
		return ExtractResult{}, fmt.Errorf("set python grammar: %w", err)
	}
	tree := parser.Parse(content, nil)
	if tree == nil {
		return ExtractResult{}, fmt.Errorf("parse python %s: nil tree", filePath)
	}
	defer tree.Close()

	var res ExtractResult
	modulePrefix := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))

	var visit func(n *sitter.Node, className string)
	visit = func(n *sitter.Node, className string) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "decorated_definition":
			for i := uint(0); i < n.NamedChildCount(); i++ {
				visit(n.NamedChild(i), className)
			}

		case "class_definition":
			name := nodeText(n.ChildByFieldName("name"), content)
			if name == "" {
				return
			}
			res.Symbols = append(res.Symbols, store.SymbolRecord{
				FilePath:  filePath,
				Name:      name,
				Qualified: qualify(modulePrefix, name),
				Kind:      "class",
				Signature: firstLine(nodeText(n, content)),
				StartLine: int(n.StartPosition().Row) + 1,
				EndLine:   int(n.EndPosition().Row) + 1,
				Exported:  !strings.HasPrefix(name, "_"),
			})
			if body := n.ChildByFieldName("body"); body != nil {
				for i := uint(0); i < body.NamedChildCount(); i++ {
					visit(body.NamedChild(i), name)
				}
			}

		case "function_definition":
			name := nodeText(n.ChildByFieldName("name"), content)
			if name == "" {
				return
			}
			kind := "func"
			qual := qualify(modulePrefix, name)
			if className != "" {
				kind = "method"
				qual = className + "." + name
			}
			symIdx := len(res.Symbols)
			res.Symbols = append(res.Symbols, store.SymbolRecord{
				FilePath:  filePath,
				Name:      name,
				Qualified: qual,
				Kind:      kind,
				Signature: firstLine(nodeText(n, content)),
				StartLine: int(n.StartPosition().Row) + 1,
				EndLine:   int(n.EndPosition().Row) + 1,
				Exported:  !strings.HasPrefix(name, "_"),
			})
			collectPythonCalls(n.ChildByFieldName("body"), content, filePath, symIdx, className, &res.Edges)
		}
	}

	root := tree.RootNode()
	for i := uint(0); i < root.NamedChildCount(); i++ {
		visit(root.NamedChild(i), "")
	}
	return res, nil
}

func collectPythonCalls(body *sitter.Node, src []byte, filePath string, symIdx int, className string, edges *[]store.EdgeRecord) {
	if body == nil {
		return
	}
	seen := make(map[string]bool)
	walkNode(body, func(n *sitter.Node) bool {
		if n.Kind() != "call" {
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
		case "attribute":
			attr := nodeText(fn.ChildByFieldName("attribute"), src)
			obj := nodeText(fn.ChildByFieldName("object"), src)
			if obj == "self" && className != "" && attr != "" {
				dst = className + "." + attr
			} else {
				dst = attr
			}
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
