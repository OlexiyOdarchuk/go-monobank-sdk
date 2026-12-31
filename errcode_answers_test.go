package monobank_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// errCodeIsData are the methods whose answer can carry the code of a failed
// payment (decision of 2026-12-31 in #633).
var errCodeIsData = map[string]bool{
	"acquiring.InvoiceStatus": true, "acquiring.PollInvoice": true,
	"acquiring.SyncPayment": true, "acquiring.PaymentDirect": true, "acquiring.WalletPayment": true,
}

// completeAnswer has every field that a method needs, with the id "a1" that the
// calls ask for, and ofItsOwn those that another method needs with another value.
const completeAnswer = `"id":"a1","invoiceId":"a1","pageUrl":"https://a.example","status":"success","amount":100,"ccy":980,
	"merchantId":"m","shortQrId":"q","subscriptionId":"a1","payments":[],"list":[],"checks":[],"wallet":[],"contacts":[],"recipients":[],"key":"k","iban":"UA1","balance":1,
	"state":"DRAFT","registryState":"SAVED","tokenRequestId":"t","acceptUrl":"https://a.example","permissions":"p","grants":[],
	"requestId":"r","deeplink":"https://a.example","clientId":"c","paymentId":"p","order_id":"o","fully_paid":true,"orders":[],
	"found":true,"validUntil":null,"accounts":[],"account":{"iban":"UA1"},"consentStatus":"valid","consentId":"c","transactionStatus":"RCVD",
	"cancelList":[{"status":"success","amount":1,"ccy":980}],"authorisationIds":["a"],"authorisationId":"a","scaStatus":"received","access":{},"balances":[],"transactions":{}`

var ofItsOwn = map[string]string{
	"installment.ReturnOrder":           `"status":"OK"`,
	"installment.GuaranteeLetterData":   `"header":{"request_id":"r"}`,
	"installment.GuaranteeLetterDataV2": `"header":{"request_id":"r"}`,
	"acquiring.MonoPayKeyImport":        `"result":{"keyId":"k"}`,
	"acquiring.MonoPayKeyList":          `"result":[]`,
	"acquiring.Receipt":                 `"file":"JVBERi0="`,
	"business.Account":                  `"currency":980`,
	"personal.PaymentStatus":            `"paymentId":"a1"`, // the id that was asked for, as in those below
	"personal.CancelPayment":            `"paymentId":"a1"`,
	"corporate.SignatureStatus":         `"requestId":"a1"`,
	"corporate.RevokeGrant":             `"requestId":"a1"`,
	"corporate.Rename":                  `"renameRequest":{"status":"review","name":"a1"}`,
	"corporate.RenameCancel":            `"renameRequest":{"status":"canceled"}`,
	"business.ImportStatus":             `"result":{"status":"COMPLETED","totalEmployees":1,"totalSuccessEmployees":1,"totalFailedEmployees":0}`,
	"business.SendPayslipsToMobile":     `"result":{"status":"ok","employeesSent":1}`,
	"jar.ByLongID":                      `"currency":980,"jarId":"a1"`,
	"jar.ByShortID":                     `"currency":980,"extJarId":"a1"`,
	"openbanking.Consent":               `"consentType":"detailed","recurringIndicator":true,"validTo":"2026-01-02","frequencyPerDay":4`,
	"business.UploadPayslips":           `"result":{"status":"ok","batchStats":{"employeesInBatch":2,"successInBatch":1,"failedInBatch":1},"overallStats":{"totalEmployees":2,"totalSuccessEmployees":1,"totalFailedEmployees":1}}`,
}

// errorFields are the fields in which the APIs say what went wrong. A 2xx with
// one of them that is not blank is an error (decision of 2026-12-31 in #663).
var errorFields = []string{"errCode", "errorCode", "errorDescription"}

// notAnObject are the methods whose good answer is a list, a document or a key.
var notAnObject = map[string]bool{
	"bank.Rates": true, "bank.ServerKey": true, "business.AccountBalances": true, "business.Accounts": true,
	"business.PayslipPDF": true, "business.SalaryRegistryTypes": true, "business.Statement": true, "business.StatementAll": true,
	"corporate.MonoID": true, "corporate.Transactions": true, "corporate.TransactionsRange": true, "corporate.TransactionsRangeIter": true,
	"personal.Transactions": true, "personal.TransactionsRange": true, "personal.TransactionsRangeIter": true,
	"installment.GuaranteeLetterPDF": true,
}

