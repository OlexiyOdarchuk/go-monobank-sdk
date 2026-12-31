package undoc_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// notUTF8 is "Код" in windows-1251 after a word to look for in an error.
const notUTF8 = "Synytsia\xca\xee\xe4"

// textArguments are the arguments of the methods that refuse those of fill.
// Each call makes them anew.
func textArguments(csr string) map[string][]any {
	png := []byte("\x89PNG\r\n\x1a\n")
	from := time.Now().Add(-time.Hour)
	to := time.Now()
	recipients := business.SalaryRecipients{{FullName: "Петренко П.", INN: "3096889974", IBAN: iban, Amount: 1}}
	products := []installment.Product{{Name: "a", Count: 1, Sum: installment.NewMoney(100, 0)}}
	account := openbanking.PaymentAccountReference{IBAN: iban, Currency: "UAH"}
	psu := openbanking.AccountOptions{ConsentID: callID, PSUIPAddress: "192.0.2.1"}
	initiation := openbanking.InitiationOptions{PSU: openbanking.PSU{IPAddress: "192.0.2.1"}}
	letter := []any{&installment.OrderDataRequest{
		OrderID: callID, Invoice: &installment.OrderDataRequestInvoice{Number: "1", Date: day},
	}}
	cart := []any{&installment.CreateQRCartRequest{QRID: "qr", StoreOrderID: callID, Products: products, ResultCallback: hook}}
	transactions := []any{callID, openbanking.TransactionsOptions{
		AccountOptions: psu, BookingStatus: openbanking.BookingBoth, DateFrom: openbanking.NewDate(from),
	}}
	refund := []any{&acquiring.POSTransactionCancelRequest{RRN: "a", Amount: 100}}

	return map[string][]any{
		"personal.Client.SetWebHook":           {hook},
		"personal.Client.SetWebHookWithFilter": {hook, json.RawMessage(`{}`)},
		"personal.Client.CreatePayment": {personal.PaymentCreateRequest{
			ExternalID: callID, Amount: money.New(10000, 980), Purpose: "test payment",
			Receiver: personal.PaymentReceiver{Type: personal.PaymentReceiverCard, Card: "4444333322221111"},
		}},
		"personal.Client.Transactions":     {callID, from, to},
		"corporate.Client.Transactions":    {callID, callID, from, to},
		"corporate.Client.Auth":            {hook},
		"corporate.Client.SetWebHook":      {hook},
		"corporate.Client.AuthWithOptions": {hook, corporate.AuthOptions{}},
		"corporate.Client.Register": {&corporate.RegistrationRequest{
			Pubkey: []byte("PEM"), Name: "a", Description: "b", ContactPerson: "c", Phone: "380671234567", Email: "etc@example.com", Logo: png,
		}},
		"corporate.Client.SignatureCreate": {&corporate.SignatureCreateRequest{Documents: []corporate.Document{{
			Name: "a", Hash: strings.Repeat("0A", 32), HashType: corporate.HashDstu256, Type: corporate.DocTypePDF,
		}}}},
		"corporate.Client.UpdateCompany":  {&corporate.UpdateCompanyRequest{Logo: png}},
		"business.Client.Statement":       {iban, from, to, "", 0},
		"business.Client.StatementAll":    {iban, from, to, 0},
		"business.Client.Account":         {iban},
		"business.Client.AccountBalances": {iban, day, day},
		"business.Client.CreateSalaryRegistry": {callID, &business.CreateSalaryRegistryRequest{
			RegistryName: "a", SenderIBAN: iban, SalaryRegistryType: "salary", From: day, To: day, Recipients: recipients,
		}},
		"business.Client.SubmitSalaryRegistryBatch": {callID, &business.SubmitSalaryRegistryBatchRequest{
			RegistryReference: callID, SenderIBAN: iban, SalaryRegistryType: "salary", From: day, To: day, Recipients: recipients,
		}},
		"business.Client.DeleteImport":   {month},
		"business.Client.ImportStatus":   {month},
		"business.Client.DeletePayslips": {&business.DeletePayslipsRequest{Period: month, Identifications: []string{"1"}}},
		"business.Client.PayslipPDF":     {"1", month},
		"business.Client.PreparePayment": {callID, &business.PaymentRequest{
			SenderIBAN: iban, Receiver: business.PaymentReceiver{IBAN: iban, EDRPOU: "12345678", Name: "a"},
			Destination: "test payment", Amount: 100, Currency: "980",
		}},
		"business.Client.CreateContact": {&business.CreateContactRequest{
			FirstName: "a", LastName: "b", MiddleName: "c", INN: "3096889974", DocumentType: business.IDCard,
			DocumentNumber: "123456789", DocumentSeries: "d", IBAN: iban, PAN: "4444333322221111",
		}},
		"business.Client.SaveWebhook": {&business.WebhookRequest{
			Login: "a", TokenSecret: "one", SigningSecret: "two", TokenURL: hook, HookURL: hook,
		}},
		"business.Client.SearchSalaryRegistryRecipients": {&business.SearchSalaryRegistryRecipientRequest{
			RegistryID: callID, INN: "3096889974",
		}},
		"business.Client.SendPayslipsToMobile": {month},
		"business.Client.UploadPayslips": {&business.BatchPayslipRequest{Period: month, Employees: business.BatchEmployees{{
			Identification: "3262002039", Attributes: business.BatchAttributes{{AttributeName: "a", Value: "1"}},
		}}}},
		"acquiring.Client.CreateInvoice": {&acquiring.CreateInvoiceRequest{Amount: 100, Currency: 980}},
		"acquiring.Client.PaymentDirect": {&acquiring.PaymentDirectRequest{
			Amount: 100, Currency: 980, CardData: acquiring.CardData{PAN: "4444333322221111", Exp: "0130", CVV: "123"},
		}},
		"acquiring.Client.POSTransactionCancel":             refund,
		"acquiring.Client.POSTransactionCancelWithResponse": refund,
		"acquiring.Client.SubscriptionCreate":               {&acquiring.SubscriptionCreateRequest{Amount: 100, Interval: "1m"}},
		"acquiring.Client.SubscriptionEdit": {
			&acquiring.SubscriptionEditRequest{SubscriptionID: "a", Action: acquiring.SubscriptionCancel},
		},
		"acquiring.Client.SyncPayment": {&acquiring.SyncPaymentRequest{
			Amount: 100, Currency: 980, ApplePay: &acquiring.ApplePayPayload{Token: "a", Exp: "0130"},
		}},
		"acquiring.Client.WalletPayment": {&acquiring.WalletPaymentRequest{
			CardToken: "a", Amount: 100, Currency: 980, InitiationKind: acquiring.InitMerchant,
		}},
		"openbanking.Client.Accounts": {openbanking.AccountsOptions{AccountOptions: psu}},
		"openbanking.Client.Balances": {callID, psu},
		"openbanking.Client.CreateConsent": {&openbanking.CreateConsentRequest{
			Access: openbanking.AccountAccess{Cards: []openbanking.AccountAccessRights{{
				Account: openbanking.Account{IBAN: iban, Currency: "UAH"}, Rights: []openbanking.AccessRight{openbanking.AccessBalances},
			}}},
			ConsentType: openbanking.ConsentDetailed, ValidTo: openbanking.NewDate(from.AddDate(0, 1, 0)), FrequencyPerDay: 4,
		}, initiation},
		"openbanking.Client.CreatePayment": {openbanking.InstantCreditTransfers, &openbanking.CreatePaymentRequest{
			InstructedAmount: openbanking.Amount{Currency: "UAH", Value: "1.00"}, CreditorAccount: account, DebtorAccount: account,
			Creditor: openbanking.Creditor{Name: "a", CreditorID: "12345678", CreditorIDType: openbanking.CreditorUSRC},
		}, initiation},
		"openbanking.Client.StartPaymentAuthorisation": {openbanking.InstantCreditTransfers, callID, openbanking.AuthorisationOptions{}},
		"openbanking.Client.RequestTestCertificate": {&openbanking.CertificateRequest{
			Organization: "a", ContactPerson: "b", Phone: "+380501234567", Email: "test@example.com", Description: "c",
			EDRPOU: "12345678", CSRPEM: csr,
		}},
		"openbanking.Client.TestCertificateStatus": {csr},
		"openbanking.Client.Transactions":          transactions,
		"openbanking.Client.TransactionsAll":       transactions,
		"jar.Client.ByShortID":                     {"2vVf3uGx9K"},
		"installment.Client.CreateOrder": {&installment.CreateOrderRequest{
			StoreOrderID: "1", ClientPhone: "+380501234561", TotalSum: installment.NewMoney(100, 0), Products: products,
			Invoice:           installment.CreateOrderInvoice{Number: "1", Date: day, Source: installment.SourceInternet},
			AvailablePrograms: []installment.Program{{Type: "payment_installments", AvailablePartsCount: []int{3}}},
		}},
		"installment.Client.CreateQRCart":             cart,
		"installment.Client.CreateQRCartWithResponse": cart,
		"installment.Client.DailyReport":              {day},
		"installment.Client.GuaranteeLetterData":      letter,
		"installment.Client.GuaranteeLetterDataV2":    letter,
		"installment.Client.GuaranteeLetterPDF":       letter,
		"installment.Client.ReturnOrder": {&installment.ReturnRequest{
			OrderID: callID, Sum: installment.NewMoney(1, 0), StoreReturnID: "1", ReturnMoneyToCard: true,
		}},
		"installment.Client.ValidateClient":       {"+380501234561"},
		"installment.Client.ValidateClientLegacy": {"+380501234561"},
	}
}

