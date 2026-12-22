package extract

import (
	"fmt"
	"path/filepath"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tsjs "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"

	"github.com/codic-yeeshu/vecmesh/internal/store"
)

type TSExtractor struct{}

func (e *TSExtractor) Languages() []string {
	return []string{"typescript", "tsx", "javascript", "jsx"}
}

func (e *TSExtractor) Extract(filePath string, content []byte) (ExtractResult, error) {
	lang := DetectLanguage(filePath)
	var tsLang *sitter.Language
	switch lang {
	case "typescript":
		tsLang = sitter.NewLanguage(tsts.LanguageTypescript())
	case "tsx":
		tsLang = sitter.NewLanguage(tsts.LanguageTSX())
	default:
		tsLang = sitter.NewLanguage(tsjs.Language())
	}

	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(tsLang); err != nil {
		return ExtractResult{}, fmt.Errorf("set %s grammar: %w", lang, err)
	}
	tree := parser.Parse(content, nil)
	if tree == nil {
		return ExtractResult{}, fmt.Errorf("parse %s %s: nil tree", lang, filePath)
	}
	defer tree.Close()

	var res ExtractResult
	modulePrefix := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	isJSXFile := lang == "tsx" || lang == "jsx"

	var visitStmt func(n *sitter.Node, exported bool)
	visitStmt = func(n *sitter.Node, exported bool) {
		if n == nil {
			return
		}
		switch n.Kind() {
		case "export_statement":
			for i := uint(0); i < n.NamedChildCount(); i++ {
				visitStmt(n.NamedChild(i), true)
			}

		case "function_declaration":
			name := nodeText(n.ChildByFieldName("name"), content)
			if name == "" {
				return
			}
			kind := "func"
			if isJSXFile && isUpperStart(name) {
				kind = "component"
			}
			symIdx := len(res.Symbols)
			res.Symbols = append(res.Symbols, store.SymbolRecord{
				FilePath:  filePath,
				Name:      name,
				Qualified: qualify(modulePrefix, name),
				Kind:      kind,
				Signature: firstLine(nodeText(n, content)),
				StartLine: int(n.StartPosition().Row) + 1,
				EndLine:   int(n.EndPosition().Row) + 1,
				Exported:  exported,
			})
			collectTSCallsAndRenders(n.ChildByFieldName("body"), content, filePath, symIdx, &res.Edges)

		case "class_declaration":
			className := nodeText(n.ChildByFieldName("name"), content)
			if className == "" {
				return
			}
			res.Symbols = append(res.Symbols, store.SymbolRecord{
				FilePath:  filePath,
				Name:      className,
				Qualified: qualify(modulePrefix, className),
				Kind:      "class",
				Signature: firstLine(nodeText(n, content)),
				StartLine: int(n.StartPosition().Row) + 1,
				EndLine:   int(n.EndPosition().Row) + 1,
				Exported:  exported,
			})
			body := n.ChildByFieldName("body")
			if body != nil {
				for i := uint(0); i < body.NamedChildCount(); i++ {
					m := body.NamedChild(i)
					if m.Kind() != "method_definition" {
						continue
					}
					mName := nodeText(m.ChildByFieldName("name"), content)
					if mName == "" {
						continue
					}
					mIdx := len(res.Symbols)
					res.Symbols = append(res.Symbols, store.SymbolRecord{
						FilePath:  filePath,
						Name:      mName,
						Qualified: className + "." + mName,
						Kind:      "method",
						Signature: firstLine(nodeText(m, content)),
						StartLine: int(m.StartPosition().Row) + 1,
						EndLine:   int(m.EndPosition().Row) + 1,
						Exported:  exported,
					})
					collectTSCallsAndRenders(m.ChildByFieldName("body"), content, filePath, mIdx, &res.Edges)
				}
			}

		case "interface_declaration", "type_alias_declaration":
			name := nodeText(n.ChildByFieldName("name"), content)
			if name == "" {
				return
			}
			kind := "type"
			if n.Kind() == "interface_declaration" {
				kind = "interface"
			}
			res.Symbols = append(res.Symbols, store.SymbolRecord{
				FilePath:  filePath,
				Name:      name,
				Qualified: qualify(modulePrefix, name),
				Kind:      kind,
				Signature: firstLine(nodeText(n, content)),
				StartLine: int(n.StartPosition().Row) + 1,
				EndLine:   int(n.EndPosition().Row) + 1,
				Exported:  exported,
			})

		case "lexical_declaration", "variable_declaration":
			for i := uint(0); i < n.NamedChildCount(); i++ {
				decl := n.NamedChild(i)
				if decl.Kind() != "variable_declarator" {
					continue
				}
				name := nodeText(decl.ChildByFieldName("name"), content)
				val := decl.ChildByFieldName("value")
				if name == "" || val == nil {
					continue
				}
				if val.Kind() != "arrow_function" && val.Kind() != "function_expression" && val.Kind() != "function" {
					continue
				}
				kind := "func"
				if isJSXFile && isUpperStart(name) {
					kind = "component"
				}
				symIdx := len(res.Symbols)
				res.Symbols = append(res.Symbols, store.SymbolRecord{
					FilePath:  filePath,
					Name:      name,
					Qualified: qualify(modulePrefix, name),
					Kind:      kind,
					Signature: firstLine(nodeText(decl, content)),
					StartLine: int(decl.StartPosition().Row) + 1,
					EndLine:   int(decl.EndPosition().Row) + 1,
					Exported:  exported,
				})
				collectTSCallsAndRenders(val.ChildByFieldName("body"), content, filePath, symIdx, &res.Edges)
			}
		}
	}

	root := tree.RootNode()
	for i := uint(0); i < root.NamedChildCount(); i++ {
		visitStmt(root.NamedChild(i), false)
	}
	return res, nil
}

func collectTSCallsAndRenders(body *sitter.Node, src []byte, filePath string, symIdx int, edges *[]store.EdgeRecord) {
	if body == nil {
		return
	}
	seen := make(map[string]bool)
	add := func(dst, edgeType string, line int) {
		if dst == "" {
			return
		}
		key := fmt.Sprintf("%s:%s:%d", edgeType, dst, line)
		if seen[key] {
			return
		}
		seen[key] = true
		*edges = append(*edges, store.EdgeRecord{
			SrcSymbolIndex: symIdx,
			DstName:        dst,
			EdgeType:       edgeType,
			FilePath:       filePath,
			Line:           line,
		})
	}

	walkNode(body, func(n *sitter.Node) bool {
		switch n.Kind() {
		case "call_expression":
			fn := n.ChildByFieldName("function")
			if fn == nil {
				return true
			}
			line := int(n.StartPosition().Row) + 1
			switch fn.Kind() {
			case "identifier":
				add(nodeText(fn, src), "CALLS", line)
			case "member_expression":
				add(nodeText(fn.ChildByFieldName("property"), src), "CALLS", line)
			}
		case "jsx_opening_element", "jsx_self_closing_element":
			nameNode := n.ChildByFieldName("name")
			tag := nodeText(nameNode, src)
			// Only PascalCase tags are React components (skip lowercase HTML tags like div/span).
			if isUpperStart(tag) {
				add(tag, "RENDERS", int(n.StartPosition().Row)+1)
			}
		}
		return true
	})
}
