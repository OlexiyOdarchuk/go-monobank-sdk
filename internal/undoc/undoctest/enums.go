// Package undoctest holds checks for tests of packages that register
// their models with internal/undoc. It parses source, so only tests
// import it.
package undoctest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strconv"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// MissingEnums parses the Go files in dir, the package pkgPath, and
// lists the constants and variables of every enum type of that package
// registered in reg whose value reg does not know, as "Name = value". A
// forgotten constant would make the SDK report a documented value as
// unknown.
//
// It reads declarations typed as T, as an alias of T (type A = T), or
// converted with T("x") or (T)("x"), in const and var blocks, including
// iota-style repeats. It cannot see:
//   - values that are not a string literal (a concatenation, another
//     constant): it lists them as "(not a string literal)", so the test
//     fails until they are written as literals;
//   - constants of T declared in other packages, or of a defined type
//     based on T (type U T), which is another type and is checked only
//     when registered itself;
//   - files excluded by build constraints are parsed too, so a value
//     there still counts.
func MissingEnums(dir, pkgPath string, reg *undoc.Registry) ([]string, error) {
	types := map[string]reflect.Type{}
	for _, t := range reg.EnumTypes() {
		if t.PkgPath() == pkgPath {
			types[t.Name()] = t
		}
	}
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, dir, nil, 0) //nolint:staticcheck // go/packages would be a new dependency
	if err != nil {
		return nil, fmt.Errorf("undoctest: parse %s: %w", dir, err)
	}
	for _, pkg := range pkgs {
		addAliases(pkg, types)
	}
	var missing []string
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			for _, decl := range file.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.CONST && gd.Tok != token.VAR {
					continue
				}
				missing = append(missing, constBlock(gd, types, reg)...)
			}
		}
	}
	slices.Sort(missing)

	return missing, nil
}

// addAliases adds the package's aliases of registered types (type A = T,
// and aliases of those) to types.
func addAliases(pkg *ast.Package, types map[string]reflect.Type) { //nolint:staticcheck // see ParseDir
	for changed := true; changed; {
		changed = false
		for _, file := range pkg.Files {
			ast.Inspect(file, func(n ast.Node) bool {
				ts, ok := n.(*ast.TypeSpec)
				if !ok || !ts.Assign.IsValid() {
					return true
				}
				id, ok := unparen(ts.Type).(*ast.Ident)
				if !ok {
					return true
				}
				if t, known := types[id.Name]; known {
					if _, done := types[ts.Name.Name]; !done {
						types[ts.Name.Name] = t
						changed = true
					}
				}

				return true
			})
		}
	}
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// constBlock checks one const block. A spec without a type and values
// repeats the previous one's, as iota blocks do.
func constBlock(gd *ast.GenDecl, types map[string]reflect.Type, reg *undoc.Registry) []string {
	var (
		missing []string
		typName string
	)
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		if vs.Type != nil || len(vs.Values) > 0 {
			typName = ""
			if id, ok := unparen(vs.Type).(*ast.Ident); ok {
				typName = id.Name
			}
		}
		for i, n := range vs.Names {
			var expr ast.Expr
			if i < len(vs.Values) {
				expr = unparen(vs.Values[i])
			}
			name := typName
			// T("value") or (T)("value") in an untyped spec.
			if call, ok := expr.(*ast.CallExpr); ok && len(call.Args) == 1 {
				if id, ok := unparen(call.Fun).(*ast.Ident); ok {
					name, expr = id.Name, unparen(call.Args[0])
				}
			}
			t, registered := types[name]
			if !registered || n.Name == "_" {
				continue
			}
			lit, ok := expr.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				missing = append(missing, n.Name+" = (not a string literal)")

				continue
			}
			v, err := strconv.Unquote(lit.Value)
			if err != nil {
				missing = append(missing, n.Name+" = (not a string literal)")

				continue
			}
			if _, known := reg.EnumKnown(t, v); !known {
				missing = append(missing, n.Name+" = "+strconv.Quote(v))
			}
		}
	}

	return missing
}
