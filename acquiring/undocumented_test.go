package acquiring

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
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
		"ccy as text":            {call: statement, body: row(`"amount":1,"ccy":"980"`)},
		"ccy is no currency":     {call: statement, body: row(`"amount":1,"ccy":"zzz"`), want: []string{"list[].ccy", "integer", "string"}, fails: true},
		"ccy is a boolean":       {call: statement, body: row(`"amount":1,"ccy":true`), want: []string{"list[].ccy", "integer", "boolean"}, fails: true},
		"ccy with a fraction":    {call: statement, body: row(`"amount":1,"ccy":98.5`), want: []string{"list[].ccy", "integer", "number"}, fails: true},
		"ccy out of range":       {call: statement, body: row(`"amount":1,"ccy":3000000000`), want: []string{"list[].ccy", "integer", "integer"}, fails: true},
		"ccy below zero":         {call: statement, body: row(`"amount":1,"ccy":-980`), want: []string{"list[].ccy", "integer", "integer"}, fails: true},
		"no ccy":                 {call: statement, body: row(`"amount":1`), missing: "list[].ccy", fails: true},
		"ccy is null":            {call: statement, body: row(`"amount":1,"ccy":null`), missing: "list[].ccy", fails: true},
		"ccy is blank":           {call: statement, body: row(`"amount":1,"ccy":" "`), missing: "list[].ccy", fails: true},
		"ccy is 0":               {call: statement, body: row(`"amount":1,"ccy":0`), missing: "list[].ccy", fails: true},
		"another field, ccy":     {call: statement, body: row(`"amount":"x","ccy":"UAH"`), want: []string{"list[].amount", "integer", "string"}, fails: true},
		"not the first that is":  {call: statement, body: row(`"maskedPan":5,"amount":"x","ccy":980`), want: []string{"list[].amount", "integer", "string"}, fails: true},
		"a refund's ccy":         {call: statement, body: row(`"amount":1,"ccy":980,"cancelList":[{"amount":1,"ccy":980},{"amount":1,"ccy":"zz"}]`), want: []string{"list[].cancelList[].ccy", "integer", "string"}, fails: true},
		"a refund without ccy":   {call: statement, body: row(`"amount":1,"ccy":980,"cancelList":[{"amount":1}]`), missing: "list[].cancelList[].ccy", fails: true},
		"a receiver's amount":    {call: statement, body: row(`"amount":1,"ccy":980,"splitReceiverList":[{"amount":"x"}]`), want: []string{"list[].splitReceiverList[].amount", "integer", "string"}, fails: true},
		"a row is null":          {call: statement, body: `{"list":[null]}`, want: []string{"list[]", "object", "null"}, fails: true},
		"a row is no object":     {call: statement, body: `{"list":[5]}`, want: []string{"list[]", "object", "integer"}, fails: true},
		"no list":                {call: statement, body: `{"list":5}`, want: []string{"list", "array", "integer"}, fails: true},
		"left empty":             {call: statement, body: row(`"maskedPan":5,"amount":1,"ccy":980`)},
		"a number for a code":    {call: statement, body: row(`"rrn":5,"amount":1,"ccy":980`)},
		"invoice's ccy":          {call: invoiceStatus, body: `{"invoiceId":"a","status":"success","amount":1,"ccy":"zz"}`, want: []string{"ccy", "integer", "string"}, fails: true},
		"finalAmount":            {call: invoiceStatus, body: `{"invoiceId":"a","status":"success","amount":1,"ccy":980,"finalAmount":"x"}`, want: []string{"finalAmount", "integer", "string"}, fails: true},
		"T2P, a number for ccy":  {call: payment, body: `{"status":"success","ccy":980}`},
		"T2P, a type for status": {call: payment, body: `{"status":5}`, want: []string{"status", "string", "integer"}, fails: true},
		"T2P, nothing":           {call: payment, body: `{"bank":"x"}`, missing: "status", fails: true},
		"optional ccy":           {call: qr, body: `{"shortQrId":"a"}`},
		"QR's ccy":               {call: qr, body: `{"shortQrId":"a","ccy":"zz"}`, want: []string{"ccy", "integer", "string"}, fails: true},
		"errCode explains":       {call: create, body: `{"invoiceId":"a","errCode":"SECRET"}`, fails: true},
		"errCode alone":          {call: create, body: `{"errCode":"SECRET"}`, fails: true},
		"no page":                {call: create, body: `{"invoiceId":"a"}`, missing: "pageUrl", fails: true},
		"key without an id":      {call: importKey, body: `{"result":{}}`, missing: "result.keyId", fails: true},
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

// A code sent as a number is read, so it is not what the webhook's report
// is about.
func TestUndocumented_LenientFields(t *testing.T) {
	models := undocumented().Models
	for path, body := range map[string]string{
		"amount":              `{"errCode":5,"ccy":"UAH","amount":"x"}`,
		"paymentInfo.fee":     `{"paymentInfo":{"rrn":5,"approvalCode":5,"tranId":5,"terminal":5,"country":804,"fee":"x"}}`,
		"cancelList[].extRef": `{"cancelList":[{"ccy":"980","rrn":5,"approvalCode":5,"extRef":5}]}`,
	} {
		m, ok := models.Mismatch([]byte(body), reflect.TypeFor[InvoiceStatusResponse]())
		assert.True(t, ok, path)
		assert.Equal(t, path, m.Path().String())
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
