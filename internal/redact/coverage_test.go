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

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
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
	".", "auth", "bank", "personal", "business", "acquiring", "openbanking", "installment", "corporate", "jar", "webhook",
	"webhook/relay", "monobanktest",
	"internal/undoc", "undocumented",
}

type pkgTypes struct {
	structs   map[string]*ast.StructType
	lists     map[string]string // a named slice, array or map type and its element type
	logValue  map[string]bool
	formatter map[string]bool
	pointer   map[string][]string // LogValue and Format declared on a pointer
	texts     map[string]bool     // a type made of a string or of another package's type
	enums     map[string]bool     // a type with a constant of its own
}

func parsePackage(t *testing.T, dir string) pkgTypes {
	t.Helper()
	p := pkgTypes{
		structs:   map[string]*ast.StructType{},
		lists:     map[string]string{},
		logValue:  map[string]bool{},
		formatter: map[string]bool{},
		pointer:   map[string][]string{},
		texts:     map[string]bool{},
		enums:     map[string]bool{},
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
					if vs, ok := s.(*ast.ValueSpec); ok && d.Tok == token.CONST && vs.Type != nil {
						p.enums[typeName(vs.Type)] = true
					}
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
					case *ast.Ident:
						p.texts[ts.Name.Name] = !ts.Assign.IsValid() && typ.Name == "string"
					case *ast.SelectorExpr:
						p.texts[ts.Name.Name] = !ts.Assign.IsValid()
					}
				}
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) != 1 {
					continue
				}
				recv := typeName(d.Recv.List[0].Type)
				_, star := d.Recv.List[0].Type.(*ast.StarExpr)
				if star && (d.Name.Name == "LogValue" || d.Name.Name == "Format") {
					p.pointer[recv] = append(p.pointer[recv], d.Name.Name)
				}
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

// pointerMasks are the masked types whose methods are declared on a
// pointer: each is only handed out as a pointer.
var pointerMasks = map[string]bool{
	"corporate.BankRequestHandler": true,
	"webhook.Handler":              true,
	"acquiring.WebhookHandler":     true,
	"installment.CallbackHandler":  true,
	"..KeyedLimiter":               true,
	"acquiring.MemoryDeduper":      true,
	"business.MemoryDeduper":       true,
	"installment.MemoryDeduper":    true,
	"webhook.MemoryDeduper":        true,
	"auth.CorpAuthMaker":           true,
	"webhook/relay.Relay":          true,
}

// TestMasksHaveValueReceivers keeps a value masked as well as a pointer:
// a method declared on a pointer is not in the method set of a value.
func TestMasksHaveValueReceivers(t *testing.T) {
	listed := 0
	for _, pkg := range maskedPackages {
		p := parsePackage(t, filepath.Join("..", "..", pkg))
		for name, methods := range p.pointer {
			switch {
			case !p.logValue[name]: // not a masked type, such as an error
			case pointerMasks[pkg+"."+name]:
				listed++
			default:
				t.Errorf("%s.%s has a pointer receiver on %v", pkg, name, methods)
			}
		}
	}
	if listed != len(pointerMasks) {
		t.Errorf("%d of %d listed exceptions found", listed, len(pointerMasks))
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

// Value receivers protect values and pointers. A nil pointer cannot
// enter a value receiver, so pass its fmt representation to slog.
func TestNilMaskBoundary(t *testing.T) {
	cases := map[string]slog.LogValuer{
		".":              (*monobank.Client)(nil),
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
