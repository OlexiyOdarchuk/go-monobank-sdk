// Command endpoints checks site/src/data/endpoints-go.json, the endpoint map of the site,
// against the sources of the SDK. Run it from the repository root:
//
//	go run ./site/scripts/endpoints          check, exit code 1 on a problem
//	go run ./site/scripts/endpoints -write   also put the entries in order and refresh "bank"
//
// The route of a method (its HTTP method and path) is written in the file by hand: the path
// is put together at run time, so it cannot be read from the source with certainty. The rest
// is checked, so that a new, renamed or removed method fails the build of the site:
//
//   - every exported method of a Client that takes a context has an entry, or is one of
//     helpers, which only call other methods of the map;
//   - every entry names a method that exists;
//   - its route is in the endpoint table of internal/undoc (testdata/undocumented), and every
//     route of that table has an entry;
//   - the HTTP method and the fixed segments of the path occur in the method or in the
//     functions of its package that it calls;
//   - "bank", the link to the bank's documentation, is the first one of the method's godoc.
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	dataFile  = "site/src/data/endpoints-go.json"
	tableFile = "internal/undoc/endpoints_gen.go"
)

var packages = []string{"acquiring", "bank", "business", "corporate", "installment", "jar", "openbanking", "personal"}

// helpers make no request of their own kind: they repeat or page a method of the map.
var helpers = map[string]bool{
	"acquiring.Client.SubscriptionListAll":     true,
	"acquiring.Client.SubscriptionPaymentsAll": true,
	"business.Client.ContactsAll":              true,
	"business.Client.SearchContactsAll":        true,
	"business.Client.StatementAll":             true,
	"corporate.Client.GrantsIter":              true,
	"corporate.Client.TransactionsRange":       true,
	"corporate.Client.TransactionsRangeIter":   true,
	"openbanking.Client.TransactionsAll":       true,
	"personal.Client.TransactionsRange":        true,
	"personal.Client.TransactionsRangeIter":    true,
}

type entry struct {
	API     string `json:"api"`
	Method  string `json:"method"`
	Path    string `json:"path"`
	Package string `json:"package"`
	Item    string `json:"item"`
	Bank    string `json:"bank,omitempty"`
}

func (e entry) route() string { return e.Method + " " + e.Path }

func main() {
	write := flag.Bool("write", false, "rewrite the file")
	flag.Parse()
	if err := run(*write); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(write bool) error {
	old, err := os.ReadFile(dataFile)
	if err != nil {
		return err
	}
	var entries []entry
	if err := json.Unmarshal(old, &entries); err != nil {
		return fmt.Errorf("%s: %w", dataFile, err)
	}
	table, err := routes()
	if err != nil {
		return err
	}

	var problems []string
	problem := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	methods := map[string]*method{}
	for _, pkg := range packages {
		if err := scan(pkg, methods); err != nil {
			return err
		}
	}
	mapped, used := map[string]bool{}, map[string]bool{}
	for i := range entries {
		e := &entries[i]
		name := e.Package + "." + e.Item
		m := methods[name]
		switch {
		case m == nil:
			problem("%s: no such method of a client", name)

			continue
		case mapped[name]:
			problem("%s: listed twice", name)
		case !table[e.route()]:
			problem("%s: %s is not in the endpoint table of internal/undoc", name, e.route())
		}
		mapped[name], used[e.route()] = true, true
		e.Bank = m.bank
		if missing := m.missing(e); len(missing) > 0 {
			problem("%s: the source has no %s of %s", name, strings.Join(missing, ", "), e.route())
		}
	}
	for name := range methods {
		if !mapped[name] && !helpers[name] {
			problem("%s: has no entry", name)
		}
	}
	for name := range helpers {
		if methods[name] == nil {
			problem("%s: is in helpers, and there is no such method", name)
		}
	}
	for route := range table {
		if !used[route] {
			problem("%s: is in the endpoint table and has no entry", route)
		}
	}
	if len(problems) > 0 {
		slices.Sort(problems)

		return fmt.Errorf("%s:\n  %s", dataFile, strings.Join(problems, "\n  "))
	}

	slices.SortStableFunc(entries, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.API, b.API), cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Method, b.Method), cmp.Compare(a.Item, b.Item))
	})
	fresh, err := render(entries)
	if err != nil {
		return err
	}
	if write {
		return os.WriteFile(dataFile, fresh, 0o644)
	}
	if !bytes.Equal(old, fresh) {
		return fmt.Errorf("%s: not in order or an old link: go run ./site/scripts/endpoints -write", dataFile)
	}
	fmt.Printf("endpoints: %d methods, %d routes\n", len(entries), len(table))

	return nil
}

