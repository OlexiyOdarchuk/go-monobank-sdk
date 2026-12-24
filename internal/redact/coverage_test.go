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
	"auth", "bank", "personal", "business", "acquiring", "openbanking", "installment", "corporate", "jar", "webhook",
	"webhook/relay", "monobanktest",
	"internal/undoc", "undocumented",
}

type pkgTypes struct {
	structs   map[string]*ast.StructType
	logValue  map[string]bool
	formatter map[string]bool
}

func parsePackage(t *testing.T, dir string) pkgTypes {
	t.Helper()
	p := pkgTypes{
		structs:   map[string]*ast.StructType{},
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
					if st, ok := ts.Type.(*ast.StructType); ok {
						p.structs[ts.Name.Name] = st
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

// TestMaskedTypesFormat keeps fmt in step with slog: a struct that
// masks itself for slog masks itself for fmt too. Slice types need no
// method of their own, because fmt formats each element.
func TestMaskedTypesFormat(t *testing.T) {
	for _, pkg := range maskedPackages {
		p := parsePackage(t, filepath.Join("..", "..", pkg))
		for name := range p.logValue {
			if _, isStruct := p.structs[name]; isStruct && !p.formatter[name] {
				t.Errorf("%s.%s has LogValue but no Format", pkg, name)
			}
		}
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

// TestContainersOfMaskedTypes checks that a struct of the acquiring
// package with a field of a masked type masks itself too: slog does not
// consult the LogValue of a field, so its JSON handler would print the
// field by its JSON.
func TestContainersOfMaskedTypes(t *testing.T) {
	const pkg = "acquiring"
	p := parsePackage(t, filepath.Join("..", "..", pkg))
	for name, st := range p.structs {
		for _, f := range st.Fields.List {
			typ := f.Type
			for {
				if a, ok := typ.(*ast.ArrayType); ok {
					typ = a.Elt
				} else if s, ok := typ.(*ast.StarExpr); ok {
					typ = s.X
				} else {
					break
				}
			}
			if elem := typeName(typ); p.logValue[elem] && !p.logValue[name] {
				t.Errorf("%s.%s has a field of the masked type %s and no LogValue", pkg, name, elem)
			}
		}
	}
}
