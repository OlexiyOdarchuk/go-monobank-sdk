package monobank_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writesSentOnce are the methods whose request the SDK never repeats,
// WithUnsafeRetries included, and why.
var writesSentOnce = map[string]string{
	"acquiring.CreateInvoice":                    "a second invoice to pay",
	"acquiring.CancelInvoice":                    "a second refund",
	"acquiring.CancelInvoicePartial":             "a second refund",
	"acquiring.FinalizeInvoice":                  "moves money",
	"acquiring.FinalizeInvoicePartial":           "moves money",
	"acquiring.PaymentDirect":                    "a second charge",
	"acquiring.SyncPayment":                      "a second charge",
	"acquiring.WalletPayment":                    "a second charge",
	"acquiring.POSTransactionCancel":             "a second refund",
	"acquiring.POSTransactionCancelWithResponse": "a second refund",
	"acquiring.SubscriptionCreate":               "a second subscription",
	"acquiring.SubscriptionEdit":                 "a second refund",
	"acquiring.RemoveInvoice":                    "finished work reported as a failure",
	"acquiring.SubscriptionRemove":               "finished work reported as a failure",
	"acquiring.DeleteCard":                       "finished work reported as a failure",
	"acquiring.MonoPayKeyImport":                 "a second key",
	"acquiring.MonoPayKeyDelete":                 "finished work reported as a failure",
	"acquiring.QRResetAmount":                    "a newer amount removed",
	"openbanking.CreateConsent":                  "a second consent",
	"openbanking.StartConsentAuthorisation":      "a second authorisation of a consent",
	"openbanking.CreatePayment":                  "a second payment",
	"openbanking.StartPaymentAuthorisation":      "a second authorisation of a payment",
	"personal.CreatePayment":                     "a second payment",
	"personal.CancelPayment":                     "finished work reported as a failure",
	"corporate.AuthWithOptions":                  "a second access request",
	"corporate.Register":                         "finished work reported as a failure",
	"corporate.SignatureCreate":                  "a second signing request of one document",
	"corporate.Rename":                           "finished work reported as a failure",
	"corporate.RenameCancel":                     "finished work reported as a failure",
	"corporate.RevokeGrant":                      "finished work reported as a failure",
	"corporate.RegistrationCancel":               "finished work reported as a failure",
	"corporate.SignatureCancel":                  "finished work reported as a failure",
	"installment.CreateOrder":                    "creates an order",
	"installment.ConfirmOrder":                   "moves money",
	"installment.ReturnOrder":                    "a second refund",
	"installment.RejectOrder":                    "finished work reported as a failure",
	"installment.CreateQRCart":                   "a second cart to pay",
	"installment.CreateQRCartWithResponse":       "a second cart to pay",
	"installment.CancelQRCart":                   "finished work reported as a failure",
}

// writesRepeatable are the methods whose request may be repeated, by
// default or with WithUnsafeRetries, and why that is acceptable.
var writesRepeatable = map[string]string{
	"business.PreparePayment":                 "documented Idempotency-Key",
	"business.CreateSalaryRegistry":           "documented Idempotency-Key",
	"business.SubmitSalaryRegistryBatch":      "documented Idempotency-Key",
	"business.FinalizeSalaryRegistry":         "ends an upload, moves no money",
	"business.SearchSalaryRegistryRecipients": "a read",
	"business.CreateContact":                  "a contact, no money",
	"business.DeleteContact":                  "a 404 on a repeat is read as done, so also after a lost answer",
	"business.DeleteContactsBatch":            "a 404 on a repeat is reported as unknown, so also after a lost answer",
	"business.UploadPayslips":                 "payslips, no money",
	"business.DeletePayslips":                 "a 404 on a repeat is read as done, so also after a lost answer",
	"business.DeleteImport":                   "a 404 on a repeat is read as done, so also after a lost answer",
	"business.SendPayslipsToMobile":           "payslips, no money",
	"business.SaveWebhook":                    "ends in the same state",
	"corporate.RegistrationStatus":            "a read",
	"corporate.UpdateCompany":                 "ends in the same state",
	"corporate.SetWebHook":                    "ends in the same state",
	"corporate.DeleteWebHook":                 "ends in the same state",
	"installment.OrderState":                  "a read",
	"installment.OrderData":                   "a read",
	"installment.OrderInfo":                   "a read",
	"installment.CheckPaid":                   "a read",
	"installment.ValidateClient":              "a read",
	"installment.ValidateClientLegacy":        "a read",
	"installment.DailyReport":                 "a read",
	"installment.GuaranteeLetterPDF":          "a read",
	"installment.GuaranteeLetterData":         "a read",
	"installment.GuaranteeLetterDataV2":       "a read",
	"jar.ByShortID":                           "a read",
	"openbanking.RevokeConsent":               "reads the status after a 4xx on a repeat, so also after a lost answer",
	"openbanking.CancelPayment":               "reads the status after a 4xx on a repeat, so also after a lost answer",
	"openbanking.RequestTestCertificate":      "sandbox only",
	"openbanking.TestCertificateStatus":       "a read",
	"personal.PaymentStatus":                  "a read",
	"personal.SetWebHook":                     "ends in the same state",
	"personal.SetWebHookWithFilter":           "ends in the same state",
	"personal.DeleteWebHook":                  "ends in the same state",
}

