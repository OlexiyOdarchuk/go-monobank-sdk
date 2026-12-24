package monobank_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// notSent are the directories whose requests go to the caller's own
// handler in a test and are never sent by the SDK.
var notSent = []string{"monobanktest"}

// TestEveryRequestHasUserAgent fails for a function that builds an HTTP
// request and has no path to the SDK's User-Agent. There are two paths: the
// function names the User-Agent header itself, or hands the request to the
// shared client, whose Do sets it and which, unlike http.Client.Do, takes
// more than the request. Either may be in a function of the same package
// that it calls.
//
// It reads the syntax only, so it does not prove that the header is sent:
// the tests of each client do that. It is here for a new request that
// takes neither path.
func TestEveryRequestHasUserAgent(t *testing.T) {
	packages := map[string][]*ast.File{}
	fset := token.NewFileSet()
	require.NoError(t, filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "testdata" || path != "." && name[0] == '.' || slices.Contains(notSent, path) {
				return fs.SkipDir
			}

			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		packages[filepath.Dir(path)] = append(packages[filepath.Dir(path)], f)

		return nil
	}))

	sites := 0
	for _, files := range packages {
		found, bad := requestSites(fset, files)
		sites += found
		for _, at := range bad {
			t.Errorf("%s: this request has no path to the SDK's User-Agent", at)
		}
	}
	// So that a change that hides every site from the check fails it.
	assert.Greater(t, sites, 90)
}

// requestSites returns how many requests the functions of a package build
// and the positions of those with no path to the User-Agent.
func requestSites(fset *token.FileSet, files []*ast.File) (found int, bad []string) {
	type function struct {
		name  string
		sites []token.Pos // of requests that can still get the header
		calls []string
		sets  bool
	}
	var funcs []*function
	for _, file := range files {
		pkg := httpName(file)
		for _, decl := range file.Decls {
			fn := &function{}
			if d, ok := decl.(*ast.FuncDecl); ok {
				fn.name = d.Name.Name
			}
			funcs = append(funcs, fn)
			ast.Inspect(decl, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if s, err := strconv.Unquote(n.Value); err == nil && s == "User-Agent" {
						fn.sets = true
					}
				case *ast.CompositeLit:
					if isHTTP(n.Type, pkg, "Request") {
						fn.sites = append(fn.sites, n.Pos())
					}
				case *ast.CallExpr:
					switch f := n.Fun.(type) {
					case *ast.Ident:
						fn.calls = append(fn.calls, f.Name)
					case *ast.SelectorExpr:
						fn.calls = append(fn.calls, f.Sel.Name)
						if f.Sel.Name == "Do" && len(n.Args) > 1 {
							fn.sets = true
						}
					}
					if isHTTP(n.Fun, pkg, "NewRequest", "NewRequestWithContext") {
						fn.sites = append(fn.sites, n.Pos())
					}
					// These send a request nobody can set a header on.
					if isHTTP(n.Fun, pkg, "Get", "Head", "Post", "PostForm") {
						found++
						bad = append(bad, fset.Position(n.Pos()).String())
					}
				}

				return true
			})
		}
	}
	sets := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for _, fn := range funcs {
			fn.sets = fn.sets || slices.ContainsFunc(fn.calls, func(name string) bool { return sets[name] })
			// Do is told by its arguments, not by the name.
			if fn.sets && fn.name != "" && fn.name != "Do" && !sets[fn.name] {
				sets[fn.name], changed = true, true
			}
		}
	}
	for _, fn := range funcs {
		found += len(fn.sites)
		for _, pos := range fn.sites {
			if !fn.sets {
				bad = append(bad, fset.Position(pos).String())
			}
		}
	}

	return found, bad
}

// httpName is the name under which f imports net/http, or "".
func httpName(f *ast.File) string {
	for _, spec := range f.Imports {
		if spec.Path.Value != `"net/http"` {
			continue
		}
		if spec.Name != nil {
			return spec.Name.Name
		}

		return "http"
	}

	return ""
}

func isHTTP(e ast.Expr, pkg string, names ...string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || pkg == "" {
		return false
	}
	x, ok := sel.X.(*ast.Ident)

	return ok && x.Name == pkg && slices.Contains(names, sel.Sel.Name)
}

// The check itself: each source is the body of one file.
func TestRequestSites(t *testing.T) {
	const build = `req, _ := http.NewRequest("GET", u, nil); `
	for _, tc := range []struct {
		name, src  string
		found, bad int
	}{
		{"no request", `func f() { c.Do(req) }`, 0, 0},
		{"sent as it is", `func f() { ` + build + `c.Do(req) }`, 1, 1},
		{"with a context", `func f() { req, _ := http.NewRequestWithContext(ctx, "GET", u, nil); c.Do(req) }`, 1, 1},
		{"shared client", `func f() { ` + build + `c.Do(req, &out, 200) }`, 1, 0},
		{"header", `func f() { ` + build + `req.Header.Set("User-Agent", ua); c.Do(req) }`, 1, 0},
		{"another header", `func f() { ` + build + `req.Header.Set("Accept", ua); c.Do(req) }`, 1, 1},
		{"helper", `func f() { ` + build + `c.send(req) }; func (c *C) send(r *http.Request) { c.Do(r, nil, 200) }`, 1, 0},
		{"helper of a helper", `func f() { ` + build + `g(req) }; func g(r R) { h(r) }; func h(r R) { r.Header.Set("User-Agent", ua) }`, 1, 0},
		{"helper that does not set it", `func f() { ` + build + `g(req) }; func g(r R) { c.Do(r) }`, 1, 1},
		{"two functions", `func f() { ` + build + `c.Do(req, nil, 200) }; func g() { ` + build + `c.Do(req) }`, 2, 1},
		{"literal", `func f() { c.Do(&http.Request{}) }`, 1, 1},
		{"Get", `func f() { http.Get(u) }`, 1, 1},
		{"Post beside the shared client", `func f() { c.Do(req, nil, 200); http.Post(u, "", nil) }`, 1, 1},
		{"in a variable", `var f = func() { ` + build + `c.Do(req) }`, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, form := range []string{"package p\nimport \"net/http\"\n%s", "package p\nimport web \"net/http\"\n%s"} {
				src := fmt.Sprintf(form, tc.src)
				if strings.Contains(form, "web ") {
					src = strings.ReplaceAll(src, "http.", "web.")
				}
				fset := token.NewFileSet()
				file, err := parser.ParseFile(fset, "p.go", src, 0)
				require.NoError(t, err)
				found, bad := requestSites(fset, []*ast.File{file})
				assert.Equal(t, tc.found, found, src)
				assert.Len(t, bad, tc.bad, src)
			}
		})
	}
}
