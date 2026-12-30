package undoc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A report leaves out a query parameter that queryNames does not have, and
// nothing else would show that, so the list is checked against the sources.
func TestQueryNamesMatchTheClients(t *testing.T) {
	got := queryNamesInSources(t, filepath.Join("..", ".."))
	assert.Equal(t, got, queryNames)
}

// literalQuery finds a parameter written into a URL by hand.
var literalQuery = regexp.MustCompile(`[?&]([A-Za-z_]+)=`)

// queryNamesInSources lists, sorted, the query parameter names in the
// non-test sources of the root module: the first argument of Set and Add on
// anything but a header, the keys of url.Values literals and "?name=" in
// string literals.
func queryNamesInSources(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	add := func(e ast.Expr) {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			s, err := strconv.Unquote(lit.Value)
			require.NoError(t, err)
			names = append(names, s)
		}
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			// internal builds links to GitHub, the others are not the clients.
			if rel != "." && strings.HasPrefix(d.Name(), ".") || slices.Contains(
				[]string{"examples", "internal", "laravelmonobank", "otelmonobank", "testdata"}, rel) {
				return filepath.SkipDir
			}

			return nil
		}
		// jar.PayLink is a link for the payer's browser, not a request.
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			rel == filepath.Join("jar", "paylink.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				fn, ok := n.Fun.(*ast.SelectorExpr)
				if ok && (fn.Sel.Name == "Set" || fn.Sel.Name == "Add") && len(n.Args) == 2 && !isHeader(fn.X) {
					add(n.Args[0])
				}
			case *ast.CompositeLit:
				if typ, ok := n.Type.(*ast.SelectorExpr); ok && typ.Sel.Name == "Values" {
					for _, el := range n.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							add(kv.Key)
						}
					}
				}
			case *ast.BasicLit:
				if n.Kind == token.STRING {
					for _, m := range literalQuery.FindAllStringSubmatch(n.Value, -1) {
						names = append(names, m[1])
					}
				}
			}

			return true
		})

		return nil
	})
	require.NoError(t, err)
	slices.Sort(names)

	return slices.Compact(names)
}

// isHeader reports whether x is an http.Header by the name the SDK gives it:
// h, header or a Header field or method.
func isHeader(x ast.Expr) bool {
	switch x := x.(type) {
	case *ast.Ident:
		return x.Name == "h" || x.Name == "header"
	case *ast.SelectorExpr:
		return x.Sel.Name == "Header"
	case *ast.CallExpr:
		fn, ok := x.Fun.(*ast.SelectorExpr)

		return ok && fn.Sel.Name == "Header"
	}

	return false
}