// writesElsewhere are the packages whose writes are not in the lists.
var writesElsewhere = map[string]string{
	"examples":       "programs, not the SDK",
	"internal/undoc": "a report for the maintainer's server, sent once by a client of its own",
	"monobanktest":   "requests to the caller's own handler",
	"webhook/relay":  "deliveries to the caller's own targets",
}

// TestEveryWriteIsSentOnceOrRepeatable fails for an exported method that
// sends a POST, PUT, PATCH or DELETE and is in neither list above, so that
// whoever adds one decides whether it may be repeated. It also compares
// the lists with the internal/noretry mark.
//
// It reads the syntax only. A request belongs to the exported functions
// that build it, directly or through unexported functions of the same
// package. What it does not see:
//   - a request made without http.NewRequest or NewRequestWithContext;
//   - an exported method that sends through another exported one: that one
//     is in the list;
//   - types: functions of one name in one package count as one;
//   - whether the mark reaches the request: the tests of each package
//     count the requests.
func TestEveryWriteIsSentOnceOrRepeatable(t *testing.T) {
	packages := map[string][]*ast.File{}
	fset := token.NewFileSet()
	require.NoError(t, filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(path)
		if d.IsDir() && dir != "." {
			_, statErr := os.Stat(filepath.Join(path, "go.mod"))
			if d.Name() == "testdata" || d.Name()[0] == '.' || writesElsewhere[dir] != "" || statErr == nil {
				return fs.SkipDir
			}
		}
		if d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(filepath.Dir(path))
		packages[pkg] = append(packages[pkg], f)

		return nil
	}))

	seen := map[string]bool{}
	for pkg, files := range packages {
		for name, w := range writes(files) {
			name = pkg + "." + name
			seen[name] = true
			at := fset.Position(w.pos)
			once, repeatable := writesSentOnce[name] != "", writesRepeatable[name] != ""
			switch {
			case once == repeatable:
				t.Errorf("%s: %s sends a write: put it in exactly one of writesSentOnce and writesRepeatable", at, name)
			case once != w.marked:
				t.Errorf("%s: %s: in writesSentOnce: %t, marked with noretry.With: %t", at, name, once, w.marked)
			}
		}
	}
	for _, list := range []map[string]string{writesSentOnce, writesRepeatable} {
		for name := range list {
			assert.True(t, seen[name], "%s is in a list and sends no write", name)
		}
	}
}

// write is a request that changes something: where it is built, and
// whether a function on the way to it uses the internal/noretry mark.
type write struct {
	pos    token.Pos
	marked bool
}

// writes returns the exported functions of a package that send a write.
func writes(files []*ast.File) map[string]write {
	type function struct {
		calls  []string
		pos    token.Pos // of the write it builds
		marked bool
	}
	funcs := map[string]*function{}
	for _, file := range files {
		pkg := httpName(file)
		for _, decl := range file.Decls {
			d, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			fn := funcs[d.Name.Name]
			if fn == nil {
				fn = &function{}
				funcs[d.Name.Name] = fn
			}
			ast.Inspect(d, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch f := genericCallee(call.Fun).(type) {
				case *ast.Ident:
					fn.calls = append(fn.calls, f.Name)
				case *ast.SelectorExpr:
					fn.calls = append(fn.calls, f.Sel.Name)
					if x, ok := f.X.(*ast.Ident); ok && x.Name == "noretry" && f.Sel.Name == "With" {
						fn.marked = true
					}
				}
				method := -1
				if isHTTP(call.Fun, pkg, "NewRequest") {
					method = 0
				} else if isHTTP(call.Fun, pkg, "NewRequestWithContext") {
					method = 1
				}
				if method >= 0 && len(call.Args) > method && !isRead(call.Args[method], pkg) {
					fn.pos = call.Pos()
				}

				return true
			})
		}
	}

	var reach func(name string, seen []string) (write, bool)
	reach = func(name string, seen []string) (write, bool) {
		fn := funcs[name]
		if fn == nil || slices.Contains(seen, name) {
			return write{}, false
		}
		if fn.pos.IsValid() {
			return write{fn.pos, fn.marked}, true
		}
		for _, callee := range fn.calls {
			if ast.IsExported(callee) {
				continue
			}
			if w, ok := reach(callee, append(seen, name)); ok {
				return write{w.pos, w.marked || fn.marked}, true
			}
		}

		return write{}, false
	}
	found := map[string]write{}
	for name := range funcs {
		if !ast.IsExported(name) {
			continue
		}
		if w, ok := reach(name, nil); ok {
			found[name] = w
		}
	}

	return found
}

// isRead reports whether e is the method GET or HEAD. A method that is not
// a constant of net/http or a literal counts as a write.
func isRead(e ast.Expr, pkg string) bool {
	if lit, ok := e.(*ast.BasicLit); ok {
		s, err := strconv.Unquote(lit.Value)

		return err == nil && (s == "GET" || s == "HEAD")
	}

	return isHTTP(e, pkg, "MethodGet", "MethodHead")
}
