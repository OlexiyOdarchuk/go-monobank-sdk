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
	if testing.Short() {
		t.Skip("reads the sources")
	}
	got := queryNamesInSources(t, filepath.Join("..", ".."))
	assert.Equal(t, got, queryNames)
}

// literalQuery finds a parameter written into a URL by hand.
var literalQuery = regexp.MustCompile(`[?&]([A-Za-z0-9_]+)=`)

// queryNamesInSources lists, sorted, the query parameter names in the
// non-test sources of the root module:
//
//   - the key of a two-argument Set or Add on anything but a header;
//   - the keys of url.Values literals;
//   - the key assigned by index to a url.Values variable;
//   - "?name=" and "&name=" in string literals.
//
// A key of the first three that is not a string literal fails the test.
//
// Types are read from declarations in the same file, not checked. A
// receiver is a header only when it is visibly one, so any other fails
// loudly. Not seen: an index assignment to url.Values that is a struct
// field or was returned by a function other than Query, and a name that
// reaches a URL otherwise, for example concatenated from parts.
func queryNamesInSources(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	fset := token.NewFileSet()
	add := func(key ast.Expr) {
		lit, ok := key.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			t.Errorf("%s: write the query parameter name as a string literal", fset.Position(key.Pos()))

			return
		}
		s, err := strconv.Unquote(lit.Value)
		require.NoError(t, err)
		names = append(names, s)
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
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				fn, ok := n.Fun.(*ast.SelectorExpr)
				if ok && (fn.Sel.Name == "Set" || fn.Sel.Name == "Add") && len(n.Args) == 2 &&
					!declaredAs(fn.X, "Header") && !isDedupAdd(n.Args) && !isBigAdd(n.Args) {
					add(n.Args[0])
				}
			case *ast.CompositeLit:
				if isNetType(n.Type, "Values") {
					for _, el := range n.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							add(kv.Key)
						}
					}
				}
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if ix, ok := lhs.(*ast.IndexExpr); ok && declaredAs(ix.X, "Values") {
						add(ix.Index)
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

// isNetType reports whether typ is written as pkg.name, such as url.Values
// or http.Header.
func isNetType(typ ast.Expr, name string) bool {
	sel, ok := typ.(*ast.SelectorExpr)

	return ok && sel.Sel.Name == name
}

// declaredAs reports whether x is visibly a url.Values ("Values") or an
// http.Header ("Header").
func declaredAs(x ast.Expr, name string) bool {
	switch x := x.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name == name // r.Header
	case *ast.CompositeLit:
		return isNetType(x.Type, name)
	case *ast.CallExpr:
		if fn, ok := x.Fun.(*ast.SelectorExpr); ok {
			// w.Header() and u.Query()
			return fn.Sel.Name == name || name == "Values" && fn.Sel.Name == "Query"
		}
		fn, ok := x.Fun.(*ast.Ident)

		return ok && fn.Name == "make" && len(x.Args) > 0 && isNetType(x.Args[0], name)
	case *ast.Ident:
		if x.Obj == nil {
			return false
		}
		switch decl := x.Obj.Decl.(type) {
		case *ast.Field:
			return isNetType(decl.Type, name)
		case *ast.ValueSpec:
			return isNetType(decl.Type, name)
		case *ast.AssignStmt:
			for i, lhs := range decl.Lhs {
				if id, ok := lhs.(*ast.Ident); ok && id.Obj == x.Obj && len(decl.Lhs) == len(decl.Rhs) {
					return declaredAs(decl.Rhs[i], name)
				}
			}
		}
	}

	return false
}

// isDedupAdd reports whether the arguments are those of Add(ctx, key) of a
// deduplication store, told by the name of the context.
func isDedupAdd(args []ast.Expr) bool {
	id, ok := args[0].(*ast.Ident)

	return ok && strings.HasSuffix(id.Name, "ctx")
}

// isBigAdd reports whether the arguments are those of big.Int.Add with a new
// number.
func isBigAdd(args []ast.Expr) bool {
	call, ok := args[1].(*ast.CallExpr)
	if !ok {
		return false
	}
	fn, ok := call.Fun.(*ast.SelectorExpr)

	return ok && fn.Sel.Name == "NewInt"
}