// A whole answer with an errCode is an error, whatever stands beside it, unless
// the code is data of that answer. The rule is the one of #633.
func TestEveryCall_errCodeInSuccess(t *testing.T) {
	if testing.Short() {
		t.Skip("compares a table, one call after another")
	}
	// GrantsIter paces its requests: 10 a minute.
	synctest.Test(t, checkErrCodeInSuccess)
}

func checkErrCodeInSuccess(t *testing.T) {
	t.Helper()
	// The clock starts in 2000, and the walk asks for statements of 2026.
	time.Sleep(time.Until(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)))
	bank := &replies{}
	writes, reads := allCalls(t, bank)

	var checkField func(name string, w writeCall, status, wantNotes int, field, good string)
	check := func(name string, w writeCall, write bool) {
		wantNotes := 0
		if write {
			wantNotes = 1
		}
		status := http.StatusOK
		if !slices.Contains(w.expected, http.StatusOK) {
			status = w.expected[0]
		}
		if status == http.StatusNoContent {
			return // it has no body
		}
		good := goodAnswer(name)
		for _, field := range errorFields {
			checkField(name, w, status, wantNotes, field, good)
		}
	}
	checkField = func(name string, w writeCall, status, wantNotes int, field, good string) {
		data := field == "errCode" && errCodeIsData[name]
		// The bodies are written with errCode for each of the fields.
		ask := func(body string) (err error, code string) { //nolint:revive // the code is a detail of the error
			body = strings.ReplaceAll(body, `"errCode"`, `"`+field+`"`)
			bank.sent, bank.list = 0, []reply{{status, body, false}}
			err = w.call()
			assert.Equal(t, 1, bank.sent, "%s, %s", name, body)
			assert.Equal(t, err != nil && saidOf(name, err) > 0, monobank.MayHaveBeenDone(err), "%s: %v", name, err)
			var answer *monobank.APIError
			var ofJar *jar.APIError
			switch {
			case errors.As(err, &answer) && answer.StatusCode == status:
				code = answer.ErrorCode
				if strings.HasPrefix(name, "acquiring.") && field == "errCode" {
					code = string(acquiring.Code(err))
				}
				if field == "errorDescription" {
					code = answer.ErrorDescription
				}
			case errors.As(err, &ofJar) && ofJar.StatusCode == status:
				if code = ofJar.ErrCode; field == "errorDescription" {
					code = ofJar.ErrorDescription
				}
			case errors.Is(err, installment.ErrIncompleteResponse) && strings.Contains(err.Error(), "the answer has "+field+" Q7"):
				code = "Q7"
			}

			return err, code
		}
		for _, body := range []string{
			`{"errCode":"Q7"}`, `{"errCode":"Q7","errText":"no"}`, `{"errCode":"Q7","list":[]}`,
			`{"errCode":"Q7","result":{"list":[],"grants":[null,{"id":" "}]}}`,
			`{"errText":"no","traceId":"tr","result":null,"data":{},"id":"","errCode":"Q7"}`,
		} {
			err, code := ask(body)
			if !assert.Error(t, err, "%s, %s", name, body) {
				continue
			}
			assert.Equal(t, "Q7", code, "%s, %s: %v", name, body, err)
			assert.Equal(t, wantNotes, saidOf(name, err), "%s, %s: %v", name, body, err)
		}

		if !strings.HasPrefix(name, "jar.") { // a stricter rule of its own
			err, code := ask(`{"errCode":"Q7","other":1}`)
			require.Error(t, err, name)
			if data {
				assert.Empty(t, code, name)
				assert.Contains(t, err.Error(), ", but errCode Q7", name)
			} else {
				assert.Equal(t, "Q7", code, "%s: %v", name, err)
			}
			if err, code = ask(`{"errCode":"Q7","status":"error","message":"m"}`); !data {
				require.Error(t, err, name)
				assert.Equal(t, "Q7", code, "%s: %v", name, err)
			}
			if !notAnObject[name] {
				err, _ = ask("{" + good + "}")
				require.NoError(t, err, name)
			}
			err, code = ask(`{"errCode":"Q7",` + good + "}")
			if data {
				require.NoError(t, err, name)
			} else {
				require.Error(t, err, name)
				assert.Equal(t, "Q7", code, "%s: %v", name, err)
				assert.Equal(t, wantNotes, saidOf(name, err), "%s: %v", name, err)
			}
			// Repeated, it is a refusal if any of the values is filled, and the last
			// filled one is the code (decision of 2026-12-31).
			for _, tc := range []struct{ first, second, code string }{
				{`"Q7"`, `""`, "Q7"}, {`""`, `"Q7"`, "Q7"}, {`"Q7"`, `null`, "Q7"}, {`null`, `"Q7"`, "Q7"},
				{`"Q6"`, `"Q7"`, "Q7"}, {`""`, `""`, ""}, {`""`, `null`, ""},
			} {
				body := `{"errCode":` + tc.first + `,` + good + `,"errCode":` + tc.second + "}"
				if notAnObject[name] {
					if tc.code == "" {
						continue
					}
					body = `{"errCode":` + tc.first + `,"other":1,"errCode":` + tc.second + "}"
				}
				err, code := ask(body)
				require.Error(t, err, "%s: %s", name, body)
				assert.Equal(t, wantNotes, saidOf(name, err), "%s, %s: %v", name, body, err)
				if tc.code == "" || data {
					assert.Empty(t, code, "%s: %s", name, body)
					require.ErrorContains(t, err, `field "`+field+`" is repeated`, "%s: %s", name, body)

					continue
				}
				assert.Equal(t, tc.code, code, "%s, %s: %v", name, body, err)
				assert.NotContains(t, err.Error(), "is repeated", name)
			}
			for _, value := range []string{`null`, `""`, `" "`, `false`, `[]`, `{}`, `[null,{"a":[false," "]}]`} {
				if !notAnObject[name] {
					err, _ = ask(`{"errCode":` + value + `,` + good + "}")
					require.NoError(t, err, "%s: %s", name, value)
				}
			}
			for value, shown := range map[string]string{`0`: "0", `-1.5`: "-1.5", `true`: field, `["s3cret"]`: field, `{"a":0}`: field} {
				if err, _ = ask(`{"errCode":` + value + `,` + good + "}"); data {
					require.NoError(t, err, "%s: %s", name, value)

					continue
				}
				require.ErrorContains(t, err, shown, "%s: %s", name, value)
				assert.NotContains(t, err.Error(), "s3cret", name)
				assert.Equal(t, wantNotes, saidOf(name, err), "%s: %v", name, err)
			}
			_, code = ask(`{"errCode":" ","list":[]}`)
			assert.Empty(t, code, name)
		}
	}
	defer func() { assert.False(t, bank.marked) }()
	for name, w := range writes {
		check(name, w, true)
	}
	for name, w := range reads {
		// Auth is a short form of AuthWithOptions; the receipt is sent by e-mail.
		check(name, w, name == "corporate.Auth" || name == "acquiring.Receipt")
	}
}

