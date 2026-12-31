package monobank_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	plainValue = "a plain value, not an object"
	ownFields  = "its decoder reads only the names of its own fields"
	ownCheck   = "its decoder looks for repeated fields itself"
	notAsked   = "nothing is read from it"
)

// decodersReviewed are the types with an own UnmarshalJSON that have neither
// ReadsAs nor ChecksRepeats, and why the search for a repeated field does not
// miss one that they read.
var decodersReviewed = map[string]string{
	"..text":                 plainValue,
	"money.Money":            plainValue,
	"openbanking.Date":       plainValue,
	"installment.Money":      plainValue,
	"internal/lenient.Field": plainValue,

	"internal/errcode.Unneeded": notAsked,

	"internal/lenient.Answer":    ownCheck,
	"internal/statement.Page":    ownCheck,
	"internal/statement.pageRow": "a row of statement.Page, which checks it",
	"jar.SendInfo":               "the client decodes into sendAnswer, which has all the names",
	"bank.ratesAnswer":           ownCheck,

	"acquiring.CancelOp":                 ownFields,
	"acquiring.InvoiceStatusResponse":    ownFields,
	"acquiring.PaymentDirectResponse":    ownFields,
	"acquiring.QRDetails":                ownFields,
	"acquiring.StatementInvoice":         ownFields,
	"acquiring.StatementRefund":          ownFields,
	"acquiring.T2PPaymentStatusResponse": ownFields,
	"bank.Account":                       ownFields,
	"bank.Jar":                           ownFields,
	"bank.ManagedClient":                 ownFields,
	"bank.Rate":                          ownFields,
	"bank.Transaction":                   ownFields,
	"business.StatementItem":             ownFields,
	"business.statementRow":              ownFields,
	"installment.Bank":                   ownFields,
	"installment.Invoice":                ownFields,
	"personal.PaymentCreateResponse":     ownFields,
	"personal.PaymentStatus":             ownFields,
	"openbanking.CardTransactionDetails": ownFields,
	"openbanking.Transaction":            ownFields,
}

// A type with its own decoder hides from lenient.Repeated what it reads, unless
// it has ReadsAs, which names a type with these fields, or ChecksRepeats. So one
// that has neither is reviewed by hand.
func TestEveryDecoderShowsWhatItReads(t *testing.T) {
	notAnswers := map[string]bool{"webhook": true, "examples": true, "monobanktest": true, "scripts": true}
	decoders, marked := map[string]bool{}, map[string]bool{}
	require.NoError(t, filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != "." {
			_, statErr := os.Stat(filepath.Join(path, "go.mod"))
			if d.Name() == "testdata" || d.Name()[0] == '.' || notAnswers[path] || statErr == nil {
				return fs.SkipDir
			}
		}
		if d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil {
				continue
			}
			name := filepath.ToSlash(filepath.Dir(path)) + "." + receiver(fn.Recv.List[0].Type)
			switch fn.Name.Name {
			case "UnmarshalJSON", "UnmarshalText":
				decoders[name] = true
			case "ReadsAs", "ChecksRepeats":
				marked[name] = true
			}
		}

		return nil
	}))
	require.Greater(t, len(decoders), 40, "are they found at all?")
	for name := range decoders {
		assert.True(t, marked[name] != (decodersReviewed[name] != ""),
			"%s: give it ReadsAs or ChecksRepeats, or review it for decodersReviewed, and not both", name)
	}
	for name := range decodersReviewed {
		assert.True(t, decoders[name], "%s has no decoder any more", name)
	}
}

// receiver is the name of the type of a method's receiver.
func receiver(e ast.Expr) string {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}