// render writes one entry a line, so that a diff shows the methods that changed.
func render(entries []entry) ([]byte, error) {
	var out bytes.Buffer
	out.WriteString("[\n")
	for i, e := range entries {
		var line bytes.Buffer
		enc := json.NewEncoder(&line)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(e); err != nil {
			return nil, err
		}
		out.WriteString("  ")
		out.Write(bytes.TrimSpace(line.Bytes()))
		if i < len(entries)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString("]\n")

	return out.Bytes(), nil
}

var tableRow = regexp.MustCompile(`(?m)^\t\{"([A-Z]+)", "(/[^"]*)", `)

func routes() (map[string]bool, error) {
	src, err := os.ReadFile(tableFile)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	for _, m := range tableRow.FindAllSubmatch(src, -1) {
		found[string(m[1])+" "+string(m[2])] = true
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("%s: no rows found", tableFile)
	}

	return found, nil
}

// method is what the source says of one method of a client.
type method struct {
	bank string
	// text holds the string literals and the names of the http.Method constants in the method
	// and in the functions of the package it calls.
	text []string
}

func (m *method) missing(e *entry) []string {
	var missing []string
	for _, seg := range append(strings.Split(e.Path, "/"), "Method"+e.Method) {
		if seg == "" || strings.HasPrefix(seg, "{") {
			continue
		}
		if !slices.ContainsFunc(m.text, func(s string) bool { return strings.Contains(strings.ToLower(s), strings.ToLower(seg)) }) {
			missing = append(missing, seg)
		}
	}

	return missing
}

var link = regexp.MustCompile(`https://[^\s)>\]]+`)

func scan(pkg string, methods map[string]*method) error {
	parsed, err := parser.ParseDir(token.NewFileSet(), pkg, func(f fs.FileInfo) bool {
		return !strings.HasSuffix(f.Name(), "_test.go")
	}, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	bodies, consts := map[string][]*ast.FuncDecl{}, map[string]ast.Node{}
	var clients []*ast.FuncDecl
	for _, f := range parsed[pkg].Files {
		for _, decl := range f.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				bodies[decl.Name.Name] = append(bodies[decl.Name.Name], decl)
				if receiver(decl) == "Client" && decl.Name.IsExported() && takesContext(decl) {
					clients = append(clients, decl)
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					if v, ok := spec.(*ast.ValueSpec); ok {
						for _, name := range v.Names {
							consts[name.Name] = v
						}
					}
				}
			}
		}
	}
	for _, fn := range clients {
		m := &method{bank: link.FindString(strings.ReplaceAll(fn.Doc.Text(), "\n", " "))}
		m.bank = strings.TrimRight(m.bank, ".,;")
		seen := map[ast.Node]bool{}
		var walk func(n ast.Node)
		walk = func(n ast.Node) {
			if seen[n] {
				return
			}
			seen[n] = true
			ast.Inspect(n, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if s, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil {
						m.text = append(m.text, s)
					}
				case *ast.Ident:
					if strings.HasPrefix(n.Name, "Method") {
						m.text = append(m.text, n.Name)
					}
					if c := consts[n.Name]; c != nil {
						walk(c)
					}
					for _, called := range bodies[n.Name] {
						walk(called)
					}
				}

				return true
			})
		}
		walk(fn)
		methods[pkg+".Client."+fn.Name.Name] = m
	}

	return nil
}

func receiver(fn *ast.FuncDecl) string {
	if fn.Recv == nil {
		return ""
	}
	t := fn.Recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name
	}

	return ""
}

func takesContext(fn *ast.FuncDecl) bool {
	if len(fn.Type.Params.List) == 0 {
		return false
	}
	sel, ok := fn.Type.Params.List[0].Type.(*ast.SelectorExpr)

	return ok && sel.Sel.Name == "Context"
}
