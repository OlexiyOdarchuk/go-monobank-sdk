package redact_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// maskedPackages are the packages whose types hold secrets or personal
// data.
var maskedPackages = []string{
	".", "auth", "bank", "personal", "business", "acquiring", "openbanking", "installment", "corporate", "jar", "webhook",
	"webhook/relay", "monobanktest",
	"internal/undoc", "undocumented",
}

type pkgTypes struct {
	structs   map[string]*ast.StructType
	lists     map[string]string // a named slice, array or map type and its element type
	logValue  map[string]bool
	formatter map[string]bool
}

func parsePackage(t *testing.T, dir string) pkgTypes {
	t.Helper()
	p := pkgTypes{
		structs:   map[string]*ast.StructType{},
		lists:     map[string]string{},
		logValue:  map[string]bool{},
		formatter: map[string]bool{},
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				for _, s := range d.Specs {
					ts, ok := s.(*ast.TypeSpec)
					if !ok {
						continue
					}
					switch typ := ts.Type.(type) {
					case *ast.StructType:
						p.structs[ts.Name.Name] = typ
					case *ast.ArrayType:
						p.lists[ts.Name.Name] = elemName(typ)
					case *ast.MapType:
						p.lists[ts.Name.Name] = elemName(typ.Value)
					}
				}
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) != 1 {
					continue
				}
				recv := typeName(d.Recv.List[0].Type)
				switch d.Name.Name {
				case "LogValue":
					p.logValue[recv] = true
				case "Format":
					p.formatter[recv] = true
				}
			}
		}
	}

	return p
}

func typeName(e ast.Expr) string {
	if s, ok := e.(*ast.StarExpr); ok {
		e = s.X
	}
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}

	return ""
}

// TestMaskedTypesFormat keeps fmt in step with slog: a type that masks
// itself for slog masks itself for fmt too.
func TestMaskedTypesFormat(t *testing.T) {
	for _, pkg := range maskedPackages {
		p := parsePackage(t, filepath.Join("..", "..", pkg))
		for name := range p.logValue {
			if !p.formatter[name] {
				t.Errorf("%s.%s has LogValue but no Format", pkg, name)
			}
		}
	}
}

// TestListsOfMaskedTypes checks that a named list of a masked type masks
// itself: slog does not reach the LogValue of its elements, and fmt does
// not reach their Format for %s and %q when the list is behind a pointer
// in a struct, a slice or a map.
func TestListsOfMaskedTypes(t *testing.T) {
	found := 0
	for _, pkg := range maskedPackages {
		p := parsePackage(t, filepath.Join("..", "..", pkg))
		for name, elem := range p.lists {
			if !p.logValue[elem] {
				continue
			}
			found++
			if !p.logValue[name] || !p.formatter[name] {
				t.Errorf("%s.%s is a list of the masked type %s and has no LogValue or no Format", pkg, name, elem)
			}
		}
	}
	if found == 0 {
		t.Error("no list of a masked type found: the check reads nothing")
	}
}

// TestNoPromotedFormat checks that no struct gets its Format from an
// embedded field: a promoted Format would print only the embedded
// part, hiding the outer fields or, if the outer type has fields to
// mask, printing a view that was never meant for it.
func TestNoPromotedFormat(t *testing.T) {
	for _, pkg := range maskedPackages {
		p := parsePackage(t, filepath.Join("..", "..", pkg))
		for name, st := range p.structs {
			for _, f := range st.Fields.List {
				if len(f.Names) != 0 {
					continue
				}
				emb := typeName(f.Type)
				if (p.formatter[emb] || p.logValue[emb]) && !(p.formatter[name] && p.logValue[name]) {
					t.Errorf("%s.%s embeds %s and would use its LogValue or Format", pkg, name, emb)
				}
			}
		}
	}
}

// containerPackages are the packages whose containers of masked types
// have to mask themselves; see TestContainersOfMaskedTypes.
var containerPackages = []string{"bank", "acquiring", "installment", "openbanking", "corporate", "business"}

// TestContainersOfMaskedTypes checks that a struct with a field of a
// masked type masks itself too: slog does not consult the LogValue of a
// field, so its JSON handler would print the field by its JSON. A masked
// type without exported fields, such as a client, has no JSON to print.
func TestContainersOfMaskedTypes(t *testing.T) {
	for _, pkg := range containerPackages {
		p := parsePackage(t, filepath.Join("..", "..", pkg))
		for name, st := range p.structs {
			for _, f := range st.Fields.List {
				elem := elemName(f.Type)
				if p.logValue[elem] && !p.logValue[name] && !isOpaque(p.structs[elem]) {
					t.Errorf("%s.%s has a field of the masked type %s and no LogValue", pkg, name, elem)
				}
			}
		}
	}
}

// elemName returns the name of the package's own type that e is made of,
// through any slices, arrays and pointers.
func elemName(e ast.Expr) string {
	for {
		switch x := e.(type) {
		case *ast.ArrayType:
			e = x.Elt
		case *ast.StarExpr:
			e = x.X
		default:
			return typeName(e)
		}
	}
}

// isOpaque reports whether st is a struct without exported fields.
func isOpaque(st *ast.StructType) bool {
	if st == nil {
		return false
	}
	for _, f := range st.Fields.List {
		if len(f.Names) == 0 {
			return false
		}
		for _, n := range f.Names {
			if n.IsExported() {
				return false
			}
		}
	}

	return true
}
