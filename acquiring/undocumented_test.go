package acquiring

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
)

// responseModels are the bodies of the 200 answers. The answers without a
// model in the spec are left out.
var responseModels = []reflect.Type{
	reflect.TypeFor[CreateInvoiceResponse](), reflect.TypeFor[InvoiceStatusResponse](), reflect.TypeFor[CancelResponse](),
	reflect.TypeFor[FinalizeResponse](), reflect.TypeFor[FiscalChecksResponse](), reflect.TypeFor[ReceiptResponse](),
	reflect.TypeFor[PaymentDirectResponse](), reflect.TypeFor[SyncPaymentResponse](), reflect.TypeFor[MerchantDetails](),
	reflect.TypeFor[EmployeeList](), reflect.TypeFor[ServerKey](), reflect.TypeFor[SubmerchantList](),
	reflect.TypeFor[StatementResponse](), reflect.TypeFor[MonoPayKeyImportResponse](), reflect.TypeFor[MonoPayKeyListResponse](),
	reflect.TypeFor[POSTransactionCancelResponse](), reflect.TypeFor[POSTransactionCancelStatusResponse](),
	reflect.TypeFor[QRList](), reflect.TypeFor[QRDetails](), reflect.TypeFor[SplitReceiverListResponse](),
	reflect.TypeFor[SplitReceiverDetails](), reflect.TypeFor[SubscriptionCreateResponse](),
	reflect.TypeFor[SubscriptionStatusResponse](), reflect.TypeFor[SubscriptionsListResponse](),
	reflect.TypeFor[SubscriptionPaymentsResponse](), reflect.TypeFor[TerminalListResponse](),
	reflect.TypeFor[T2PPaymentStatusResponse](), reflect.TypeFor[WalletResponse](), reflect.TypeFor[WalletPaymentResponse](),
}

func TestUndocumented_Models(t *testing.T) {
	undoctest.Models(t, reflect.TypeFor[Client]().PkgPath(), undocumented(), responseModels...)
}

// seen are the warns and the reports of a call that the bank answered with
// body.
func seen(t *testing.T, body string, call func(context.Context, *Client) error) (warns string, reports []string, err error) {
	t.Helper()
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	stop, ok := undoc.Capture(func(r *undoc.Report) { reports = append(reports, string(r.JSON())) })
	require.True(t, ok)
	defer stop()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	var log strings.Builder
	c := New("t", monobank.WithBaseURL(srv.URL), monobank.WithLogger(slog.New(slog.NewTextHandler(&log, nil))))
	err = call(t.Context(), c)

	return log.String(), reports, err
}

func statement(ctx context.Context, c *Client) error {
	_, err := c.Statement(ctx, time.Unix(1, 0), time.Unix(2, 0), "")

	return err
}

func invoiceStatus(ctx context.Context, c *Client) error {
	_, err := c.InvoiceStatus(ctx, "a")

	return err
}