// allCalls has a call of every method that reads an answer, against bank.
func allCalls(t *testing.T, bank *replies) (writes, reads map[string]writeCall) {
	t.Helper()
	writes = writeCalls(t, bank)
	delete(writes, "openbanking.RequestTestCertificate")
	reads = clientCalls(t, bank, func(full string) bool {
		why := writesSentOnce[full] + writesRepeatable[full]

		return full != "openbanking.RequestTestCertificate" && (why == "" || strings.Contains(why, "a read"))
	})
	hc := &http.Client{Transport: bank}
	parts, err := installment.New("store", "secret", installment.WithBaseURL("https://bank.example"), installment.WithHTTPClient(hc))
	require.NoError(t, err)
	jars, err := jar.New(jar.WithHTTPClient(hc))
	require.NoError(t, err)
	ctx := t.Context()
	order := &installment.OrderDataRequest{OrderID: "o"}
	for name, call := range map[string]func() error{
		"installment.GuaranteeLetterPDF":    func() error { return fails(parts.GuaranteeLetterPDF(ctx, order)) },
		"installment.GuaranteeLetterData":   func() error { return fails(parts.GuaranteeLetterData(ctx, order)) },
		"installment.GuaranteeLetterDataV2": func() error { return fails(parts.GuaranteeLetterDataV2(ctx, order)) },
		"installment.OrderState":            func() error { return fails(parts.OrderState(ctx, "o")) },
		"installment.OrderInfo":             func() error { return fails(parts.OrderInfo(ctx, "o")) },
		"installment.OrderData":             func() error { return fails(parts.OrderData(ctx, "o")) },
		"installment.CheckPaid":             func() error { return fails(parts.CheckPaid(ctx, "o")) },
		"installment.DailyReport":           func() error { return fails(parts.DailyReport(ctx, "2026-01-02")) },
		"installment.ValidateClientLegacy":  func() error { return fails(parts.ValidateClientLegacy(ctx, "+380501234561")) },
		"installment.ValidateClient":        func() error { return fails(parts.ValidateClient(ctx, "+380501234561")) },
		"jar.ByLongID":                      func() error { return fails(jars.ByLongID(ctx, "a1")) },
		"jar.ByShortID":                     func() error { return fails(jars.ByShortID(ctx, "a1")) },
	} {
		reads[name] = writeCall{call: call, expected: []int{http.StatusOK}}
	}
	require.Greater(t, len(reads), 60)

	return writes, reads
}

