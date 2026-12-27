package redact_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/undocumented"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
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

// containerPackages are the packages whose containers of masked types
// have to mask themselves; see TestContainersOfMaskedTypes.
var containerPackages = []string{"acquiring", "installment", "openbanking", "corporate", "business"}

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

// Value receivers protect values and pointers. A nil pointer cannot
// enter a value receiver, so pass its fmt representation to slog.
func TestNilMaskBoundary(t *testing.T) {
	cases := map[string]slog.LogValuer{
		"auth":           (*auth.Personal)(nil),
		"bank":           (*bank.ClientInfo)(nil),
		"personal":       (*personal.PaymentReceiver)(nil),
		"business":       (*business.WebhookHandlerOptions)(nil),
		"acquiring":      (*acquiring.CreateInvoiceResponse)(nil),
		"openbanking":    (*openbanking.ConsentLinks)(nil),
		"installment":    (*installment.ClientInfo)(nil),
		"corporate":      (*corporate.AuthOptions)(nil),
		"jar":            (*jar.Info)(nil),
		"webhook":        (*webhook.RelayDelivery)(nil),
		"webhook/relay":  (*relay.Target)(nil),
		"monobanktest":   (*monobanktest.BusinessWebhookSigner)(nil),
		"internal/undoc": (*undoc.SeenParts)(nil),
		"undocumented":   (*undocumented.Report)(nil),
	}
	for _, pkg := range maskedPackages {
		t.Run(pkg, func(t *testing.T) {
			v := cases[pkg]
			if v == nil {
				t.Fatal("missing typed nil sample")
			}
			for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%f"} {
				if got := fmt.Sprintf(verb, v); got != "<nil>" {
					t.Errorf("%s: %q", verb, got)
				}
			}
			var out bytes.Buffer
			opts := &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
				if a.Key != "value" {
					return slog.Attr{}
				}
				return a
			}}
			slog.New(slog.NewTextHandler(&out, opts)).Info("", "value", fmt.Sprint(v))
			if out.String() != "value=<nil>\n" {
				t.Errorf("text: %q", out.String())
			}
			out.Reset()
			slog.New(slog.NewJSONHandler(&out, opts)).Info("", "value", fmt.Sprint(v))
			var got map[string]string
			if json.Unmarshal(out.Bytes(), &got) != nil || got["value"] != "<nil>" {
				t.Errorf("JSON: %q", out.String())
			}
		})
	}
}