// The answers follow the rules for ccy and for a field that does not fit.
func TestUndocumented_Answers(t *testing.T) {
	row := func(rest string) string {
		return `{"list":[{"invoiceId":"a","status":"success","amount":1,"ccy":"UAH"},{"invoiceId":"a","status":"success",` + rest + `}]}`
	}
	payment := func(ctx context.Context, c *Client) error {
		_, err := c.T2PPaymentStatus(ctx, "a")

		return err
	}
	qr := func(ctx context.Context, c *Client) error {
		_, err := c.QRDetails(ctx, "a")

		return err
	}
	create := func(ctx context.Context, c *Client) error {
		_, err := c.CreateInvoice(ctx, &CreateInvoiceRequest{Amount: 1})

		return err
	}
	importKey := func(ctx context.Context, c *Client) error {
		_, err := c.MonoPayKeyImport(ctx, &MonoPayKeyImportRequest{KeyValue: "a"})

		return err
	}
	for name, tt := range map[string]struct {
		call func(context.Context, *Client) error
		body string
		// want is in the report: the path, the types expected and got.
		want []string
		// missing is the field that the warn names, without a report.
		missing string
		fails   bool
	}{
		"ccy as text":             {call: statement, body: row(`"amount":1,"ccy":"980"`)},
		"ccy is no currency":      {call: statement, body: row(`"amount":1,"ccy":"zzz"`), want: []string{"list[].ccy", "integer", "string"}, fails: true},
		"ccy is a boolean":        {call: statement, body: row(`"amount":1,"ccy":true`), want: []string{"list[].ccy", "integer", "boolean"}, fails: true},
		"ccy with a fraction":     {call: statement, body: row(`"amount":1,"ccy":98.5`), want: []string{"list[].ccy", "integer", "number"}, fails: true},
		"ccy out of range":        {call: statement, body: row(`"amount":1,"ccy":3000000000`), want: []string{"list[].ccy", "integer", "integer"}, fails: true},
		"ccy below zero":          {call: statement, body: row(`"amount":1,"ccy":-980`), want: []string{"list[].ccy", "integer", "integer"}, fails: true},
		"no ccy":                  {call: statement, body: row(`"amount":1`), missing: "list[].ccy", fails: true},
		"ccy is null":             {call: statement, body: row(`"amount":1,"ccy":null`), missing: "list[].ccy", fails: true},
		"ccy is blank":            {call: statement, body: row(`"amount":1,"ccy":" "`), missing: "list[].ccy", fails: true},
		"ccy is 0":                {call: statement, body: row(`"amount":1,"ccy":0`), missing: "list[].ccy", fails: true},
		"another field, ccy":      {call: statement, body: row(`"amount":"x","ccy":"UAH"`), want: []string{"list[].amount", "integer", "string"}, fails: true},
		"not the first that is":   {call: statement, body: row(`"maskedPan":5,"amount":"x","ccy":980`), want: []string{"list[].amount", "integer", "string"}, fails: true},
		"two rows, the first":     {call: statement, body: `{"list":[{"status":"success","amount":1,"ccy":980,"invoiceId":5},{"invoiceId":"a","status":"success","amount":"x","ccy":980}]}`, want: []string{"list[].invoiceId", "string", "integer"}, fails: true},
		"a refund's ccy":          {call: statement, body: row(`"amount":1,"ccy":980,"cancelList":[{"amount":1,"ccy":980},{"amount":1,"ccy":"zz"}]`), want: []string{"list[].cancelList[].ccy", "integer", "string"}, fails: true},
		"a refund without ccy":    {call: statement, body: row(`"amount":1,"ccy":980,"cancelList":[{"amount":1}]`), missing: "list[].cancelList[].ccy", fails: true},
		"a receiver's amount":     {call: statement, body: row(`"amount":1,"ccy":980,"splitReceiverList":[{"amount":"x"}]`), want: []string{"list[].splitReceiverList[].amount", "integer", "string"}, fails: true},
		"a row is null":           {call: statement, body: `{"list":[null]}`, want: []string{"list[]", "object", "null"}, fails: true},
		"a row is no object":      {call: statement, body: `{"list":[5]}`, want: []string{"list[]", "object", "integer"}, fails: true},
		"a row's errCode":         {call: statement, body: row(`"amount":1,"errCode":"SECRET"`), missing: "list[].ccy", fails: true},
		"a row's errCode, amount": {call: statement, body: row(`"amount":"x","ccy":980,"errCode":"SECRET"`), want: []string{"list[].amount", "integer", "string"}, fails: true},
		"a list after another":    {call: statement, body: row(`"maskedPan":5,"amount":1,"ccy":980,"cancelList":5`), want: []string{"list[].cancelList", "array", "integer"}, fails: true},
		"no list":                 {call: statement, body: `{"list":5}`, want: []string{"list", "array", "integer"}, fails: true},
		"left empty":              {call: statement, body: row(`"maskedPan":5,"amount":1,"ccy":980`)},
		"a number for a code":     {call: statement, body: row(`"rrn":5,"amount":1,"ccy":980`)},
		"invoice's ccy":           {call: invoiceStatus, body: `{"invoiceId":"a","status":"success","amount":1,"ccy":"zz"}`, want: []string{"ccy", "integer", "string"}, fails: true},
		"finalAmount":             {call: invoiceStatus, body: `{"invoiceId":"a","status":"success","amount":1,"ccy":980,"finalAmount":"x"}`, want: []string{"finalAmount", "integer", "string"}, fails: true},
		"finalAmount, a refund":   {call: invoiceStatus, body: `{"invoiceId":"a","status":"success","amount":1,"ccy":980,"finalAmount":"x","cancelList":[{"status":"success","amount":true,"ccy":980}]}`, want: []string{"finalAmount", "integer", "string"}, fails: true},
		"T2P, a number for ccy":   {call: payment, body: `{"status":"success","ccy":980}`},
		"T2P, a type for status":  {call: payment, body: `{"status":5}`, want: []string{"status", "string", "integer"}, fails: true},
		"T2P, nothing":            {call: payment, body: `{"bank":"x"}`, missing: "status", fails: true},
		"optional ccy":            {call: qr, body: `{"shortQrId":"a"}`},
		"QR's ccy":                {call: qr, body: `{"shortQrId":"a","ccy":"zz"}`, want: []string{"ccy", "integer", "string"}, fails: true},
		"errCode explains":        {call: create, body: `{"invoiceId":"a","errCode":"SECRET"}`, fails: true},
		"errCode alone":           {call: create, body: `{"errCode":"SECRET"}`, fails: true},
		"no page":                 {call: create, body: `{"invoiceId":"a"}`, missing: "pageUrl", fails: true},
		"key without an id":       {call: importKey, body: `{"result":{}}`, missing: "result.keyId", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			warns, reports, err := seen(t, tt.body, tt.call)
			assert.Equal(t, tt.fails, err != nil, "%v", err)
			assert.NotContains(t, warns, "SECRET")
			if tt.missing != "" {
				assert.Contains(t, warns, ", and "+tt.missing+" was missing")
				assert.Empty(t, reports)

				return
			}
			if tt.want == nil {
				assert.NotContains(t, warns, "undocumented API behaviour")
				assert.Empty(t, reports)

				return
			}
			require.Len(t, reports, 1)
			assert.Regexp(t, `"expected":\{("enum":true,)?"path":"`+regexp.QuoteMeta(tt.want[0])+`","type":"`+tt.want[1]+`"\},"got":\{"type":"`+tt.want[2]+`"\}`, reports[0])
		})
	}
}

