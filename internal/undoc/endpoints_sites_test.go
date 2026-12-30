package undoc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clientPackages are the packages whose requests to the bank a report may
// name.
var clientPackages = map[string]Client{
	"bank": ClientBank, "personal": ClientPersonal, "corporate": ClientCorporate, "business": ClientBusiness,
	"acquiring": ClientAcquiring, "openbanking": ClientOpenBanking, "installment": ClientInstallment, "jar": ClientJar,
}

// otherPackages are the rest of the module's packages that hold paths of
// the bank, and why their requests are not in the table.
var otherPackages = map[string]string{
	".":             "path templates for the logs; it builds no request",
	"examples":      "programs, not the SDK",
	"internal":      "this table",
	"monobanktest":  "a fake server",
	"webhook/relay": "forwards, and its own client-info check, make no reports",
}

// routeExceptions are requests that are not in the table, as
// "package METHOD path", and why.
var routeExceptions = map[string]string{}

// routeParts are the ends that openbanking's paymentPath puts after a
// payment's path.
var routeParts = map[string]string{
	"/status":          "GET",
	"/authorisations":  "GET POST",
	"/authorisations/": "GET",
}

// notCalled are endpoints the specs have and the SDK does not call.
var notCalled = map[string]string{}

// TestEveryRouteIsInTheTable fails for a request whose method and path the
// endpoint table does not have, so that a new method of a client comes
// with a new row: without one its reports are never sent.
//
// It reads the syntax only. A path is a string expression that starts
// with "/" and has two segments or more; a part that is not a literal or a
// constant of the package stands for one id. It is checked with every
// http.Method constant of its function, or, in a function without one,
// with any method. A path built some other way is not seen; the check of
// notCalled shows it, as its row would look unused.
func TestEveryRouteIsInTheTable(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	packages := map[string][]*ast.File{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() && rel != "." {
			_, statErr := os.Stat(filepath.Join(path, "go.mod"))
			if d.Name() == "testdata" || d.Name()[0] == '.' || otherPackages[rel] != "" || statErr == nil {
				return fs.SkipDir
			}
		}
		pkg := filepath.ToSlash(filepath.Dir(rel))
		if d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") || otherPackages[pkg] != "" {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		packages[pkg] = append(packages[pkg], f)

		return nil
	}))

	used, excepted := map[string]bool{}, map[string]bool{}
	for pkg, files := range packages {
		client, ok := clientPackages[pkg]
		for _, r := range routesOf(files) {
			at := fset.Position(r.pos)
			if !ok {
				t.Errorf("%s: a path of the bank in %s: add the package to clientPackages or otherPackages", at, pkg)
				continue
			}
			if methods := routeParts[strings.TrimSuffix(r.path, idMark)]; methods != "" && client == ClientOpenBanking {
				for m := range strings.SplitSeq(methods, " ") {
					used[EndpointOf(client, m, paymentRoot+r.path).Where().String()] = true
				}
				continue
			}
			found := false
			for _, m := range r.methods {
				where := EndpointOf(client, m, r.path).Where()
				key := pkg + " " + m + " " + r.path
				switch {
				case where != UnlistedEndpoint:
					found, used[where.String()] = true, true
				case routeExceptions[key] != "":
					found, excepted[key] = true, true
				case !r.guessed:
					t.Errorf("%s: %s is not in the endpoint table: see scripts/check-undocumented.py, or add it to routeExceptions", at, key)
				}
			}
			if r.guessed && !found {
				t.Errorf("%s: %s %s is not in the endpoint table with any method", at, pkg, r.path)
			}
		}
	}
	for key := range routeExceptions {
		assert.True(t, excepted[key], "%s: no such request any more", key)
	}
	for i := range endpointRows {
		w := endpointRows[i].where()
		assert.NotEqual(t, used[w], notCalled[w] != "", "%s: called: %t, in notCalled: %t", w, used[w], notCalled[w] != "")
	}
}

const (
	idMark      = "ID"
	paymentRoot = "/ext/v2/payments/ID/ID"
)

type routeSite struct {
	path    string
	methods []string
	// guessed is set when the function names no method.
	guessed bool
	pos     token.Pos
}