// anotherWay are arguments with what cannot stand beside the first ones, or
// what a rule asks for beside a text.
func anotherWay(method string) [][]any {
	discounts := []acquiring.Adjustment{{Type: acquiring.AdjustmentDiscount, Mode: acquiring.AdjustmentPercent, Value: 1}}
	info := func() *acquiring.MerchantPaymInfo {
		return &acquiring.MerchantPaymInfo{
			Discounts:   slices.Clone(discounts),
			BasketOrder: []acquiring.BasketItem{{Name: "a", Code: "b", Qty: 1, Sum: 100, Total: 100, Discounts: slices.Clone(discounts)}},
		}
	}

	salary := func(from business.SalaryRecipient) []any {
		return []any{callID, &business.SubmitSalaryRegistryBatchRequest{
			RegistryReference: callID, SenderIBAN: iban, SalaryRegistryType: "salary", From: day, To: day,
			Recipients: business.SalaryRecipients{from},
		}}
	}
	receiver := func(to personal.PaymentReceiver) []any {
		return []any{personal.PaymentCreateRequest{ExternalID: callID, Amount: money.New(10000, 980), Purpose: "test payment", Receiver: to}}
	}

	return map[string][][]any{
		"business.Client.SearchSalaryRegistryRecipients": {{&business.SearchSalaryRegistryRecipientRequest{
			RegistryID: callID, DocumentType: business.IDCard, DocumentNumber: "123456789",
		}}},
		"business.Client.SubmitSalaryRegistryBatch": {salary(business.SalaryRecipient{
			FullName: "Петренко П.", DocumentType: business.IDCard, DocumentNumber: "123456789", IBAN: iban, Amount: 1,
		})},
		"business.Client.PreparePayment": {{callID, &business.PaymentRequest{
			SenderIBAN: iban, Receiver: business.PaymentReceiver{IBAN: iban, EDRPOU: "12345678", Name: "a"},
			Destination: "test payment", Amount: 100, Currency: "980",
			UltimateDebit: &business.UltimateDebit{ID: "3096889974", Name: "Петренко П."},
		}}},
		"personal.Client.CreatePayment": {
			receiver(personal.PaymentReceiver{Type: personal.PaymentReceiverIBAN, IBAN: iban, Name: "Петренко П.", Code: "3096889974"}),
			receiver(personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: "+380501234567"}),
		},
		"acquiring.Client.CreateInvoice": {{&acquiring.CreateInvoiceRequest{Amount: 100, MerchantPaymInfo: info()}}},
		"acquiring.Client.PaymentDirect": {{&acquiring.PaymentDirectRequest{
			Amount: 100, Currency: 980, CardData: acquiring.CardData{PAN: "4444333322221111", Exp: "0130", CVV: "123"}, MerchantPaymInfo: info(),
		}}},
		"acquiring.Client.SyncPayment": {
			{&acquiring.SyncPaymentRequest{Amount: 100, Currency: 980, CardData: &acquiring.SyncCardData{PAN: "4444333322221111", Exp: "0130", CVV: "123"}}},
			{&acquiring.SyncPaymentRequest{Amount: 100, Currency: 980, GooglePay: &acquiring.GooglePayPayload{Exp: "0130"}}},
		},
		"acquiring.Client.WalletPayment": {
			{&acquiring.WalletPaymentRequest{
				CardToken: "a", Amount: 100, Currency: 980, InitiationKind: acquiring.InitMerchant, MerchantPaymInfo: info(),
			}},
			{&acquiring.WalletPaymentRequest{Amount: 100, Currency: 980, InitiationKind: acquiring.InitMerchant}},
		},
	}[method]
}

