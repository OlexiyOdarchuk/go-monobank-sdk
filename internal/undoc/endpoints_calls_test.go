package undoc_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

const (
	module = "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	callID = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"
	month  = "2026-01"
	day    = "2026-01-02"
	iban   = "UA413220010000026206347644036"
	hook   = "https://example.com/hook"
)

// notCalled are endpoints the specs have and the SDK does not call.
var notCalled = map[string]string{}

// noRequests are the packages that build requests which are not a client's
// calls to the bank.
var noRequests = map[string]string{
	"examples":      "programs, not the SDK",
	"internal":      "the sender of the reports, and tests' helpers",
	"monobanktest":  "requests to the caller's own handler",
	"webhook/relay": "forwards, and its own client-info check, make no reports",
}

// TestEveryRequestIsInTheTable calls every method of every client that
// takes a context, with a transport that sends nothing, and looks up the
// requests they make: without a row in the endpoint table their reports are
// never sent. A new method is called by itself; one that refuses made-up
// arguments fails the test until calls has arguments for it.
//
// A segment of the template that is not a parameter must be the same in the
// request, and a parameter must be one of the values given to the method, so
// that a new "/accounts/closed" does not pass for an account.
//
// Every function with an http.NewRequest must have been in one of the calls
// too, whether a method leads to it or not. What is left unseen is a second
// request in one function, or a path chosen by an argument, that none of
// the calls takes: give calls the arguments.
func TestEveryRequestIsInTheTable(t *testing.T) {
	if testing.Short() {
		t.Skip("calls every method once and reads the sources")
	}
	csr := certificateRequest(t)
	var log requestLog
	synctest.Test(t, func(t *testing.T) { log = callEverything(t, csr) })

	used := map[string]bool{}
	for _, r := range log.requests {
		where := undoc.EndpointOf(r.client, r.method, r.path).Where()
		if where == undoc.UnlistedEndpoint {
			t.Errorf("%s: %s %s is not in the endpoint table: see scripts/check-undocumented.py", r.by, r.method, r.path)
			continue
		}
		used[where.String()] = true
		if err := sameShape(where.String(), r); err != nil {
			t.Errorf("%s: %v", r.by, err)
		}
	}
	for _, w := range undoc.EndpointList() {
		assert.NotEqual(t, used[w], notCalled[w] != "", "%s: called: %t, in notCalled: %t", w, used[w], notCalled[w] != "")
	}
	for fn, at := range requestBuilders(t) {
		if !log.functions[fn] {
			t.Errorf("%s: %s builds a request and no call here gets to it", at, fn)
		}
	}
}

type request struct {
	client           undoc.Client
	by, method, path string
}

type requestLog struct {
	requests []request
	// functions are those on the stack of a request, as "pkg.Func" and
	// "pkg.Type.Method".
	functions map[string]bool
}

// parameter is a value the calls give as a path parameter: the id, an IBAN, a
// time in Unix seconds or the payment product.
var parameter = regexp.MustCompile(`^(` + callID + `|` + iban + `|\d{9,}|` + string(openbanking.InstantCreditTransfers) + `)$`)

func sameShape(where string, r request) error {
	_, template, _ := strings.Cut(where, " ")
	path := r.path
	if r.client == undoc.ClientOpenBanking {
		path = strings.TrimPrefix(path, "/ext")
	}
	want, got := strings.Split(template, "/"), strings.Split(path, "/")
	for i, seg := range got {
		if strings.HasPrefix(want[i], "{") != parameter.MatchString(seg) {
			return fmt.Errorf("%s %s has a segment %q where %s has %q: is it a new route?", r.method, r.path, seg, where, want[i])
		}
	}

	return nil
}

func TestSameShape(t *testing.T) {
	const account = "GET /ext/v1/accounts/{IBAN}"
	assert.NoError(t, sameShape(account, request{path: "/ext/v1/accounts/" + callID}))
	assert.Error(t, sameShape(account, request{path: "/ext/v1/accounts/closed"}))
	assert.Error(t, sameShape("GET /a/b", request{path: "/a/" + callID}))
	assert.NoError(t, sameShape("GET /personal/statement/{account}/{from}/{to}", request{path: "/personal/statement/" + callID + "/1700000000"}))
	assert.NoError(t, sameShape("GET /v2/accounts", request{client: undoc.ClientOpenBanking, path: "/ext/v2/accounts"}))
}

