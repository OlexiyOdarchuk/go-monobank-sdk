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
// handler, or a handler of the SDK, in a test and are never sent by the SDK.
var notSent = []string{"monobanktest", "internal/inprogress/inprogresstest"}

// TestEveryRequestHasUserAgent fails for a function that builds an HTTP
// request and has no path to the SDK's User-Agent. There are two paths: the
// function names the User-Agent header itself, or hands the request to the
// shared client, whose Do sets it and which, unlike http.Client.Do, takes
// more than the request. Either may be in a function of the same package
// that it calls.
//
// It reads the syntax only, so it does not prove that the header is sent:
// the tests of each client do that. It is here for a new request that
// takes neither path. Its limits:
//   - a client is told by the name of its field (h, http or client) or as
//     DefaultClient; Get and the like on a client under another name are
//     not seen;
//   - a function that builds a request without the header passes if it also
//     sets the header of another one, or calls a function of its package
//     that sets one, methods being told apart by name only;
//   - the header has to be named by the literal "User-Agent": a constant is
//     not followed, so such a site fails;
//   - a vendor directory in the working tree is read like the SDK's code.
func TestEveryRequestHasUserAgent(t *testing.T) {
	if testing.Short() {
		t.Skip("reads the sources")
	}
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
				case *ast.ValueSpec:
					if isHTTP(n.Type, pkg, "Request") {
						fn.sites = append(fn.sites, n.Pos())
					}
				case *ast.CallExpr:
					switch f := genericCallee(n.Fun).(type) {
					case *ast.Ident:
						fn.calls = append(fn.calls, f.Name)
						if f.Name == "new" && len(n.Args) == 1 && isHTTP(n.Args[0], pkg, "Request") {
							fn.sites = append(fn.sites, n.Pos())
						}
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
					if sends := []string{"Get", "Head", "Post", "PostForm"}; isHTTP(n.Fun, pkg, sends...) || onClient(n.Fun, sends) {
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

// genericCallee returns f for the callee f[T] or f[T, U], and e for any other.
func genericCallee(e ast.Expr) ast.Expr {
	switch index := e.(type) {
	case *ast.IndexExpr:
		return index.X
	case *ast.IndexListExpr:
		return index.X
	}

	return e
}

func isHTTP(e ast.Expr, pkg string, names ...string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || pkg == "" {
		return false
	}
	x, ok := sel.X.(*ast.Ident)

	return ok && x.Name == pkg && slices.Contains(names, sel.Sel.Name)
}

// onClient reports whether e is one of the methods names on something that
// is an *http.Client by its name: a field h, http or client, as the
// packages of the SDK call it, or DefaultClient. A plain variable h does
// not count: it is an http.Header in several places.
func onClient(e ast.Expr, names []string) bool {
	method, ok := e.(*ast.SelectorExpr)
	if !ok || !slices.Contains(names, method.Sel.Name) {
		return false
	}
	client, ok := method.X.(*ast.SelectorExpr)

	return ok && slices.Contains([]string{"h", "http", "client", "DefaultClient"}, client.Sel.Name)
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
		{"generic helper", `func f() { ` + build + `g[T](req) }; func g[T any](r R) { c.Do(r, nil, 200) }`, 1, 0},
		{"generic helper of two types", `func f() { ` + build + `g[T, U](req) }; func g[T, U any](r R) { c.Do(r, nil, 200) }`, 1, 0},
		{"generic helper that does not set it", `func f() { ` + build + `g[T](req) }; func g[T any](r R) { c.Do(r) }`, 1, 1},
		{"helper that does not set it", `func f() { ` + build + `g(req) }; func g(r R) { c.Do(r) }`, 1, 1},
		{"two functions", `func f() { ` + build + `c.Do(req, nil, 200) }; func g() { ` + build + `c.Do(req) }`, 2, 1},
		{"literal", `func f() { c.Do(&http.Request{}) }`, 1, 1},
		{"Get", `func f() { http.Get(u) }`, 1, 1},
		{"Post beside the shared client", `func f() { c.Do(req, nil, 200); http.Post(u, "", nil) }`, 1, 1},
		{"Get on a field h", `func f() { c.h.Get(u) }`, 1, 1},
		{"Head on a field http", `func f() { c.http.Head(u) }`, 1, 1},
		{"Post on a field client", `func f() { c.client.Post(u, "", nil) }`, 1, 1},
		{"PostForm on DefaultClient", `func f() { http.DefaultClient.PostForm(u, nil) }`, 1, 1},
		{"Get on a field beside the shared client", `func f() { c.Do(req, nil, 200); c.h.Get(u) }`, 1, 1},
		{"Get of a header", `func f() { h.Get("Accept"); r.Header.Get("Accept") }`, 0, 0},
		{"new", `func f() { r := new(http.Request); c.Do(r) }`, 1, 1},
		{"new with the header", `func f() { r := new(http.Request); r.Header.Set("User-Agent", ua); c.Do(r) }`, 1, 0},
		{"new of another type", `func f() { new(http.Client) }`, 0, 0},
		{"variable", `func f() { var r http.Request; c.Do(&r) }`, 1, 1},
		{"variable of a pointer", `func f() { var r *http.Request; c.Do(r) }`, 0, 0},
		{"header named by a constant", `const ua = "User-Agent"; func f() { ` + build + `req.Header.Set(ua, v) }`, 1, 1},
		{"in a variable", `var f = func() { ` + build + `c.Do(req) }`, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, form := range []string{"package p\nimport \"net/http\"\n%s", "package p\nimport web \"net/http\"\n%s"} {
				src := fmt.Sprintf(form, tc.src)
				if strings.Contains(form, "web ") {
					// The package, not a field of that name.
					src = strings.NewReplacer(".http.", ".http.", "http.", "web.").Replace(src)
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