// goodAnswer is an answer that the method name takes.
func goodAnswer(name string) string {
	own, ok := ofItsOwn[name]
	if !ok {
		return completeAnswer
	}
	// A field that is read must not come twice.
	key, _, _ := strings.Cut(own, ":")

	return regexp.MustCompile(key+`:("[^"]*"|\{[^}]*\}|\[[^\]]*\]),`).ReplaceAllString(completeAnswer, "") + "," + own
}

// saidOf counts how often err, of the method name, says that the bank may have
// done it.
func saidOf(name string, err error) (n int) {
	if name == "acquiring.Receipt" {
		return strings.Count(err.Error(), "the letter may have been sent")
	}
	for _, note := range notes {
		n += strings.Count(err.Error(), note)
	}

	return n
}

// What a write has made is not lost when an errCode stands beside its id: the
// result comes with the error. Any other error comes alone (decision of
// 2026-12-31 in #633).
func TestWrites_idBesideAnErrCode(t *testing.T) {
	bank := &replies{}
	opts := []monobank.Option{monobank.WithHTTPDoer(bank), monobank.WithRetry(1, 1, 1)}
	parts, err := installment.New("store", "secret", installment.WithBaseURL("https://bank.example"),
		installment.WithHTTPClient(&http.Client{Transport: bank}))
	require.NoError(t, err)
	corp, err := corporate.New(publicMaker{}, opts...)
	require.NoError(t, err)
	biz, own, shop := business.New("tok", opts...), personal.New("tok", opts...), acquiring.New("tok", opts...)
	open := openbanking.New(opts...)
	ctx := t.Context()
	const (
		uuid = "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
		iban = "UA413220010000026206347644036"
	)
	recipients := business.SalaryRecipients{{INN: "3262002039", IBAN: iban, FullName: "Тест", Amount: 100}}
	products := []installment.Product{{Name: "a", Count: 1, Sum: installment.MoneyFromKopecks(100)}}
	calls := map[string]struct {
		answer string // with %s for the id
		call   func() (id string, err error)
	}{
		"business.PreparePayment": {`"id":"%s"`, func() (string, error) {
			out, err := biz.PreparePayment(ctx, uuid, &business.PaymentRequest{
				SenderIBAN: iban, Receiver: business.PaymentReceiver{IBAN: iban, EDRPOU: "12345678", Name: "ТОВ"},
				Destination: "оплата за послуги", Amount: 100, Currency: "980",
			})

			return idOf(out, func() string { return out.ID }), err
		}},
		"business.CreateSalaryRegistry": {`"id":"%s"`, func() (string, error) {
			out, err := biz.CreateSalaryRegistry(ctx, uuid, &business.CreateSalaryRegistryRequest{
				RegistryName: "a", SenderIBAN: iban, SalaryRegistryType: "salary", From: "2026-01-01", To: "2026-01-31", Recipients: recipients,
			})

			return idOf(out, func() string { return out.ID }), err
		}},
		"business.SubmitSalaryRegistryBatch": {`"id":"%s"`, func() (string, error) {
			out, err := biz.SubmitSalaryRegistryBatch(ctx, uuid, &business.SubmitSalaryRegistryBatchRequest{
				RegistryReference: "r", RegistryName: "a", SenderIBAN: iban, SalaryRegistryType: "salary",
				From: "2026-01-01", To: "2026-01-31", Recipients: recipients,
			})

			return idOf(out, func() string { return out.ID }), err
		}},
		"corporate.Auth": {`"tokenRequestId":"%s","acceptUrl":"https://a.example"`, func() (string, error) {
			out, err := corp.Auth(ctx, "https://example.test/callback")

			return idOf(out, func() string { return out.RequestID }), err
		}},
		"corporate.AuthWithOptions": {`"tokenRequestId":"%s","acceptUrl":"https://a.example"`, func() (string, error) {
			out, err := corp.AuthWithOptions(ctx, "", corporate.AuthOptions{})

			return idOf(out, func() string { return out.RequestID }), err
		}},
		"corporate.SignatureCreate": {`"requestId":"%s"`, func() (string, error) {
			out, err := corp.SignatureCreate(ctx, &corporate.SignatureCreateRequest{Documents: []corporate.Document{{
				Name: "a.pdf", Type: "pdf", Hash: strings.Repeat("ab", 32), HashType: corporate.HashDstu256,
			}}})

			return idOf(out, func() string { return out.RequestID }), err
		}},
		"installment.CreateOrder": {`"order_id":"%s"`, func() (string, error) {
			out, err := parts.CreateOrder(ctx, &installment.CreateOrderRequest{
				StoreOrderID: "ORD-1", ClientPhone: "+380501234561", TotalSum: installment.MoneyFromKopecks(250000), Products: products,
				Invoice:           installment.CreateOrderInvoice{Number: "INV-1", Date: "2026-05-13", Source: installment.SourceInternet},
				AvailablePrograms: []installment.Program{{AvailablePartsCount: []int{3}}},
			})

			return idOf(out, func() string { return out.OrderID }), err
		}},
		"installment.CreateQRCartWithResponse": {`"id":"%s"`, func() (string, error) {
			out, err := parts.CreateQRCartWithResponse(ctx, &installment.CreateQRCartRequest{
				QRID: "q", StoreOrderID: uuid, ResultCallback: "https://example.test/cb", Products: products,
			})

			return idOf(out, func() string { return out.ID }), err
		}},
		"personal.CreatePayment": {`"paymentId":"%s"`, func() (string, error) {
			out, err := own.CreatePayment(ctx, personal.PaymentCreateRequest{
				ExternalID: "order", Receiver: personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: "0500000000"},
				Amount: money.New(15000, currency.UAH), Purpose: "purpose", CallbackURL: "https://example.test/callback",
			})

			return idOf(out, func() string { return out.PaymentID }), err
		}},
		"personal.CancelPayment": {`"paymentId":"%s"`, func() (string, error) {
			out, err := own.CancelPayment(ctx, "made-1")

			return idOf(out, func() string { return out.PaymentID }), err
		}},
		"openbanking.CreatePayment": {`"paymentId":"%s"`, func() (string, error) {
			account := openbanking.PaymentAccountReference{IBAN: iban, Currency: "UAH"}
			out, err := open.CreatePayment(ctx, openbanking.InstantCreditTransfers, &openbanking.CreatePaymentRequest{
				InstructedAmount: openbanking.Amount{Currency: "UAH", Value: "1.00"}, CreditorAccount: account, DebtorAccount: account,
				Creditor: openbanking.Creditor{Name: "a", CreditorID: "12345678", CreditorIDType: openbanking.CreditorUSRC},
			}, openbanking.InitiationOptions{PSU: openbanking.PSU{IPAddress: "192.0.2.1"}})

			return idOf(out, func() string { return out.PaymentID }), err
		}},
		"acquiring.POSTransactionCancelWithResponse": {`"tranId":"%s"`, func() (string, error) {
			out, err := shop.POSTransactionCancelWithResponse(ctx, &acquiring.POSTransactionCancelRequest{RRN: "r", Amount: 100})

			return idOf(out, func() string { return out.TranID }), err
		}},
		"acquiring.MonoPayKeyImport": {`"result":{"keyId":"%s"}`, func() (string, error) {
			return shop.MonoPayKeyImport(ctx, &acquiring.MonoPayKeyImportRequest{KeyValue: "a"})
		}},
		"acquiring.CreateInvoice": {`"invoiceId":"%s"`, func() (string, error) {
			out, err := shop.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 100})

			return idOf(out, func() string { return out.InvoiceID }), err
		}},
		"acquiring.SubscriptionCreate": {`"subscriptionId":"%s"`, func() (string, error) {
			out, err := shop.SubscriptionCreate(ctx, &acquiring.SubscriptionCreateRequest{Amount: 100, Interval: "1m"})

			return idOf(out, func() string { return out.SubscriptionID }), err
		}},
	}
	for name, tc := range calls {
		created := name == "installment.CreateOrder" || name == "installment.CreateQRCartWithResponse" || name == "openbanking.CreatePayment"
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		ask := func(body string, cut bool) (string, error) {
			bank.sent, bank.list = 0, []reply{{status, body, cut}}
			id, err := tc.call()
			assert.Equal(t, 1, bank.sent, name)
			require.Error(t, err, "%s: %s", name, body)
			assert.Equal(t, 1, saidOf(name, err), "%s: %v", name, err)
			assert.True(t, monobank.MayHaveBeenDone(err), "%s: %v", name, err)

			return id, err
		}
		with := func(id string) string { return strings.Replace(tc.answer, "%s", id, 1) }
		for _, field := range errorFields {
			id, err := ask(`{"`+field+`":"Q7",`+with("made-1")+`}`, false)
			assert.Equal(t, "made-1", id, "%s: %s", name, field)
			assert.Contains(t, err.Error(), "Q7", name)
		}
		id, err := ask(`{"errCode":"Q7",`+with("made-1")+`}`, false)
		beside := `,"state":5,"status":5,"message":5,"deeplink":5,"pageUrl":5}`
		if name == "personal.CancelPayment" { // its status is read with the rest or not at all
			beside = `,"payment":5}`
		}
		again, _ := ask(`{"errCode":"Q7",`+with("made-1")+beside, false)
		assert.Equal(t, "made-1", again, "%s: another field cannot be read", name)
		assert.Contains(t, err.Error(), "Q7", name)
		var logged strings.Builder
		slog.New(slog.NewJSONHandler(&logged, nil)).Error("x", "err", err)
		asJSON, _ := json.Marshal(err)
		for _, view := range []string{err.Error(), fmt.Sprintf("%v %+v %#v %q", err, err, err, err), logged.String(), string(asJSON)} {
			if name != "acquiring.CreateInvoice" && name != "acquiring.SubscriptionCreate" { // theirs is no secret
				assert.NotContains(t, view, "made-1", name)
			}
		}

		for _, none := range []string{`{"errCode":"Q7"}`, `{"errCode":"Q7",` + with(" ") + `}`, `{"errCode":"Q7","other":1}`} {
			id, _ = ask(none, false)
			assert.Equal(t, "", strings.TrimSpace(id), "%s: %s", name, none)
		}
		// A field that comes twice is an error too, and the id is kept if it is
		// not that one (the rule of 2026-12-31 in #677).
		id, err = ask(`{"errCode":null,`+with("made-1")+`,"ERRCODE":null}`, false)
		assert.Equal(t, "made-1", id, name)
		require.ErrorContains(t, err, "is repeated", name)
		if name != "acquiring.CreateInvoice" && name != "acquiring.SubscriptionCreate" { // theirs is no secret
			assert.NotContains(t, err.Error(), "made-1", name)
		}
		id, err = ask(`{`+with("made-1")+`,`+with("made-2")+`}`, false)
		assert.Equal(t, "", id, name)
		require.ErrorContains(t, err, "is repeated", name)
		id, _ = ask(`{"errCode":"Q7",`+with("made-1")+`,`+with("made-2")+`}`, false)
		assert.Equal(t, "", id, name)

		status = http.StatusAccepted // no method expects it
		for _, body := range []string{`{` + with("made-1") + `}`, `{"errCode":"Q7",` + with("made-1") + `}`} {
			id, _ = ask(body, false)
			assert.Equal(t, "", id, "%s: 202 %s", name, body)
		}
		if status = http.StatusOK; created {
			status = http.StatusCreated
		}
		if strings.HasPrefix(name, "installment.") { // without an errCode there is no result
			id, _ = ask(`{`+with("made-1")+`,"order_id":5,"id":5}`, false)
			assert.Equal(t, "", id, name)
		}
		id, _ = ask(`{"errCode":"Q7",`+with("made-1"), true)
		if strings.HasPrefix(name, "acquiring.") || strings.HasPrefix(name, "installment.") || strings.HasPrefix(name, "business.") {
			assert.Equal(t, "made-1", id, "%s: the id came before the break", name)
		} else {
			assert.Equal(t, "", id, name)
		}
	}
}

// idOf returns the id of out, "" if there is no result.
func idOf[T any](out *T, id func() string) string {
	if out == nil {
		return ""
	}

	return id()
}