// ownRule is the text of a refusal by a rule for that very value: a date, an
// IBAN, a tax number, an address, an enum.
var ownRule = regexp.MustCompile(`must be |must have only|outside ASCII|is not a letter|of the form|has no digit`)

// notReached is one by a rule about other fields: such a place needs other
// arguments, see anotherWay.
var notReached = regexp.MustCompile(`exactly one of|another type|given together|\]\.Value must|ultimateDebit`)

// inHeaders are the texts that go only into a header, byte for byte as they
// are.
var inHeaders = map[string]bool{
	"business.Client.PreparePayment: argument 1":                              true,
	"openbanking.Client.Accounts: argument 1.AccountOptions.ConsentID":        true,
	"openbanking.Client.Balances: argument 2.ConsentID":                       true,
	"openbanking.Client.Transactions: argument 2.AccountOptions.ConsentID":    true,
	"openbanking.Client.TransactionsAll: argument 2.AccountOptions.ConsentID": true,
}

// badRequest are the errors for a bad request: of one argument, else of the
// method, else of the client. installment and jar have none for every text.
var badRequest = map[string]error{
	"acquiring":   acquiring.ErrInvalidRequest,
	"business":    business.ErrInvalidRequest,
	"openbanking": openbanking.ErrInvalidRequest,
	"corporate":   corporate.ErrEmptyID,
	"personal":    personal.ErrEmptyID,

	"business.Client.SaveWebhook":          business.ErrInvalidWebhook,
	"corporate.Client.Rename":              corporate.ErrInvalidCompanyName,
	"corporate.Client.UpdateCompany":       corporate.ErrInvalidCompanyUpdate,
	"corporate.Client.Register":            corporate.ErrInvalidRegistration,
	"corporate.Client.SignatureCreate":     corporate.ErrInvalidSignatureRequest,
	"corporate.Client.Grants":              corporate.ErrInvalidGrantCursor,
	"corporate.Client.SetWebHook":          corporate.ErrInvalidWebHook,
	"personal.Client.SetWebHook":           personal.ErrInvalidWebHook,
	"personal.Client.SetWebHookWithFilter": personal.ErrInvalidWebHook,

	"personal.Client.CreatePayment: argument 1.ExternalID":    personal.ErrInvalidExternalID,
	"personal.Client.CreatePayment: argument 1.Purpose":       personal.ErrInvalidPurpose,
	"personal.Client.CreatePayment: argument 1.Receiver.Name": personal.ErrInvalidReceiver,
	"personal.Client.CreatePayment: argument 1.CallbackURL":   personal.ErrInvalidCallback,
}