// A code sent as a number is read, so a report is about the field after it.
func TestUndocumented_LenientFields(t *testing.T) {
	models := undocumented().Models
	codes := `"rrn":5,"approvalCode":5`
	for _, tt := range []struct {
		model      reflect.Type
		body, path string
	}{
		{reflect.TypeFor[InvoiceStatusResponse](), `{"errCode":5,"ccy":"UAH","destination":[]}`, "destination"},
		{reflect.TypeFor[InvoiceStatusResponse](), `{"paymentInfo":{` + codes + `,"tranId":5,"terminal":5,"country":804,"agentFee":"x"}}`, "paymentInfo.agentFee"},
		{reflect.TypeFor[InvoiceStatusResponse](), `{"cancelList":[{"ccy":"980",` + codes + `,"extRef":[]}]}`, "cancelList[].extRef"},
		{reflect.TypeFor[StatementResponse](), `{"list":[{"ccy":"980",` + codes + `,"destination":[]}]}`, "list[].destination"},
		{reflect.TypeFor[StatementResponse](), `{"list":[{"cancelList":[{"ccy":"UAH",` + codes + `,"maskedPan":[]}]}]}`, "list[].cancelList[].maskedPan"},
		{reflect.TypeFor[T2PPaymentStatusResponse](), `{"terminal":5,"ccy":980,"transactionId":5,` + codes + `,"dataTime":[]}`, "dataTime"},
	} {
		m, ok := models.Mismatch([]byte(tt.body), tt.model)
		assert.True(t, ok, tt.path)
		assert.Equal(t, tt.path, m.Path().String())
	}
}

// Of an answer that did not come whole nothing is said, unless all of its
// JSON did.
func TestUndocumented_NotWhole(t *testing.T) {
	bad := `{"invoiceId":"a","status":"success","amount":"x","ccy":980}`
	for name, tt := range map[string]struct {
		body, want string
		length     int // how much the answer promises
	}{
		"empty":             {body: ""},
		"blank":             {body: " \n"},
		"cut":               {body: bad[:len(bad)-3], length: len(bad)},
		"cut after a field": {body: `{"invoiceId":"a"`, length: 99},
		"cut after the end": {body: bad, length: len(bad) + 1, want: "and amount was a string"},
		"over the limit":    {body: `{"invoiceId":"a","reference":"` + strings.Repeat("a", 1<<10) + `"}`},
		"text":              {body: "<html>", want: "and the body is not JSON the SDK can read"},
		"two values":        {body: bad + bad, want: "and the body is not JSON the SDK can read"},
	} {
		t.Run(name, func(t *testing.T) {
			undoc.ResetForTests()
			t.Cleanup(undoc.ResetForTests)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.length > 0 {
					w.Header().Set("Content-Length", strconv.Itoa(tt.length))
				}
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			var log strings.Builder
			c := New("t", monobank.WithBaseURL(srv.URL), monobank.WithLogger(slog.New(slog.NewTextHandler(&log, nil))),
				monobank.WithRetry(1, 0, 0), monobank.WithMaxResponseSize(1<<10))
			require.Error(t, invoiceStatus(t.Context(), c))
			if tt.want == "" {
				assert.NotContains(t, log.String(), "undocumented API behaviour")
			} else {
				assert.Contains(t, log.String(), tt.want)
			}
		})
	}
}

