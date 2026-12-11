package money

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoFloatsInMoneyPath parses every non-test Go file across the money,
// ledger, applier, reconciler, and whopclient packages and fails if any
// float32 or float64 type appears in the financial write path.
func TestNoFloatsInMoneyPath(t *testing.T) {
	dirs := []string{
		".",
		filepath.Join("..", "ledger"),
		filepath.Join("..", "applier"),
		filepath.Join("..", "reconciler"),
		filepath.Join("..", "whopclient"),
	}

	fset := token.NewFileSet()
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir %s: %v", dir, err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			// applier/metrics.go exposes millisecond latency floats, not money.
			if filepath.Base(dir) == "applier" && name == "metrics.go" {
				continue
			}

			path := filepath.Join(dir, name)
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				ident, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				if ident.Name == "float32" || ident.Name == "float64" {
					pos := fset.Position(ident.Pos())
					t.Errorf("forbidden floating-point type %s found in money path at %s", ident.Name, pos)
				}
				return true
			})
		}
	}
}