func badRequestOf(client, method, where string) error {
	return cmp.Or(badRequest[where], badRequest[method], badRequest[client])
}

// TestEveryMethod_TextNotUTF8 puts text in windows-1251 into each text of each
// argument in turn, in every method that sends a request: an error that does
// not show the text, and no request.
func TestEveryMethod_TextNotUTF8(t *testing.T) {
	csr := certificateRequest(t)
	texts := 0
	synctest.Test(t, func(t *testing.T) {
		sent := 0
		for _, c := range everyClient(t, doFunc(func(*http.Request) (*http.Response, error) {
			sent++

			return nil, errors.New("sent")
		})) {
			v := reflect.ValueOf(c)
			for i := range v.NumMethod() {
				m := v.Method(i)
				if m.Type().NumIn() == 0 || m.Type().In(0) != reflect.TypeFor[context.Context]() {
					continue
				}
				name := strings.TrimPrefix(v.Type().String(), "*") + "." + v.Type().Method(i).Name
				call := func(args []reflect.Value) error {
					ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
					defer cancel()
					sent = 0

					return callArgs(m, append([]reflect.Value{reflect.ValueOf(ctx)}, args...))
				}
				_ = call(argumentsOf(m, textArguments(csr)[name]))
				assert.NotZero(t, sent, "%s: valid text is sent", name)

				reached := map[string]string{} // by place, why it was not
				for way := 0; way <= len(anotherWay(name)); way++ {
					for n := 0; ; n++ {
						given := textArguments(csr)[name]
						if way > 0 {
							given = anotherWay(name)[way-1]
						}
						args := argumentsOf(m, given)
						at := spoil(args, n)
						if at == "" {
							break
						}
						where := name + ": " + at
						err := call(args)
						if inHeaders[where] {
							continue
						}
						assert.Zero(t, sent, where)
						if !assert.Error(t, err, where) {
							continue
						}
						assert.NotContains(t, err.Error(), "Synytsia", where)
						switch text := err.Error(); {
						case strings.Contains(text, " is not valid UTF-8"):
							reached[where] = ""
							assert.NotContains(t, text, "may have", where)
							pkg, _, _ := strings.Cut(name, ".")
							assert.True(t, strings.HasPrefix(text, pkg+": "), "%s: %s", where, text)
							if want := badRequestOf(pkg, name, where); want != nil {
								assert.ErrorIs(t, err, want, where)
							}
						case !notReached.MatchString(text) && ownRule.MatchString(text):
							reached[where] = ""
						default:
							if why, ok := reached[where]; !ok || why != "" {
								reached[where] = text
							}
						}
					}
				}
				texts += len(reached)
				for where, why := range reached {
					assert.Empty(t, why, "%s: the text was not looked at", where)
				}
			}
		}
	})
	assert.Greater(t, texts, 300)
}