// recorder is the transport of every client: it keeps the request and
// answers itself.
type recorder struct {
	log    requestLog
	client undoc.Client
	by     string
	status int
	left   int
	cancel context.CancelFunc
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.log.requests = append(r.log.requests, request{r.client, r.by, req.Method, req.URL.EscapedPath()})
	pcs := make([]uintptr, 100)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(1, pcs)])
	for more := true; more; {
		var f runtime.Frame
		f, more = frames.Next()
		r.log.functions[functionName(f.Function)] = true
	}
	if r.left--; r.left <= 0 {
		r.cancel() // ends a poll and an iteration over pages
	}

	return &http.Response{
		StatusCode: r.status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{}`)), Request: req,
	}, nil
}

var closure = regexp.MustCompile(`(\.func\d+|\.\d+|-range\d+|\.gowrap\d+)+$`)

// functionName turns "module/v2/business.(*Client).Do.func1" into
// "business.Client.Do".
func functionName(f string) string {
	f = closure.ReplaceAllString(strings.TrimPrefix(f, module+"/"), "")

	return strings.NewReplacer("(*", "", ")", "", "[...]", "").Replace(f)
}

type corpAuth struct{}

func (corpAuth) New(string) auth.Authorizer                        { return auth.NewPublic() }
func (corpAuth) NewPermissions(...auth.Permission) auth.Authorizer { return auth.NewPublic() }

// everyClient makes the clients of the SDK, with transport.
func everyClient(t *testing.T, transport http.RoundTripper) map[undoc.Client]any {
	t.Helper()
	h := &http.Client{Transport: transport}
	o := monobank.WithHTTPClient(h)
	corp, err := corporate.New(corpAuth{}, o)
	require.NoError(t, err)
	inst, err := installment.New("store", "secret", installment.WithHTTPClient(h))
	require.NoError(t, err)
	jars, err := jar.New(jar.WithHTTPClient(h))
	require.NoError(t, err)

	return map[undoc.Client]any{
		undoc.ClientBank: bank.New(o), undoc.ClientPersonal: personal.New("t", o), undoc.ClientCorporate: corp,
		undoc.ClientBusiness: business.New("t", o), undoc.ClientAcquiring: acquiring.New("t", o),
		undoc.ClientOpenBanking: openbanking.NewSandbox(o), undoc.ClientInstallment: inst, undoc.ClientJar: jars,
	}
}

// callEverything calls the methods twice, for an error and for a good
// answer, since some send a second request after one of them. It runs in a
// bubble, so a pause between requests takes no time.
func callEverything(t *testing.T, csr string) requestLog {
	r := &recorder{log: requestLog{functions: map[string]bool{}}}
	clients := everyClient(t, r)
	own, usedOwn := calls(csr), map[string]bool{}
	for client, c := range clients {
		v := reflect.ValueOf(c)
		for i := range v.NumMethod() {
			m := v.Method(i)
			if m.Type().NumIn() == 0 || m.Type().In(0) != reflect.TypeFor[context.Context]() {
				continue
			}
			name := strings.TrimPrefix(v.Type().String(), "*") + "." + v.Type().Method(i).Name
			for _, status := range []int{http.StatusBadRequest, http.StatusOK} {
				ctx, cancel := context.WithCancel(t.Context())
				r.client, r.by, r.status, r.left, r.cancel = client, name, status, 3, cancel
				before := len(r.log.requests)
				var err error
				if call := own[name]; call != nil {
					usedOwn[name] = true
					err = call(ctx, c)
				} else {
					err = callWith(ctx, m)
				}
				cancel()
				if len(r.log.requests) == before {
					t.Errorf("%s sent nothing (%v): give it arguments in calls", name, err)
				}
			}
		}
	}
	for name := range own {
		assert.True(t, usedOwn[name], "%s is in calls and is not a method", name)
	}

	return r.log
}

// A nil context is the caller's mistake: every method answers it with an error
// and sends nothing.
func TestEveryMethod_NilContext(t *testing.T) {
	sent := 0
	clients := everyClient(t, doFunc(func(*http.Request) (*http.Response, error) {
		sent++

		return nil, errors.New("sent")
	}))
	own, called := calls(certificateRequest(t)), 0
	for _, c := range clients {
		v := reflect.ValueOf(c)
		for i := range v.NumMethod() {
			m := v.Method(i)
			if m.Type().NumIn() == 0 || m.Type().In(0) != reflect.TypeFor[context.Context]() {
				continue
			}
			called++
			name := strings.TrimPrefix(v.Type().String(), "*") + "." + v.Type().Method(i).Name
			assert.NotPanics(t, func() {
				call := own[name]
				if call == nil {
					call = func(ctx context.Context, _ any) error { return callWith(ctx, m) }
				}
				assert.ErrorContains(t, call(nil, c), "nil Context", name) //nolint:staticcheck // what the test is about
			}, name)
		}
	}
	assert.Zero(t, sent)
	assert.Greater(t, called, 90)
}

// callWith calls m with made-up arguments and returns its error.
func callWith(ctx context.Context, m reflect.Value) error {
	now := time.Now().Add(-24 * time.Hour)
	args := []reflect.Value{reflect.New(m.Type().In(0)).Elem()}
	if ctx != nil {
		args[0].Set(reflect.ValueOf(ctx))
	}
	for i := 1; i < m.Type().NumIn(); i++ {
		arg := reflect.New(m.Type().In(i)).Elem()
		fill(arg, &now)
		args = append(args, arg)
	}

	return callArgs(m, args)
}

// callArgs calls m and returns its error.
func callArgs(m reflect.Value, args []reflect.Value) error {
	call := m.Call
	if m.Type().IsVariadic() {
		call = m.CallSlice
	}
	out := call(args)
	last := out[len(out)-1]
	if last.Kind() == reflect.Func { // an iterator
		for v, e := range last.Seq2() {
			results = append(results, v.Interface())
			if err, _ := e.Interface().(error); err != nil {
				return err
			}
		}

		return nil
	}
	for _, v := range out[:len(out)-1] {
		results = append(results, v.Interface())
	}
	err, _ := last.Interface().(error)

	return err
}

// fill sets v to a value: an id for a string, and for each time one later
// than the last.
func fill(v reflect.Value, now *time.Time) {
	switch v.Kind() {
	case reflect.String:
		if v.SetString(callID); v.Type() == reflect.TypeFor[openbanking.PaymentProduct]() {
			v.SetString(string(openbanking.InstantCreditTransfers))
		}
	case reflect.Int, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem(), now)
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			*now = now.Add(time.Minute)
			v.Set(reflect.ValueOf(*now))

			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fill(v.Field(i), now)
			}
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), now)
	case reflect.Uint8:
		v.SetUint('1')
	default: // the zero value
	}
}

// on makes a call of a client's method out of f.
func on[C any](f func(ctx context.Context, c C) error) func(context.Context, any) error {
	return func(ctx context.Context, c any) error { return f(ctx, c.(C)) }
}

// results are what the last calls returned besides their errors.
var results []any

func errOf[T any](v T, err error) error {
	results = append(results, v)

	return err
}

// calls are the methods that refuse the arguments of fill, and those whose
// path depends on an argument.
func calls(csr string) map[string]func(context.Context, any) error {
	type ctx = context.Context
	png := []byte("\x89PNG\r\n\x1a\n")
	from := time.Now().Add(-time.Hour)
	recipients := business.SalaryRecipients{{FullName: "Петренко П.", INN: "3096889974", IBAN: iban, Amount: 1}}
	letter := &installment.OrderDataRequest{
		OrderID: callID, Invoice: &installment.OrderDataRequestInvoice{Number: "1", Date: day},
	}
	products := []installment.Product{{Name: "a", Count: 1, Sum: installment.NewMoney(100, 0)}}
	cart := &installment.CreateQRCartRequest{QRID: "qr", StoreOrderID: callID, Products: products, ResultCallback: hook}
	account := openbanking.PaymentAccountReference{IBAN: iban, Currency: "UAH"}
	psu := openbanking.AccountOptions{ConsentID: callID, PSUIPAddress: "192.0.2.1"}
	transactions := openbanking.TransactionsOptions{
		AccountOptions: psu, BookingStatus: openbanking.BookingBoth, DateFrom: openbanking.NewDate(from),
	}

	return map[string]func(context.Context, any) error{
		"personal.Client.SetWebHook": on(func(ctx ctx, c *personal.Client) error { return c.SetWebHook(ctx, hook) }),
		"personal.Client.SetWebHookWithFilter": on(func(ctx ctx, c *personal.Client) error {
			return c.SetWebHookWithFilter(ctx, hook, []byte(`{}`))
		}),
		"personal.Client.CreatePayment": on(func(ctx ctx, c *personal.Client) error {
			return errOf(c.CreatePayment(ctx, personal.PaymentCreateRequest{
				ExternalID: callID, Amount: money.New(10000, 980), Purpose: "test payment",
				Receiver: personal.PaymentReceiver{Type: personal.PaymentReceiverCard, Card: "4444333322221111"},
			}))
		}),
		// Without an end the path is shorter.
		"personal.Client.Transactions": on(func(ctx ctx, c *personal.Client) error {
			return firstError(errOf(c.Transactions(ctx, callID, from, time.Now())), errOf(c.Transactions(ctx, callID, from, time.Time{})))
		}),
		"corporate.Client.Transactions": on(func(ctx ctx, c *corporate.Client) error {
			return firstError(errOf(c.Transactions(ctx, callID, callID, from, time.Now())),
				errOf(c.Transactions(ctx, callID, callID, from, time.Time{})))
		}),
		"business.Client.Statement": on(func(ctx ctx, c *business.Client) error {
			return firstError(errOf(c.Statement(ctx, iban, from, time.Now(), "", 0)),
				errOf(c.Statement(ctx, iban, from, time.Time{}, "", 0)))
		}),
		"corporate.Client.Auth":       on(func(ctx ctx, c *corporate.Client) error { return errOf(c.Auth(ctx, hook)) }),
		"corporate.Client.SetWebHook": on(func(ctx ctx, c *corporate.Client) error { return c.SetWebHook(ctx, hook) }),
		"corporate.Client.AuthWithOptions": on(func(ctx ctx, c *corporate.Client) error {
			return errOf(c.AuthWithOptions(ctx, hook, corporate.AuthOptions{}))
		}),
		"corporate.Client.Register": on(func(ctx ctx, c *corporate.Client) error {
			return errOf(c.Register(ctx, &corporate.RegistrationRequest{
				Pubkey: []byte("PEM"), Name: "a", Description: "b", ContactPerson: "c", Phone: "380671234567", Email: "etc@example.com", Logo: png,
			}))
		}),
		"corporate.Client.SignatureCreate": on(func(ctx ctx, c *corporate.Client) error {
			return errOf(c.SignatureCreate(ctx, &corporate.SignatureCreateRequest{Documents: []corporate.Document{{
				Name: "a", Hash: strings.Repeat("0A", 32), HashType: corporate.HashDstu256, Type: corporate.DocTypePDF,
			}}}))
		}),
		"corporate.Client.UpdateCompany": on(func(ctx ctx, c *corporate.Client) error {
			return errOf(c.UpdateCompany(ctx, &corporate.UpdateCompanyRequest{Logo: png}))
		}),
		"business.Client.AccountBalances": on(func(ctx ctx, c *business.Client) error {
			return errOf(c.AccountBalances(ctx, iban, day, day))
		}),
		"business.Client.Account": on(func(ctx ctx, c *business.Client) error { return errOf(c.Account(ctx, iban)) }),
		"business.Client.StatementAll": on(func(ctx ctx, c *business.Client) error {
			for _, err := range c.StatementAll(ctx, iban, from, time.Now(), 0) {
				return err
			}

			return nil
		}),
		"business.Client.CreateContact": on(func(ctx ctx, c *business.Client) error {
			return c.CreateContact(ctx, &business.CreateContactRequest{INN: "3096889974", IBAN: iban})
		}),
		"business.Client.CreateSalaryRegistry": on(func(ctx ctx, c *business.Client) error {
			return errOf(c.CreateSalaryRegistry(ctx, callID, &business.CreateSalaryRegistryRequest{
				RegistryName: "a", SenderIBAN: iban, SalaryRegistryType: "salary", From: day, To: day, Recipients: recipients,
			}))
		}),
		"business.Client.SubmitSalaryRegistryBatch": on(func(ctx ctx, c *business.Client) error {
			return errOf(c.SubmitSalaryRegistryBatch(ctx, callID, &business.SubmitSalaryRegistryBatchRequest{
				RegistryReference: callID, SenderIBAN: iban, SalaryRegistryType: "salary", From: day, To: day, Recipients: recipients,
			}))
		}),
		"business.Client.DeleteImport": on(func(ctx ctx, c *business.Client) error { return c.DeleteImport(ctx, month) }),
		"business.Client.ImportStatus": on(func(ctx ctx, c *business.Client) error { return errOf(c.ImportStatus(ctx, month)) }),
		"business.Client.DeletePayslips": on(func(ctx ctx, c *business.Client) error {
			return c.DeletePayslips(ctx, &business.DeletePayslipsRequest{Period: month, Identifications: []string{"1"}})
		}),
		"business.Client.PayslipPDF": on(func(ctx ctx, c *business.Client) error { return errOf(c.PayslipPDF(ctx, "1", month)) }),
		"business.Client.PreparePayment": on(func(ctx ctx, c *business.Client) error {
			return errOf(c.PreparePayment(ctx, callID, &business.PaymentRequest{
				SenderIBAN: iban, Receiver: business.PaymentReceiver{IBAN: iban, EDRPOU: "12345678", Name: "a"},
				Destination: "test payment", Amount: 100, Currency: "980",
			}))
		}),
		"business.Client.SaveWebhook": on(func(ctx ctx, c *business.Client) error {
			return c.SaveWebhook(ctx, &business.WebhookRequest{
				Login: "a", TokenSecret: "one", SigningSecret: "two", TokenURL: hook, HookURL: hook,
			})
		}),
		"business.Client.SearchSalaryRegistryRecipients": on(func(ctx ctx, c *business.Client) error {
			return errOf(c.SearchSalaryRegistryRecipients(ctx, &business.SearchSalaryRegistryRecipientRequest{
				RegistryID: callID, INN: "3096889974",
			}))
		}),
		"business.Client.SendPayslipsToMobile": on(func(ctx ctx, c *business.Client) error {
			return errOf(c.SendPayslipsToMobile(ctx, month))
		}),
		"business.Client.UploadPayslips": on(func(ctx ctx, c *business.Client) error {
			return errOf(c.UploadPayslips(ctx, &business.BatchPayslipRequest{Period: month, Employees: business.BatchEmployees{{
				Identification: "3262002039", Attributes: business.BatchAttributes{{AttributeName: "a", Value: "1"}},
			}}}))
		}),
		"acquiring.Client.CreateInvoice": on(func(ctx ctx, c *acquiring.Client) error {
			return errOf(c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 100, Currency: 980}))
		}),
		"acquiring.Client.PaymentDirect": on(func(ctx ctx, c *acquiring.Client) error {
			return errOf(c.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{
				Amount: 100, Currency: 980, CardData: acquiring.CardData{PAN: "4444333322221111", Exp: "0130", CVV: "123"},
			}))
		}),
		"acquiring.Client.POSTransactionCancel": on(func(ctx ctx, c *acquiring.Client) error {
			return c.POSTransactionCancel(ctx, &acquiring.POSTransactionCancelRequest{RRN: "a", Amount: 100})
		}),
		"acquiring.Client.POSTransactionCancelWithResponse": on(func(ctx ctx, c *acquiring.Client) error {
			return errOf(c.POSTransactionCancelWithResponse(ctx, &acquiring.POSTransactionCancelRequest{RRN: "a", Amount: 100}))
		}),
		"acquiring.Client.SubscriptionCreate": on(func(ctx ctx, c *acquiring.Client) error {
			return errOf(c.SubscriptionCreate(ctx, &acquiring.SubscriptionCreateRequest{Amount: 100, Interval: "1m"}))
		}),
		"acquiring.Client.SubscriptionEdit": on(func(ctx ctx, c *acquiring.Client) error {
			return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{SubscriptionID: "a", Action: acquiring.SubscriptionCancel})
		}),
		"acquiring.Client.SyncPayment": on(func(ctx ctx, c *acquiring.Client) error {
			return errOf(c.SyncPayment(ctx, &acquiring.SyncPaymentRequest{
				Amount: 100, Currency: 980, ApplePay: &acquiring.ApplePayPayload{Token: "a", Exp: "0130"},
			}))
		}),
		"acquiring.Client.WalletPayment": on(func(ctx ctx, c *acquiring.Client) error {
			return errOf(c.WalletPayment(ctx, &acquiring.WalletPaymentRequest{
				CardToken: "a", Amount: 100, Currency: 980, InitiationKind: acquiring.InitMerchant,
			}))
		}),
		"openbanking.Client.Accounts": on(func(ctx ctx, c *openbanking.Client) error {
			return errOf(c.Accounts(ctx, openbanking.AccountsOptions{AccountOptions: psu}))
		}),
		"openbanking.Client.Balances": on(func(ctx ctx, c *openbanking.Client) error {
			return errOf(c.Balances(ctx, callID, psu))
		}),
		"openbanking.Client.CreateConsent": on(func(ctx ctx, c *openbanking.Client) error {
			rights := []openbanking.AccountAccessRights{{
				Account: openbanking.Account{IBAN: iban, Currency: "UAH"}, Rights: []openbanking.AccessRight{openbanking.AccessBalances},
			}}

			return errOf(c.CreateConsent(ctx, &openbanking.CreateConsentRequest{
				Access: openbanking.AccountAccess{Cards: rights}, ConsentType: openbanking.ConsentDetailed,
				ValidTo: openbanking.NewDate(from.AddDate(0, 1, 0)), FrequencyPerDay: 4,
			}, openbanking.InitiationOptions{PSU: openbanking.PSU{IPAddress: psu.PSUIPAddress}}))
		}),
		"openbanking.Client.CreatePayment": on(func(ctx ctx, c *openbanking.Client) error {
			return errOf(c.CreatePayment(ctx, openbanking.InstantCreditTransfers, &openbanking.CreatePaymentRequest{
				InstructedAmount: openbanking.Amount{Currency: "UAH", Value: "1.00"}, CreditorAccount: account, DebtorAccount: account,
				Creditor: openbanking.Creditor{Name: "a", CreditorID: "12345678", CreditorIDType: openbanking.CreditorUSRC},
			}, openbanking.InitiationOptions{PSU: openbanking.PSU{IPAddress: psu.PSUIPAddress}}))
		}),
		"openbanking.Client.StartPaymentAuthorisation": on(func(ctx ctx, c *openbanking.Client) error {
			return errOf(c.StartPaymentAuthorisation(ctx, openbanking.InstantCreditTransfers, callID, openbanking.AuthorisationOptions{}))
		}),
		"openbanking.Client.RequestTestCertificate": on(func(ctx ctx, c *openbanking.Client) error {
			return errOf(c.RequestTestCertificate(ctx, &openbanking.CertificateRequest{
				Organization: "a", ContactPerson: "b", Phone: "+380501234567", Email: "test@example.com", Description: "c",
				EDRPOU: "12345678", CSRPEM: csr,
			}))
		}),
		"openbanking.Client.TestCertificateStatus": on(func(ctx ctx, c *openbanking.Client) error {
			return errOf(c.TestCertificateStatus(ctx, csr))
		}),
		"openbanking.Client.Transactions": on(func(ctx ctx, c *openbanking.Client) error {
			return errOf(c.Transactions(ctx, callID, transactions))
		}),
		"openbanking.Client.TransactionsAll": on(func(ctx ctx, c *openbanking.Client) error {
			for v, err := range c.TransactionsAll(ctx, callID, transactions) {
				results = append(results, v)
				if err != nil {
					return err
				}
			}

			return nil
		}),
		"jar.Client.ByShortID": on(func(ctx ctx, c *jar.Client) error { return errOf(c.ByShortID(ctx, "2vVf3uGx9K")) }),
		"installment.Client.CreateOrder": on(func(ctx ctx, c *installment.Client) error {
			return errOf(c.CreateOrder(ctx, &installment.CreateOrderRequest{
				StoreOrderID: "1", ClientPhone: "+380501234561", TotalSum: installment.NewMoney(100, 0), Products: products,
				Invoice:           installment.CreateOrderInvoice{Number: "1", Date: day, Source: installment.SourceInternet},
				AvailablePrograms: []installment.Program{{Type: "payment_installments", AvailablePartsCount: []int{3}}},
			}))
		}),
		"installment.Client.CreateQRCart": on(func(ctx ctx, c *installment.Client) error { return c.CreateQRCart(ctx, cart) }),
		"installment.Client.CreateQRCartWithResponse": on(func(ctx ctx, c *installment.Client) error {
			return errOf(c.CreateQRCartWithResponse(ctx, cart))
		}),
		"installment.Client.DailyReport": on(func(ctx ctx, c *installment.Client) error { return errOf(c.DailyReport(ctx, day)) }),
		"installment.Client.GuaranteeLetterData": on(func(ctx ctx, c *installment.Client) error {
			return errOf(c.GuaranteeLetterData(ctx, letter))
		}),
		"installment.Client.GuaranteeLetterDataV2": on(func(ctx ctx, c *installment.Client) error {
			return errOf(c.GuaranteeLetterDataV2(ctx, letter))
		}),
		"installment.Client.GuaranteeLetterPDF": on(func(ctx ctx, c *installment.Client) error {
			return errOf(c.GuaranteeLetterPDF(ctx, letter))
		}),
		"installment.Client.ReturnOrder": on(func(ctx ctx, c *installment.Client) error {
			return errOf(c.ReturnOrder(ctx, &installment.ReturnRequest{
				OrderID: callID, Sum: installment.NewMoney(1, 0), StoreReturnID: "1", ReturnMoneyToCard: true,
			}))
		}),
		"installment.Client.ValidateClient": on(func(ctx ctx, c *installment.Client) error {
			return errOf(c.ValidateClient(ctx, "+380501234561"))
		}),
		"installment.Client.ValidateClientLegacy": on(func(ctx ctx, c *installment.Client) error {
			return errOf(c.ValidateClientLegacy(ctx, "+380501234561"))
		}),
	}
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}

	return nil
}

func certificateRequest(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	require.NoError(t, err)

	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

// requestBuilders lists the functions of the module that call
// http.NewRequest or http.NewRequestWithContext, with their place.
func requestBuilders(t *testing.T) map[string]token.Position {
	t.Helper()
	root, fset, found := filepath.Join("..", ".."), token.NewFileSet(), map[string]token.Position{}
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
			if d.Name() == "testdata" || d.Name()[0] == '.' || noRequests[rel] != "" || statErr == nil {
				return fs.SkipDir
			}
		}
		if d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			name := filepath.ToSlash(filepath.Dir(rel)) + "."
			if fn, ok := decl.(*ast.FuncDecl); ok {
				if fn.Recv != nil {
					name += strings.TrimPrefix(receiver(fn.Recv.List[0].Type), "*") + "."
				}
				name += fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if ok && slices.Contains([]string{"NewRequest", "NewRequestWithContext"}, sel.Sel.Name) {
					found[name] = fset.Position(sel.Pos())
				}

				return true
			})
		}

		return nil
	}))
	require.NotEmpty(t, found)

	return found
}

func receiver(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.StarExpr:
		return receiver(e.X)
	case *ast.IndexExpr:
		return receiver(e.X)
	case *ast.Ident:
		return e.Name
	default:
		return "?"
	}
}