var twoSegments = regexp.MustCompile(`^/[a-z][^/]*/[^/]`)

// routesOf lists the paths of the bank in the functions and constants of
// one package.
func routesOf(files []*ast.File) []routeSite {
	consts := map[string]ast.Expr{}
	for _, f := range files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, s := range gd.Specs {
				vs := s.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i < len(vs.Values) {
						consts[name.Name] = vs.Values[i]
					}
				}
			}
		}
	}
	var out []routeSite
	for _, f := range files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			methods := methodsIn(fd.Body)
			guessed := len(methods) == 0
			if guessed {
				methods = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				e, ok := n.(ast.Expr)
				if !ok {
					return true
				}
				switch e := e.(type) {
				case *ast.CallExpr:
					// limitkey.With names a rate limit, not a request.
					fn, ok := e.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					pkg, ok := fn.X.(*ast.Ident)

					return !ok || pkg.Name != "limitkey"
				case *ast.BinaryExpr, *ast.BasicLit, *ast.Ident:
				default:
					return true
				}
				path := pathOf(e, consts)
				if twoSegments.MatchString(path) || routeParts[strings.TrimSuffix(path, idMark)] != "" {
					out = append(out, routeSite{path: path, methods: methods, guessed: guessed, pos: e.Pos()})
				}
				_, sum := e.(*ast.BinaryExpr)

				// The parts of a sum are not paths of their own.
				return !sum || path == ""
			})
		}
	}

	return out
}

// pathOf is the path e builds, without its query, with idMark for each part
// that is not known; "" when e is not a sum of strings with a "/" in it.
func pathOf(e ast.Expr, consts map[string]ast.Expr) string {
	var b strings.Builder
	known := false
	var walk func(ast.Expr) bool
	walk = func(e ast.Expr) bool {
		switch e := e.(type) {
		case *ast.BinaryExpr:
			return e.Op == token.ADD && walk(e.X) && walk(e.Y)
		case *ast.BasicLit:
			s, err := strconv.Unquote(e.Value)
			if e.Kind != token.STRING || err != nil {
				return false
			}
			if b.String() == idMark && strings.HasPrefix(s, "/") {
				b.Reset() // a base address before the path
			}
			b.WriteString(s)
			known = true
		case *ast.Ident:
			if c, ok := consts[e.Name]; ok {
				return walk(c)
			}
			b.WriteString(idMark)
		default:
			b.WriteString(idMark)
		}

		return true
	}
	if !walk(e) || !known {
		return ""
	}
	path, _, _ := strings.Cut(b.String(), "?")

	return path
}

func methodsIn(body ast.Node) []string {
	names := map[string]string{
		"MethodGet": "GET", "MethodPost": "POST", "MethodPut": "PUT", "MethodPatch": "PATCH", "MethodDelete": "DELETE",
	}
	var out []string
	ast.Inspect(body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && names[sel.Sel.Name] != "" {
			out = append(out, names[sel.Sel.Name])
		}

		return true
	})
	slices.Sort(out)

	return slices.Compact(out)
}

func TestRoutesOf(t *testing.T) {
	const src = `package p
const base = prefix + "/v2/payments"
const prefix = "/ext"
func a(id string) {
	req(http.MethodGet, "/x/list", nil)
	uri := "/x/y?" + q.Encode()
	uri += "&a=" + id
	u := c.base + "/x/" + url.PathEscape(id) + "/state"
	limitkey.With(ctx, "/x/key")
	fail("not a path", "/", "a/b", 1+2)
}
func b() { doJSON(ctx, "/x/post") }
func c(id string) { req(http.MethodPost, http.MethodDelete, base + "/" + id, base) }
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.SkipObjectResolution)
	require.NoError(t, err)
	var got []string
	for _, r := range routesOf([]*ast.File{f}) {
		methods := strings.Join(r.methods, ",")
		if r.guessed {
			methods = "any"
		}
		got = append(got, methods+" "+r.path)
	}
	assert.Equal(t, []string{
		"GET /x/list", "GET /x/y", "GET /x/ID/state", "any /x/post", "DELETE,POST /ext/v2/payments/ID", "DELETE,POST /ext/v2/payments",
	}, got)
}