// argumentsOf returns the arguments of m after the context, which can be
// changed: given, or those of fill.
func argumentsOf(m reflect.Value, given []any) []reflect.Value {
	now := time.Now().Add(-24 * time.Hour)
	args := make([]reflect.Value, 0, m.Type().NumIn())
	for i := 1; i < m.Type().NumIn(); i++ {
		arg := reflect.New(m.Type().In(i)).Elem()
		switch {
		case given == nil:
			fill(arg, &now)
		case i <= len(given): // a variadic one may be left out
			arg.Set(reflect.ValueOf(given[i-1]).Convert(arg.Type()))
		}
		args = append(args, arg)
	}

	return args
}

// spoil puts notUTF8 into the text number n of args and returns its place, ""
// if there are fewer. What an optional field leads to is made for it, and only
// for it.
func spoil(args []reflect.Value, n int) string {
	for i, arg := range args {
		if at := spoilIn(arg, &n); at != "" {
			return fmt.Sprintf("argument %d%s", i+1, strings.TrimSuffix(at, "!"))
		}
	}

	return ""
}

// spoilIn counts n down and returns the place in v, with "!" at its end.
func spoilIn(v reflect.Value, n *int) string {
	hit := func() bool { *n--; return *n < 0 }
	switch v.Kind() {
	case reflect.String:
		if hit() {
			v.SetString(notUTF8)

			return "!"
		}
	case reflect.Pointer:
		to := v.Elem()
		if v.IsNil() {
			to = reflect.New(v.Type().Elem()).Elem()
		}
		if at := spoilIn(to, n); at != "" {
			v.Set(to.Addr())

			return at
		}
	case reflect.Struct:
		if v.Type().PkgPath() == "time" {
			return ""
		}
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if !f.IsExported() || f.Tag.Get("json") == "-" {
				continue
			}
			if at := spoilIn(v.Field(i), n); at != "" {
				return "." + f.Name + at
			}
		}
	case reflect.Slice:
		if v.Type() == reflect.TypeFor[json.RawMessage]() {
			if hit() {
				v.SetBytes([]byte(`{"a":"` + notUTF8 + `"}`))

				return "!"
			}
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return "" // sent as base64
		}
		first := reflect.MakeSlice(v.Type(), 1, 1)
		if v.Len() > 0 {
			reflect.Copy(first, v)
		}
		if at := spoilIn(first.Index(0), n); at != "" {
			v.Set(first)

			return "[0]" + at
		}
	case reflect.Map:
		for _, part := range []string{"key", "value"} {
			key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
			key.SetString("a")
			at := ""
			if part == "key" {
				at = spoilIn(key, n)
			} else {
				at = spoilIn(value, n)
			}
			if at != "" {
				v.Set(reflect.MakeMap(v.Type()))
				v.SetMapIndex(key, value)

				return " " + part + at
			}
		}
	}

	return ""
}