func TestUndocumented_KnownError(t *testing.T) {
	for body, want := range map[string]bool{
		// The spec's form, and what AsAPIError reads besides it.
		`{"errCode":"BAD_REQUEST","errText":"empty 'invoiceId'"}`: true,
		`{"errCode":"NEW_CODE"}`:                                  true,
		`{"errCode":1001}`:                                        true,
		`{"errText":"x"}`:                                         true,
		`{"errText":"x","errCode":[]}`:                            true,
		`{"errText":{},"errCode":"x"}`:                            true,
		`{"ERRCODE":"x"}`:                                         true,
		`{"errorDescription":"x"}`:                                true,
		`{"errCode":"","errText":""}`:                             false,
		`{"errCode":null}`:                                        false,
		`{"errCode":{"code":"x"}}`:                                false,
		`{"message":"x"}`:                                         false,
		`{}`:                                                      false,
		`["errCode"]`:                                             false,
		`"errCode"`:                                               false,
		`null`:                                                    false,
		``:                                                        false,
		`<html>`:                                                  false,
		`{"errCode":"x"`:                                          false,
	} {
		assert.Equal(t, want, undocumented().KnownError([]byte(body)), body)
	}
}

// In these four answers the errCode is data beside the state. It explains why
// such an answer lacks a field or has one that cannot be read, but not a value
// that nobody has described.
func TestUndocumented_ErrCodeAsData(t *testing.T) {
	const amount = `"amount":1,"ccy":980`
	for name, call := range map[string]func(context.Context, *Client) error{
		"InvoiceStatus": invoiceStatus,
		"PaymentDirect": func(ctx context.Context, c *Client) error {
			_, err := c.PaymentDirect(ctx, &PaymentDirectRequest{Amount: 1, CardData: CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"}})

			return err
		},
		"SyncPayment": func(ctx context.Context, c *Client) error {
			_, err := c.SyncPayment(ctx, &SyncPaymentRequest{Amount: 1, Currency: 980, ApplePay: &ApplePayPayload{Exp: "0642"}})

			return err
		},
		"WalletPayment": func(ctx context.Context, c *Client) error {
			_, err := c.WalletPayment(ctx, &WalletPaymentRequest{CardToken: "a", Amount: 1, Currency: 980, InitiationKind: "merchant"})

			return err
		},
	} {
		for _, tt := range []struct {
			fields string
			// alone is what is reported without the errCode, beside is with it.
			alone, beside string
			fails         bool
		}{
			{fields: `"invoiceId":"a","status":"failure",` + amount},
			{fields: `"invoiceId":"a",` + amount, alone: ", and status was missing", fails: true},
			{fields: `"invoiceId":"a","status":" ",` + amount, alone: ", and status was missing", fails: true},
			{fields: `"invoiceId":"a","status":5,` + amount, alone: ", and status was an integer where the SDK expects a string", fails: true},
			{fields: `"invoiceId":"a","status":"newOne",` + amount, alone: "kind=unknown-value", beside: "kind=unknown-value"},
		} {
			for code, want := range map[string]string{"": tt.alone, `,"errCode":"SECRET"`: tt.beside} {
				body := "{" + tt.fields + code + "}"
				warns, _, err := seen(t, body, call)
				assert.Equal(t, tt.fails, err != nil, "%s, %s: %v", name, body, err)
				assert.NotContains(t, warns, "SECRET")
				if want == "" {
					assert.NotContains(t, warns, "undocumented API behaviour", "%s, %s", name, body)
				} else {
					assert.Contains(t, warns, want, "%s, %s", name, body)
				}
				if tt.fails && code != "" {
					assert.Equal(t, 1, strings.Count(err.Error(), "errCode SECRET"), "%s: %v", name, err)
				}
			}
		}
	}
}

// An answer about another object, but with every field as in the docs, shows no
// undocumented behaviour.
func TestUndocumented_absentListBesideACountOfZeroIsNotReported(t *testing.T) {
	warns, reports, err := seen(t, `{"pagination":{"totalItems":0,"itemsPerPage":20,"currentPage":1,"totalPages":0}}`,
		func(ctx context.Context, c *Client) error {
			_, err := c.SubscriptionList(ctx, SubscriptionListOptions{DateFrom: time.Unix(1767225600, 0)})

			return err
		})
	require.NoError(t, err)
	assert.Empty(t, warns)
	assert.Empty(t, reports)
}

func TestUndocumented_anotherIDIsNotReported(t *testing.T) {
	warns, reports, err := seen(t, `{"invoiceId":"b","status":"success","amount":1,"ccy":980}`, invoiceStatus)
	require.ErrorContains(t, err, "invoiceId")
	assert.Empty(t, warns)
	assert.Empty(t, reports)
}
