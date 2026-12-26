package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"

	"github.com/texhik/conclave/internal/llm"
)

type readSymbolTool struct{}

func (readSymbolTool) Name() string { return "read_symbol" }
func (readSymbolTool) Spec() llm.Tool {
	return llm.Tool{
		Name:        "read_symbol",
		Description: "Read one Go function, method, type or variable/const declaration with line numbers. Prefer this over reading an entire large file.",
		Parameters: schema(map[string]any{
			"path":   prop("string", "Go file path, relative to the workspace"),
			"symbol": prop("string", "Function, method, type, const or variable name"),
		}, "path", "symbol"),
	}
}

func (readSymbolTool) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	var in struct {
		Path   string `json:"path"`
		Symbol string `json:"symbol"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	in.Symbol = strings.TrimSpace(in.Symbol)
	if in.Symbol == "" {
		return "", fmt.Errorf("symbol is required")
	}
	p, err := safePath(env.Cwd, in.Path, env.Permissions)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, p, b, 0)
	if err != nil {
		return "", fmt.Errorf("parse Go file %s: %w", in.Path, err)
	}
	var names []string
	var startLine, endLine int
	add := func(name string, node ast.Node) {
		if name == "" {
			return
		}
		names = append(names, name)
		if name != in.Symbol {
			return
		}
		// For methods accept both Method and Receiver.Method.
		startLine = fset.Position(node.Pos()).Line
		endLine = fset.Position(node.End()).Line
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			add(d.Name.Name, d)
			if d.Recv != nil && len(d.Recv.List) > 0 {
				recv := receiverName(d.Recv.List[0].Type)
				if recv != "" {
					add(recv+"."+d.Name.Name, d)
				}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					add(s.Name.Name, s)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						add(n.Name, s)
					}
				}
			}
		}
	}
	if startLine == 0 {
		sort.Strings(names)
		if len(names) > 20 {
			names = names[:20]
		}
		return "", fmt.Errorf("symbol %q not found in %s; available: %s", in.Symbol, in.Path, strings.Join(names, ", "))
	}
	lines := strings.Split(string(b), "\n")
	if endLine > len(lines) {
		endLine = len(lines)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "symbol: %s\npath: %s\nlines: %d-%d\nversion: %s\n", in.Symbol, in.Path, startLine, endLine, fileVersion(string(b)))
	for i := startLine - 1; i < endLine; i++ {
		line := lines[i]
		if len(line) > 400 {
			line = line[:400] + "..."
		}
		fmt.Fprintf(&out, "%5d\t%s\n", i+1, line)
	}
	return clip(out.String(), 48_000), nil
}

func receiverName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return receiverName(t.X)
	case *ast.IndexExpr:
		return receiverName(t.X)
	case *ast.IndexListExpr:
		return receiverName(t.X)
	default:
		return ""
	}
}