// marshalsNoRequest are the functions of the clients that encode something
// else than a request.
var marshalsNoRequest = map[string]string{
	"acquiring.object.asText":                   "a field of an answer",
	"acquiring.object.currencyAsNumber":         "a field of an answer",
	"acquiring.object.withoutOddRefundCurrency": "a list of an answer",
	"acquiring.unmarshalObject":                 "an answer",
	"acquiring.fieldsUpTo":                      "a part of an answer",
	"acquiring.decodePaymentInfo":               "an answer",
	"business.tokenIssuer.serve":                "the answer to the bank's token request",
	"business.writeWebhookProblem":              "the answer to a webhook",
}

// TestEveryRequestIsEncodedByReqtext looks for an encoding/json encoder in the
// packages of the clients.
func TestEveryRequestIsEncodedByReqtext(t *testing.T) {
	if testing.Short() {
		t.Skip("reads the sources")
	}
	found := map[string]bool{}
	for _, dir := range []string{"acquiring", "bank", "business", "corporate", "installment", "jar", "openbanking", "personal"} {
		require.NoError(t, filepath.WalkDir(filepath.Join("..", "..", dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
				return err
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, decl := range f.Decls {
				name := dir + "."
				if fn, ok := decl.(*ast.FuncDecl); ok {
					if fn.Name.Name == "MarshalJSON" {
						continue
					}
					if fn.Recv != nil {
						name += strings.TrimPrefix(receiver(fn.Recv.List[0].Type), "*") + "."
					}
					name += fn.Name.Name
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					sel, ok := n.(*ast.SelectorExpr)
					if !ok || !slices.Contains([]string{"Marshal", "MarshalIndent", "NewEncoder"}, sel.Sel.Name) {
						return true
					}
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "json" {
						found[name] = true
						if marshalsNoRequest[name] == "" {
							t.Errorf("%s: json.%s in %s: a request is encoded by reqtext.Marshal", fset.Position(sel.Pos()), sel.Sel.Name, name)
						}
					}

					return true
				})
			}

			return nil
		}))
	}
	for name := range marshalsNoRequest {
		assert.True(t, found[name], "%s encodes nothing now", name)
	}
}
