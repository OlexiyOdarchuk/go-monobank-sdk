package acquiring_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// answering is a client whose every request gets a 200 with body.
func answering(body string) *acquiring.Client {
	return acquiring.New("tok", monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})))
}

// answerCase is a call that returns data. good is its 200 in the spec, and
// needs are the fields without which the answer says nothing useful: for a
// write its id and status, for money its id, status, amount and currency.
type answerCase struct {
	name  string
	good  string
	needs []string
	// write: the error has to say that the operation may have been done.
	write bool
	// empty: the spec says that the only field may be missing, so {} is a valid answer.
	empty bool
	call  func(context.Context, *acquiring.Client) error
}

// anyAnswer has the fields that the calls cannot do without, except result,
// which is a list in one of them. It is for tests of what was sent.
const anyAnswer = `{"id":"i","invoiceId":"i","subscriptionId":"s","shortQrId":"q","merchantId":"m","status":"success",
	"amount":100,"ccy":980,"pageUrl":"https://pay","key":"k","file":"cGRm","list":[],"wallet":[],"payments":[]}`

const (
	invoiceAnswer = `{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":980}`
	statementFrom = 1_700_000_000
)

func answerCases() []answerCase {
	from := time.Unix(statementFrom, 0)
	merchant := acquiring.InitMerchant

	return []answerCase{
		{name: "CreateInvoice", write: true, needs: []string{"invoiceId", "pageUrl"},
			good: `{"invoiceId":"p2_x","pageUrl":"https://pay.mbnk.biz/p2_x"}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 1}))
			}},
		{name: "CancelInvoice", write: true, needs: []string{"status"}, good: `{"status":"processing"}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: "p2_x"}))
			}},
		{name: "CancelInvoicePartial", write: true, needs: []string{"status"}, good: `{"status":"processing"}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{InvoiceID: "p2_x", Amount: 1}))
			}},
		{name: "FinalizeInvoice", write: true, needs: []string{"status"}, good: `{"status":"success"}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.FinalizeInvoice(ctx, &acquiring.FinalizeRequest{InvoiceID: "p2_x", Amount: 1}))
			}},
		{name: "FinalizeInvoicePartial", write: true, needs: []string{"status"}, good: `{"status":"success"}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.FinalizeInvoicePartial(ctx, &acquiring.PartialFinalizeRequest{InvoiceID: "p2_x", Amount: 1}))
			}},
		{name: "PaymentDirect", write: true, needs: []string{"invoiceId", "status"}, good: invoiceAnswer,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{Amount: 1, CardData: docsCard(), InitiationKind: merchant}))
			}},
		{name: "SyncPayment", write: true, needs: []string{"invoiceId", "status"}, good: invoiceAnswer,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.SyncPayment(ctx, &acquiring.SyncPaymentRequest{
					Amount: 1, Currency: currency.UAH, ApplePay: applePay(),
				}))
			}},
		{name: "WalletPayment", write: true, needs: []string{"invoiceId", "status"}, good: invoiceAnswer,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.WalletPayment(ctx, &acquiring.WalletPaymentRequest{
					CardToken: "t", Amount: 1, Currency: currency.UAH, InitiationKind: merchant,
				}))
			}},
		{name: "POSTransactionCancelWithResponse", write: true, needs: []string{"status"}, good: `{"status":"ok"}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.POSTransactionCancelWithResponse(ctx, &acquiring.POSTransactionCancelRequest{RRN: "r", Amount: 1}))
			}},
		{name: "SubscriptionCreate", write: true, needs: []string{"subscriptionId", "pageUrl"},
			good: `{"subscriptionId":"s2_x","pageUrl":"https://pay.mbnk.biz/s2_x"}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.SubscriptionCreate(ctx, &acquiring.SubscriptionCreateRequest{Amount: 1, Interval: "1m"}))
			}},
		{name: "MonoPayKeyImport", write: true, needs: []string{"result"}, good: `{"result":{"keyId":"k"}}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.MonoPayKeyImport(ctx, &acquiring.MonoPayKeyImportRequest{KeyValue: "v"}))
			}},

		{name: "InvoiceStatus", needs: []string{"invoiceId", "status", "amount", "ccy"}, good: invoiceAnswer,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.InvoiceStatus(ctx, "p2_x")) }},
		{name: "SubscriptionStatus", needs: []string{"subscriptionId", "status", "amount", "ccy"},
			good: `{"subscriptionId":"s2_x","status":"active","amount":4200,"ccy":980}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.SubscriptionStatus(ctx, "s2_x")) }},
		{name: "SubscriptionPayments", needs: []string{"payments"}, good: `{"payments":[],"pagination":{"totalPages":1}}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.SubscriptionPayments(ctx, acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: from}))
			}},
		{name: "MerchantDetails", needs: []string{"merchantId"}, good: `{"merchantId":"m"}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.MerchantDetails(ctx)) }},
		{name: "PubKey", needs: []string{"key"}, good: `{"key":"a2V5"}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.PubKey(ctx)) }},
		{name: "QRDetails", needs: []string{"shortQrId"}, good: `{"shortQrId":"OBJE"}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.QRDetails(ctx, "q")) }},
		{name: "SplitReceiverByID", needs: []string{"id", "status"}, good: `{"id":"sr","status":"active"}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.SplitReceiverByID(ctx, "sr")) }},
		{name: "Wallet", needs: []string{"wallet"}, good: `{"wallet":[]}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.Wallet(ctx, "w")) }},
		{name: "Receipt", needs: []string{"file"}, good: `{"file":"cGRm"}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.Receipt(ctx, "p2_x", "")) }},
		// No field is required here, but an answer without any says nothing.
		{name: "T2PPaymentStatus", needs: []string{"status"}, good: `{"status":"pending"}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.T2PPaymentStatus(ctx, "e")) }},
		{name: "POSTransactionCancelStatus", needs: []string{"status"}, good: `{"status":"new"}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.POSTransactionCancelStatus(ctx, "r"))
			}},

		// Only the list of the terminals may be missing, as the spec says.
		{name: "Statement", needs: []string{"list"}, good: `{"list":[]}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.Statement(ctx, from, time.Time{}, ""))
			}},
		{name: "SubscriptionList", needs: []string{"list"}, good: `{"list":[]}`,
			call: func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.SubscriptionList(ctx, acquiring.SubscriptionListOptions{DateFrom: from}))
			}},
		{name: "QRList", needs: []string{"list"}, good: `{"list":[]}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.QRList(ctx)) }},
		{name: "Submerchants", needs: []string{"list"}, good: `{"list":[]}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.Submerchants(ctx)) }},
		{name: "Employees", needs: []string{"list"}, good: `{"list":[]}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.Employees(ctx)) }}, //nolint:staticcheck // deprecated, but still a call that returns data
		{name: "SplitReceivers", needs: []string{"list"}, good: `{"list":[]}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.SplitReceivers(ctx)) }},
		{name: "Terminals", empty: true, good: `{"list":null}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.Terminals(ctx)) }},
		{name: "FiscalChecks", needs: []string{"checks"}, good: `{"checks":[]}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.FiscalChecks(ctx, "p2_x")) }},
		{name: "MonoPayKeyList", needs: []string{"result"}, good: `{"result":[]}`,
			call: func(ctx context.Context, c *acquiring.Client) error { return errOf(c.MonoPayKeyList(ctx)) }},
	}
}

const mayHaveBeenDone = "may have been done"

func TestAnswers_thatSayNothing(t *testing.T) {
	for _, tc := range answerCases() {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, tc.call(t.Context(), answering(tc.good)), "the answer of the spec")

			for name, body := range map[string]string{
				"null": `null`, "an array": `[]`, "a string": `"ok"`, "not JSON": `<html>`,
				"errCode with 200": `{"errCode":"INTERNAL_ERROR","errText":"internal"}`,
				"a second value":   tc.good + tc.good,
				"text after it":    tc.good + `x`,
			} {
				err := tc.call(t.Context(), answering(body))
				require.Error(t, err, name)
				assert.Equal(t, tc.write, strings.Contains(err.Error(), mayHaveBeenDone), "%s: %v", name, err)
				assert.Equal(t, tc.write, monobank.MayHaveBeenDone(err), "%v", err)
				if name == "null" {
					require.ErrorIs(t, err, monobank.ErrEmptyResponse, name)
				}
				if name == "errCode with 200" {
					assert.Contains(t, err.Error(), "INTERNAL_ERROR")
					assert.Equal(t, acquiring.CodeInternalError, acquiring.Code(err))
				}
			}

			err := tc.call(t.Context(), answering(`{}`))
			if tc.empty {
				require.NoError(t, err, "{}")
			} else {
				require.ErrorIs(t, err, monobank.ErrEmptyResponse, "{}")
				assert.Equal(t, tc.write, strings.Contains(err.Error(), mayHaveBeenDone), "{}: %v", err)
				assert.Equal(t, tc.write, monobank.MayHaveBeenDone(err), "%v", err)
			}

			err = tc.call(t.Context(), answering(" "))
			if tc.name == "POSTransactionCancelWithResponse" {
				require.NoError(t, err, "an empty body: the refund has been started")
			} else {
				require.ErrorIs(t, err, monobank.ErrEmptyResponse, "an empty body")
				assert.Equal(t, tc.write, strings.Contains(err.Error(), mayHaveBeenDone))
				assert.Equal(t, tc.write, monobank.MayHaveBeenDone(err), "%v", err)
			}
		})
	}
}

// with returns the JSON object doc with field set to raw, or without the
// field if raw is empty.
func with(t *testing.T, doc, field, raw string) string {
	t.Helper()
	var o map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(doc), &o))
	o = maps.Clone(o)
	delete(o, field)
	if raw != "" {
		o[field] = json.RawMessage(raw)
	}
	b, err := json.Marshal(o)
	require.NoError(t, err)

	return string(b)
}

func TestAnswers_needTheirFields(t *testing.T) {
	for _, tc := range answerCases() {
		for _, field := range tc.needs {
			t.Run(tc.name+"/"+field, func(t *testing.T) {
				bad := map[string]string{"absent": "", "null": `null`, "another type": `{"a":[true]}`}
				list := strings.Contains(tc.good, `"`+field+`":[`)
				switch {
				case field == "amount":
					bad["text"], bad["fraction"] = `"4200"`, `42.5`
				case field == "ccy":
					bad["zero"], bad["negative"], bad["over int32"] = `0`, `-980`, `2147483648`
					bad["unknown text"], bad["empty text"] = `"hryvnia"`, `""`
				case list:
					// A list without rows, as the docs say of the terminals.
					delete(bad, "null")
				default:
					bad["empty"], bad["blank"] = `""`, `" \t"`
				}
				for name, raw := range bad {
					err := tc.call(t.Context(), answering(with(t, tc.good, field, raw)))
					require.Error(t, err, name)
					assert.Equal(t, tc.write, strings.Contains(err.Error(), mayHaveBeenDone), "%s: %v", name, err)
					assert.Equal(t, tc.write, monobank.MayHaveBeenDone(err), "%v", err)
				}
			})
		}
	}
}

func TestMonoPayKeyImport_answerWithoutKeyID(t *testing.T) {
	for _, body := range []string{`{"result":{}}`, `{"result":{"keyId":""}}`, `{"result":{"keyId":null}}`} {
		id, err := answering(body).MonoPayKeyImport(t.Context(), &acquiring.MonoPayKeyImportRequest{KeyValue: "v"})
		require.ErrorIs(t, err, monobank.ErrEmptyResponse, body)
		assert.Contains(t, err.Error(), mayHaveBeenDone)
		assert.Empty(t, id)
	}
}

// Without the id nothing shows which key the call may have added.
func TestMonoPayKeyImport_keyIDOfABrokenAnswer(t *testing.T) {
	in := &acquiring.MonoPayKeyImportRequest{KeyValue: "v"}
	for body, want := range map[string]string{
		`{"result":{"keyId":"k1"}`:                    "k1",
		`{"result":{"keyId":"k1"},"x":`:               "k1",
		`{"result":{"keyId":"k1"`:                     "k1",
		`{ "result" : { "x" : {"y":1}, "keyId":"k1",`: "k1",
		`{"result":{"keyId":"k`:                       "",
		`{"result":{"keyId":`:                         "",
		`{"result":{`:                                 "",
		`{"result":[{"keyId":"k1"`:                    "",
		`{"x":{"keyId":"k1"`:                          "",
		`{"x":{"result":{"keyId":"k1"}`:               "",
		`{"result"`:                                   "",
		``:                                            "",
	} {
		for form, c := range map[string]*acquiring.Client{"broken off": breakingOff(t, body), "not whole": answering(body)} {
			id, err := c.MonoPayKeyImport(t.Context(), in)
			require.ErrorContains(t, err, mayHaveBeenDone, "%s: %s", form, body)
			assert.Equal(t, want, id, "%s: %s", form, body)
			if form == "broken off" {
				require.ErrorIs(t, err, io.ErrUnexpectedEOF, body)
			}
		}
	}
	// The part of an object that came counts only if a field of it is whole.
	for body, came := range map[string]bool{`{"paymentInfo":{"rrn":"1"`: true, `{"paymentInfo":{"rrn":`: false, `{"paymentInfo":{`: false} {
		out, err := breakingOff(t, body).SyncPayment(t.Context(), &acquiring.SyncPaymentRequest{
			Amount: 1, Currency: currency.UAH, CardData: docsSyncCard(),
		})
		require.ErrorContains(t, err, mayHaveBeenDone, body)
		assert.Equal(t, came, out != nil, body)
	}
	id, err := answering(`{"result":{"keyId":"k1"}} text`).MonoPayKeyImport(t.Context(), in)
	require.ErrorContains(t, err, mayHaveBeenDone)
	assert.Equal(t, "k1", id)
}

// Zero for an amount that came as text would be a payment of nothing.
func TestPaymentStates_unreadableStatusOrAmount(t *testing.T) {
	for name, call := range map[string]func(string) ([]any, error){
		"T2PPaymentStatus": func(fields string) ([]any, error) {
			out, err := answering(`{"externalPaymentId":"e"`+fields+`}`).T2PPaymentStatus(t.Context(), "e")
			if out == nil {
				return nil, err
			}

			return []any{string(out.Status), out.Amount.Minor}, err
		},
		"POSTransactionCancelStatus": func(fields string) ([]any, error) {
			out, err := answering(`{"cancelRef":"e"`+fields+`}`).POSTransactionCancelStatus(t.Context(), "e")
			if out == nil {
				return nil, err
			}

			return []any{string(out.Status), out.Amount}, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			for fields, field := range map[string]string{
				`,"status":"success","amount":"3500"`: "amount",
				`,"status":"success","amount":35.5`:   "amount",
				`,"status":"success","AMOUNT":{}`:     "amount",
				`,"status":true,"amount":3500`:        "status",
				`,"status":5`:                         "status",
			} {
				out, err := call(fields)
				require.ErrorContains(t, err, "the answer has a "+field+" that cannot be read", fields)
				assert.Nil(t, out, fields)
				assert.NotContains(t, err.Error(), "35")
			}
			for fields, want := range map[string][]any{
				``:                                {"", int64(0)},
				`,"status":null,"amount":null`:    {"", int64(0)},
				`,"amount":3500`:                  {"", int64(3500)},
				`,"status":"success"`:             {"success", int64(0)},
				`,"status":"success","amount":0`:  {"success", int64(0)},
				`,"status":"new_one","amount":-1`: {"new_one", int64(-1)},
			} {
				out, err := call(fields)
				require.NoError(t, err, fields)
				assert.Equal(t, want, out, fields)
			}
		})
	}
}

// The id of an operation whose answer is incomplete is what the caller
// needs to find out what came of it.
func TestWriteAnswers_errorKeepsTheID(t *testing.T) {
	c := answering(`{"invoiceId":"p2_x","amount":4200,"ccy":980}`)
	pay, err := c.PaymentDirect(t.Context(), &acquiring.PaymentDirectRequest{Amount: 1, CardData: docsCard(), InitiationKind: acquiring.InitMerchant})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "p2_x")
	assert.Contains(t, err.Error(), "status")
	require.NotNil(t, pay)
	assert.Equal(t, "p2_x", pay.InvoiceID)
	assert.Equal(t, uah(4200), pay.Amount)

	inv, err := answering(`{"invoiceId":"p2_x"}`).CreateInvoice(t.Context(), &acquiring.CreateInvoiceRequest{Amount: 1})
	require.Error(t, err)
	require.NotNil(t, inv)
	assert.Equal(t, "p2_x", inv.InvoiceID)

	sub, err := answering(`{"subscriptionId":"s2_x"}`).SubscriptionCreate(t.Context(),
		&acquiring.SubscriptionCreateRequest{Amount: 1, Interval: "1m"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "s2_x")
	require.NotNil(t, sub)

	// These two answers have no id, so it is that of the request.
	_, err = answering(`{}`).CancelInvoice(t.Context(), &acquiring.CancelRequest{InvoiceID: "p2_y"})
	require.ErrorContains(t, err, "p2_y")
	_, err = answering(`null`).FinalizeInvoice(t.Context(), &acquiring.FinalizeRequest{InvoiceID: "p2_y", Amount: 1})
	require.ErrorContains(t, err, "p2_y")

	// An id of another type is not read, but it is shown.
	_, err = answering(`{"invoiceId":42,"status":"success"}`).PaymentDirect(t.Context(),
		&acquiring.PaymentDirectRequest{Amount: 1, CardData: docsCard(), InitiationKind: acquiring.InitMerchant})
	require.ErrorContains(t, err, "42")
}

// The text of an error must stay on one line, whatever the bank sent.
func TestWriteAnswers_errorEscapesTheID(t *testing.T) {
	_, err := answering(`{"invoiceId":"a\nb","errCode":"c\nd"}`).PaymentDirect(t.Context(),
		&acquiring.PaymentDirectRequest{Amount: 1, CardData: docsCard(), InitiationKind: acquiring.InitMerchant})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "\n")
}

// A charge that was made is not reported as failed because of a field the
// caller can do without.
func TestWriteAnswers_otherFieldsMayBeUnreadable(t *testing.T) {
	for _, extra := range []string{
		`"createdDate":""`, `"createdDate":17`, `"modifiedDate":null`, `"modifiedDate":{}`,
		`"amount":"x"`, `"ccy":"x"`, `"failureReason":7`, `"tdsUrl":[]`, `"cancelList":null`, `"paymentInfo":[]`,
	} {
		c := answering(`{"invoiceId":"p2_x","status":"success",` + extra + `}`)
		pay, err := c.WalletPayment(t.Context(), &acquiring.WalletPaymentRequest{
			CardToken: "t", Amount: 1, Currency: currency.UAH, InitiationKind: acquiring.InitMerchant,
		})
		require.NoError(t, err, extra)
		assert.Equal(t, "p2_x", pay.InvoiceID)
		assert.Equal(t, acquiring.StatusSuccess, pay.Status)

		sync, err := c.SyncPayment(t.Context(), &acquiring.SyncPaymentRequest{
			Amount: 1, Currency: currency.UAH, ApplePay: applePay(),
		})
		require.NoError(t, err, extra)
		assert.Equal(t, "p2_x", sync.InvoiceID)
		assert.Equal(t, acquiring.InvoiceSuccess, sync.Status)
	}
	// The spec requires the dates of a cancel, but nobody needs them to act.
	out, err := answering(`{"status":"processing","createdDate":5}`).CancelInvoice(t.Context(),
		&acquiring.CancelRequest{InvoiceID: "p2_x"})
	require.NoError(t, err)
	assert.Equal(t, acquiring.StatusProcessing, out.Status)
}

func TestPOSTransactionCancelWithResponse_emptyBodyIsSuccess(t *testing.T) {
	out, err := answering("").POSTransactionCancelWithResponse(t.Context(),
		&acquiring.POSTransactionCancelRequest{RRN: "r", Amount: 1})
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Empty(t, out.Status)
}

// The spec types these fields as text; the values are those of its examples.
func TestAnswers_numberWhereTextIsExpected(t *testing.T) {
	const op = `{"status":"success","amount":4200,"ccy":"980","approvalCode":662476,"rrn":60189181768,"createdDate":"d","modifiedDate":"d"}`
	body := `{"invoiceId":"p2_x","status":"failure","errCode":59,"amount":4200,"ccy":"980","cancelList":[` + op + `],
		"paymentInfo":{"maskedPan":"4444","approvalCode":662476,"rrn":60189181768,"tranId":13194036,"terminal":1088,"country":804,"fee":7}}`

	check := func(inv *acquiring.InvoiceStatusResponse, err error) {
		t.Helper()
		require.NoError(t, err)
		assert.Equal(t, "59", inv.ErrCode)
		assert.Equal(t, uah(4200), inv.Amount)
		require.NotNil(t, inv.PaymentInfo)
		assert.Equal(t, acquiring.PaymentInfo{
			MaskedPan: "4444", ApprovalCode: "662476", RRN: "60189181768", TranID: "13194036", Terminal: "1088",
			Country: "804", Fee: uah(7), AgentFee: uah(0),
		}, *inv.PaymentInfo)
		require.Len(t, inv.CancelList, 1)
		assert.Equal(t, "662476", inv.CancelList[0].ApprovalCode)
		assert.Equal(t, "60189181768", inv.CancelList[0].RRN)
		assert.Equal(t, uah(4200), inv.CancelList[0].Amount)
	}
	check(answering(body).InvoiceStatus(t.Context(), "p2_x"))
	check(answering(body).SyncPayment(t.Context(), &acquiring.SyncPaymentRequest{
		Amount: 1, Currency: currency.UAH, ApplePay: applePay(),
	}))

	rows, err := answering(`{"list":[{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":"980","approvalCode":1,"rrn":2,
		"cancelList":[{"amount":5,"ccy":"980","approvalCode":3,"rrn":4}]}]}`).
		Statement(t.Context(), time.Unix(statementFrom, 0), time.Time{}, "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, []string{"1", "2"}, []string{rows[0].ApprovalCode, rows[0].RRN})
	assert.Equal(t, uah(4200), rows[0].Amount)
	assert.Equal(t, uah(5), rows[0].CancelList[0].Amount)
	assert.Equal(t, []string{"3", "4"}, []string{rows[0].CancelList[0].ApprovalCode, rows[0].CancelList[0].RRN})

	t2p, err := answering(`{"status":"success","amount":3500,"ccy":980,"terminal":507582,"approvalCode":125261,"rrn":448571901425,
		"transactionId":23417832268,"responseCode":1,"countryCard":804}`).T2PPaymentStatus(t.Context(), "e")
	require.NoError(t, err)
	assert.Equal(t, uah(3500), t2p.Amount)
	assert.Equal(t, []string{"507582", "125261", "448571901425", "23417832268", "1", "804", "980"},
		[]string{t2p.Terminal, t2p.ApprovalCode, t2p.RRN, t2p.TransactionID, t2p.ResponseCode, t2p.CountryCard, t2p.Currency})

	pos, err := answering(`{"status":"ok","tranId":123}`).POSTransactionCancelWithResponse(t.Context(),
		&acquiring.POSTransactionCancelRequest{RRN: "r", Amount: 1})
	require.NoError(t, err)
	assert.Equal(t, "123", pos.TranID)

	posState, err := answering(`{"status":"new","amount":4200,"cancelRef":12,"rrn":34,"originalTranId":56}`).
		POSTransactionCancelStatus(t.Context(), "12")
	require.NoError(t, err)
	assert.Equal(t, []string{"12", "34", "56"}, []string{posState.CancelRef, posState.RRN, posState.OriginalTranID})
	assert.Equal(t, int64(4200), posState.Amount)

	cards, err := answering(`{"wallet":[{"cardToken":"t","maskedPan":"4242","country":804}]}`).Wallet(t.Context(), "w")
	require.NoError(t, err)
	assert.Equal(t, []acquiring.WalletCard{{CardToken: "t", MaskedPan: "4242", Country: "804"}}, cards)
}

func TestAnswers_currencyAsText(t *testing.T) {
	pay, err := answering(`{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":"980"}`).PaymentDirect(t.Context(),
		&acquiring.PaymentDirectRequest{Amount: 1, CardData: docsCard(), InitiationKind: acquiring.InitMerchant})
	require.NoError(t, err)
	assert.Equal(t, uah(4200), pay.Amount)
	assert.Equal(t, currency.UAH, pay.Currency)

	qr, err := answering(`{"shortQrId":"OBJE","invoiceId":"i","amount":4200,"ccy":"980"}`).QRDetails(t.Context(), "q")
	require.NoError(t, err)
	assert.Equal(t, uah(4200), qr.Amount)

	sub, err := answering(`{"subscriptionId":"s","status":"active","amount":4200,"ccy":"980"}`).SubscriptionStatus(t.Context(), "s")
	require.NoError(t, err)
	assert.Equal(t, uah(4200), sub.AmountMoney())

	charges, err := answering(`{"payments":[{"status":"success","amount":4200,"ccy":"980"}]}`).SubscriptionPayments(t.Context(),
		acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0)})
	require.NoError(t, err)
	assert.Equal(t, uah(4200), charges.Payments[0].AmountMoney())
}

// The desk of an unreadable invoiceId is not a free one.
func TestQRDetails_unreadableInvoiceIsAnError(t *testing.T) {
	for _, extra := range []string{`"invoiceId":7`, `"amount":"x"`, `"ccy":"x"`} {
		_, err := answering(`{"shortQrId":"OBJE",`+extra+`}`).QRDetails(t.Context(), "q")
		require.Error(t, err, extra)
	}
	// invoiceId, amount and ccy come only while an amount is set.
	qr, err := answering(`{"shortQrId":"OBJE","invoiceId":null}`).QRDetails(t.Context(), "q")
	require.NoError(t, err)
	assert.Empty(t, qr.InvoiceID)
}

// The state is known even if one entry of the refund history is not. The
// entry is reported, or a refund would be missed.
func TestInvoiceStatus_badRefundEntry(t *testing.T) {
	const good = `{"status":"success","amount":100,"ccy":980,"extRef":"r1"}`
	for name, entry := range map[string]string{
		"null": `null`, "empty": `{}`, "no status": `{"amount":1,"ccy":980}`, "unreadable amount": `{"status":"success","amount":"x","ccy":980}`,
		"unknown currency": `{"status":"success","amount":1,"ccy":"zz"}`, "not an object": `7`,
	} {
		t.Run(name, func(t *testing.T) {
			inv, err := answering(`{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":980,"cancelList":[`+entry+`,`+good+`]}`).
				InvoiceStatus(t.Context(), "p2_x")
			require.ErrorContains(t, err, "cancelList[0]")
			assert.NotContains(t, err.Error(), mayHaveBeenDone)
			require.NotNil(t, inv)
			assert.Equal(t, acquiring.InvoiceSuccess, inv.Status)
			require.Len(t, inv.CancelList, 1)
			assert.Equal(t, "r1", inv.CancelList[0].ExtRef)
		})
	}

	inv, err := answering(`{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":980,"cancelList":{}}`).InvoiceStatus(t.Context(), "p2_x")
	require.ErrorContains(t, err, "cancelList")
	require.NotNil(t, inv)

	// The spec does not require amount and ccy of an entry.
	inv, err = answering(`{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":980,
		"cancelList":[{"status":"processing","createdDate":5}]}`).InvoiceStatus(t.Context(), "p2_x")
	require.NoError(t, err)
	assert.Equal(t, []acquiring.CancelOp{{Status: acquiring.StatusProcessing}}, inv.CancelList)

	inv, err = answering(`{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":980,"cancelList":null}`).InvoiceStatus(t.Context(), "p2_x")
	require.NoError(t, err)
	assert.Empty(t, inv.CancelList)
}

// 0 would say that nothing was captured.
func TestInvoiceStatus_unreadableFinalAmount(t *testing.T) {
	for _, raw := range []string{`"100"`, `{}`, `1.5`} {
		inv, err := answering(`{"invoiceId":"p2_x","status":"success","amount":100,"ccy":980,"finalAmount":`+raw+`}`).
			InvoiceStatus(t.Context(), "p2_x")
		require.ErrorContains(t, err, "finalAmount", raw)
		require.NotNil(t, inv)
		assert.Equal(t, acquiring.InvoiceSuccess, inv.Status)
	}
	inv, err := answering(`{"invoiceId":"p2_x","status":"success","amount":100,"ccy":980,"finalAmount":"1","cancelList":[{}]}`).
		InvoiceStatus(t.Context(), "p2_x")
	require.ErrorContains(t, err, "finalAmount")
	require.ErrorContains(t, err, "cancelList[0]", "both faults are named")
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
	require.NotNil(t, inv)

	for _, extra := range []string{``, `,"finalAmount":null`} {
		inv, err = answering(`{"invoiceId":"p2_x","status":"success","amount":100,"ccy":980`+extra+`}`).InvoiceStatus(t.Context(), "p2_x")
		require.NoError(t, err)
		assert.Zero(t, inv.FinalAmount.Minor)
	}
}

func TestInvoiceStatus_datesMayBeUnreadable(t *testing.T) {
	inv, err := answering(`{"invoiceId":"p2_x","status":"success","amount":0,"ccy":980,"createdDate":5,"modifiedDate":"yesterday"}`).
		InvoiceStatus(t.Context(), "p2_x")
	require.NoError(t, err, "an amount of 0 is an amount, as of a verification")
	assert.Empty(t, inv.CreatedDate)
	assert.Equal(t, "yesterday", inv.ModifiedDate)
}

func TestStatement_badRowKeepsTheOthers(t *testing.T) {
	const good = `{"invoiceId":"ok","status":"success","amount":100,"ccy":980}`
	for name, row := range map[string]string{
		"null": `null`, "empty": `{}`, "not an object": `[]`,
		"no id":              `{"status":"success","amount":1,"ccy":980}`,
		"no status":          `{"invoiceId":"i","amount":1,"ccy":980}`,
		"no amount":          `{"invoiceId":"i","status":"success","ccy":980}`,
		"no currency":        `{"invoiceId":"i","status":"success","amount":1}`,
		"negative currency":  `{"invoiceId":"i","status":"success","amount":1,"ccy":-980}`,
		"unreadable amount":  `{"invoiceId":"i","status":"success","amount":"x","ccy":980}`,
		"refund null":        `{"invoiceId":"i","status":"success","amount":1,"ccy":980,"cancelList":[null]}`,
		"refund no amount":   `{"invoiceId":"i","status":"success","amount":1,"ccy":980,"cancelList":[{"ccy":980}]}`,
		"refund no currency": `{"invoiceId":"i","status":"success","amount":1,"ccy":980,"cancelList":[{"amount":1}]}`,
		"refunds not a list": `{"invoiceId":"i","status":"success","amount":1,"ccy":980,"cancelList":{}}`,
		"profit as text":     `{"invoiceId":"i","status":"success","amount":1,"ccy":980,"profitAmount":"1"}`,
		"agent fee as text":  `{"invoiceId":"i","status":"success","amount":1,"ccy":980,"agentFee":"1"}`,
		"shares not a list":  `{"invoiceId":"i","status":"success","amount":1,"ccy":980,"splitReceiverList":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			rows, err := answering(`{"list":[`+good+`,`+row+`,`+good+`]}`).Statement(t.Context(), time.Unix(statementFrom, 0), time.Time{}, "")
			require.ErrorContains(t, err, "list[1]")
			require.Len(t, rows, 2, "the readable rows come with the error")
			assert.Equal(t, "ok", rows[0].InvoiceID)
			assert.Equal(t, "ok", rows[1].InvoiceID)
			if strings.Contains(row, `"i"`) {
				assert.Contains(t, err.Error(), "list[1] (invoiceId i): ")
			}
			lost, ok := errors.AsType[*monobank.RowError](err)
			require.True(t, ok)
			assert.Equal(t, 1, lost.Index, "the row of the statement, not one of its refunds")
		})
	}

	_, err := answering(`{"list":{}}`).Statement(t.Context(), time.Unix(statementFrom, 0), time.Time{}, "")
	require.Error(t, err)

	// Dates and the other fields are not needed.
	rows, err := answering(`{"list":[{"invoiceId":"i","status":"success","amount":1,"ccy":980,"date":5,"maskedPan":7,
		"cancelList":[{"amount":1,"ccy":980,"date":{}}]}]}`).Statement(t.Context(), time.Unix(statementFrom, 0), time.Time{}, "")
	require.NoError(t, err)
	assert.Equal(t, []acquiring.StatementRefund{{Amount: uah(1), Currency: currency.UAH}}, rows[0].CancelList)
}

// A long list of bad rows must not make an error of any length.
func TestStatement_manyBadRows(t *testing.T) {
	_, err := answering(`{"list":[`+strings.Repeat(`{},`, 5000)+`{}]}`).Statement(t.Context(), time.Unix(statementFrom, 0), time.Time{}, "")
	require.ErrorContains(t, err, "; and 4998 more")
	assert.Less(t, len(err.Error()), 500)
}

func TestSubscriptionPayments_badRowKeepsTheOthers(t *testing.T) {
	opts := acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0)}
	for _, row := range []string{
		`{}`, `null`, `{"amount":1,"ccy":980}`, `{"status":"success","ccy":980}`, `{"status":"success","amount":1}`,
	} {
		out, err := answering(`{"payments":[`+row+`,{"status":"success","amount":2,"ccy":980,"chargedAt":5}],"pagination":{"totalPages":3}}`).
			SubscriptionPayments(t.Context(), opts)
		require.ErrorContains(t, err, "payments[0]", row)
		require.NotNil(t, out)
		assert.Equal(t, []acquiring.SubscriptionPayment{{Amount: 2, Currency: currency.UAH, Status: "success"}}, out.Payments)
		assert.Equal(t, 3, out.Pagination.TotalPages)
	}
}

func TestSubscriptionList_badRowKeepsTheOthers(t *testing.T) {
	opts := acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}
	for _, row := range []string{
		`{}`, `null`, `{"amount":1,"status":"active"}`, `{"subscriptionId":"s","status":"active"}`, `{"subscriptionId":"s","amount":1}`,
	} {
		out, err := answering(`{"list":[{"subscriptionId":"ok","status":"active","amount":2},`+row+`]}`).SubscriptionList(t.Context(), opts)
		require.ErrorContains(t, err, "list[1]", row)
		require.NotNil(t, out)
		require.Len(t, out.List, 1, "ccy is not a field of these rows")
		assert.Equal(t, "ok", out.List[0].SubscriptionID)
	}
}

// pages answers the n-th request with the n-th body.
func pages(t *testing.T, bodies ...string) *acquiring.Client {
	t.Helper()
	cli, _ := countedPages(t, bodies...)

	return cli
}

// countedPages is pages with the number of requests so far.
func countedPages(t *testing.T, bodies ...string) (*acquiring.Client, *int) {
	t.Helper()
	n := 0
	cli := acquiring.New("tok", monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
		if n >= len(bodies) {
			return nil, errors.New("one request too many")
		}
		n++

		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(bodies[n-1]))}, nil
	})))

	return cli, &n
}

// TMR says to slow down, whatever stands beside it, so the poll goes on.
func TestPollInvoice_tooManyRequestsWithoutAnInvoice(t *testing.T) {
	for _, body := range []string{
		`{"errCode":"TMR"}`,
		`{"errCode":"TMR","message":"m"}`,
		`{"errCode":"TMR","status":"failure"}`,
		`{"errCode":"TMR","failureReason":"r"}`,
		`{"errCode":"TMR","status":"processing","cancelList":[5]}`,
	} {
		synctest.Test(t, func(t *testing.T) {
			cli, sent := countedPages(t, body, body, `{"invoiceId":"a","status":"success","amount":1,"ccy":980}`)
			out, err := cli.PollInvoice(t.Context(), "a", acquiring.PollOptions{})
			require.NoError(t, err, body)
			assert.Equal(t, acquiring.InvoiceSuccess, out.Status, body)
			assert.Equal(t, 3, *sent, body)
		})
	}
}

func TestSubscriptionPaymentsAll_badRowKeepsTheOthers(t *testing.T) {
	const row = `{"status":"success","amount":2,"ccy":980}`
	cli := pages(t,
		`{"payments":[{}],"pagination":{"totalPages":2}}`,
		`{"payments":[`+row+`],"pagination":{"totalPages":2}}`)
	var rows, errs int
	for p, err := range cli.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{
		SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0),
	}) {
		if err != nil {
			require.ErrorContains(t, err, "payments[0]")
			errs++

			continue
		}
		assert.Equal(t, int64(2), p.Amount)
		rows++
	}
	assert.Equal(t, 1, errs)
	assert.Equal(t, 1, rows, "the next page is read if the caller goes on")
}

func TestSubscriptionListAll_badRowKeepsTheOthers(t *testing.T) {
	cli := pages(t,
		`{"list":[{}],"pagination":{"totalPages":2}}`,
		`{"list":[{"subscriptionId":"ok","status":"active","amount":2}],"pagination":{"totalPages":2}}`)
	var ids []string
	var errs int
	for s, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}) {
		if err != nil {
			errs++

			continue
		}
		ids = append(ids, s.SubscriptionID)
	}
	assert.Equal(t, 1, errs)
	assert.Equal(t, []string{"ok"}, ids)
}

// Without the number of pages nobody knows whether these are all the rows.
func TestSubscriptionsAll_noPageCount(t *testing.T) {
	from := time.Unix(statementFrom, 0)
	for _, pagination := range []string{`{}`, `null`, `{"totalPages":0}`, `{"totalPages":-1}`, `{"totalPages":"x"}`} {
		rows, errs := 0, 0
		for _, err := range pages(t, `{"payments":[{"status":"success","amount":2,"ccy":980}],"pagination":`+pagination+`}`).
			SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: from}) {
			if err != nil {
				require.ErrorContains(t, err, "totalPages")
				errs++
			} else {
				rows++
			}
		}
		assert.Equal(t, [2]int{1, 1}, [2]int{rows, errs}, pagination)

		rows, errs = 0, 0
		for _, err := range pages(t, `{"list":[{"subscriptionId":"s","status":"active","amount":2}],"pagination":`+pagination+`}`).
			SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: from}) {
			if err != nil {
				require.ErrorContains(t, err, "totalPages")
				errs++
			} else {
				rows++
			}
		}
		assert.Equal(t, [2]int{1, 1}, [2]int{rows, errs}, pagination)
	}
	// No rows and no count: nothing is missing.
	for _, err := range pages(t, `{"payments":[]}`).
		SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: from}) {
		require.NoError(t, err)
	}
}

// How many pages there are is what totalPages says, not an empty one.
func TestSubscriptionsAll_emptyPageBeforeTheLast(t *testing.T) {
	const (
		row   = `{"subscriptionId":"s","status":"success","amount":2,"ccy":980}`
		other = `{"subscriptionId":"t","status":"success","amount":2,"ccy":980}`
		// A charge has no id.
		otherCharge = `{"status":"success","amount":2,"ccy":980}`
	)
	from := time.Unix(statementFrom, 0)
	page := func(rows, pagination string) string {
		return `{"payments":[` + strings.ReplaceAll(rows, other, otherCharge) + `],"list":[` + rows + `],"pagination":` + pagination + `}`
	}
	for name, tc := range map[string]struct {
		bodies []string
		rows   int
	}{
		"in the middle":     {[]string{page(row, `{"totalPages":3}`), page("", `{"totalPages":3}`), page(other, `{"totalPages":3}`)}, 2},
		"the first":         {[]string{page("", `{"totalPages":2}`), page(row, `{"totalPages":2}`)}, 1},
		"the last":          {[]string{page(row, `{"totalPages":2}`), page("", `{"totalPages":2}`)}, 1},
		"all of them":       {[]string{page("", `{"totalPages":2}`), page("", `{"totalPages":2}`)}, 0},
		"without the count": {[]string{page(row, `{"totalPages":3}`), page("", `{}`), page(other, `{"totalPages":3}`)}, 2},
		"the count shrinks": {[]string{page(row, `{"totalPages":3}`), page("", `{"totalPages":2}`)}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			// One request too many fails the walk; one too few loses a row or a page.
			cli, asked := countedPages(t, tc.bodies...)
			rows := 0
			for _, err := range cli.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: from}) {
				require.NoError(t, err)
				rows++
			}
			assert.Equal(t, tc.rows, rows)
			assert.Equal(t, len(tc.bodies), *asked)

			cli, asked = countedPages(t, tc.bodies...)
			rows = 0
			for _, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: from}) {
				require.NoError(t, err)
				rows++
			}
			assert.Equal(t, tc.rows, rows)
			assert.Equal(t, len(tc.bodies), *asked)
		})
	}
}

// A count of pages that is wrong must not keep the walk going.
func TestSubscriptionsAll_emptyPagesInARow(t *testing.T) {
	const (
		row   = `{"subscriptionId":"s","status":"success","amount":2,"ccy":980}`
		empty = `{"payments":[],"list":[],"pagination":{"totalPages":100}}`
		full  = `{"payments":[` + row + `],"list":[` + row + `],"pagination":{"totalPages":100}}`
		last  = `{"payments":[],"list":[],"pagination":{"totalPages":3}}`
	)
	from := time.Unix(statementFrom, 0)
	for name, tc := range map[string]struct {
		bodies []string
		want   [2]int // rows and errors
	}{
		"three":                     {[]string{full, empty, empty, empty}, [2]int{1, 1}},
		"a page with a row between": {[]string{empty, empty, full, empty, empty, empty}, [2]int{1, 1}},
		"the third is the last":     {[]string{last, last, last}, [2]int{0, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			var got [2]int
			count := func(err error) {
				if err == nil {
					got[0]++

					return
				}
				require.ErrorContains(t, err, "empty pages")
				require.ErrorIs(t, err, monobank.ErrEmptyResponse)
				got[1]++
			}
			cli, asked := countedPages(t, tc.bodies...)
			for _, err := range cli.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: from}) {
				count(err)
			}
			assert.Equal(t, tc.want, got)
			assert.Equal(t, len(tc.bodies), *asked)

			got = [2]int{}
			cli, asked = countedPages(t, tc.bodies...)
			for _, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: from}) {
				count(err)
			}
			assert.Equal(t, tc.want, got)
			assert.Equal(t, len(tc.bodies), *asked)
		})
	}
}

// A page of rows that cannot be read is not an empty one.
func TestSubscriptionsAll_badPagesInARow(t *testing.T) {
	bodies := make([]string, 5)
	for i := range bodies {
		bodies[i] = fmt.Sprintf(`{"list":[{"amount":%d}],"pagination":{"totalPages":5}}`, i)
	}
	cli, asked := countedPages(t, bodies...)
	errs := 0
	for _, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}) {
		require.ErrorContains(t, err, "list[0]")
		errs++
	}
	assert.Equal(t, 5, errs)
	assert.Equal(t, 5, *asked)
}

func TestWallet_badRowKeepsTheOthers(t *testing.T) {
	const good = `{"cardToken":"tok-good","maskedPan":"424242******4242"}`
	for _, row := range []string{
		`null`, `{}`, `7`, `{"maskedPan":"424242******4242"}`, `{"cardToken":"","maskedPan":"424242******4242"}`,
		`{"cardToken":7,"maskedPan":"424242******4242"}`, `{"cardToken":"tok-bad"}`,
	} {
		cards, err := answering(`{"wallet":[`+row+`,`+good+`]}`).Wallet(t.Context(), "w")
		require.ErrorContains(t, err, "wallet[0]", row)
		assert.NotContains(t, err.Error(), "tok-bad", "a card token is a secret")
		assert.Equal(t, []acquiring.WalletCard{{CardToken: "tok-good", MaskedPan: "424242******4242"}}, cards)
	}
	_, err := answering(`{"wallet":[null,{}]}`).Wallet(t.Context(), "w")
	require.ErrorContains(t, err, "wallet[1]")
}

// The spec does not require the file. With an e-mail the letter is what
// was asked for.
func TestReceipt_answerWithoutFile(t *testing.T) {
	out, err := answering(`{}`).Receipt(t.Context(), "p2_x", "me@mail.com")
	require.NoError(t, err)
	assert.Empty(t, out.File)

	for _, body := range []string{`null`, ``, `<html>`, `{"errCode":"X"}`} {
		_, err = answering(body).Receipt(t.Context(), "p2_x", "me@mail.com")
		require.ErrorContains(t, err, "letter may have been sent", body)
		assert.True(t, monobank.MayHaveBeenDone(err))
		assert.NotContains(t, err.Error(), "me@mail.com")
	}
}

func TestStatement_metadataKeepsItsStrings(t *testing.T) {
	rows, err := answering(`{"list":[{"invoiceId":"i","status":"success","amount":1,"ccy":980,
		"metadata":{"orderId":"42","n":1,"o":{},"z":null,"e":""}}]}`).Statement(t.Context(), time.Unix(statementFrom, 0), time.Time{}, "")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"orderId": "42", "e": ""}, rows[0].Metadata)
}

// The exported types keep their own rules: a caller, or the webhook
// handler, that decodes one is not told that a field is missing, and an
// unreadable amount is still an error.
func TestExportedTypes_decodeAsBefore(t *testing.T) {
	var inv acquiring.InvoiceStatusResponse
	require.NoError(t, json.Unmarshal([]byte(`{}`), &inv))
	assert.Equal(t, acquiring.InvoiceStatusResponse{}, inv)
	require.Error(t, json.Unmarshal([]byte(`{"amount":"x"}`), &inv))
	require.Error(t, json.Unmarshal([]byte(`{"ccy":"x"}`), &inv))
	require.NoError(t, json.Unmarshal([]byte(`{"amount":5,"ccy":"980"}`), &inv))
	assert.Equal(t, money.New(5, currency.UAH), inv.Amount)
}

// encoding/json takes a field name in any letter case, and so do the checks.
func TestAnswers_fieldNamesInAnyCase(t *testing.T) {
	inv, err := answering(`{"InvoiceID":"i","Status":"success","AMOUNT":100,"Ccy":980,
		"CancelList":[{"status":"success","amount":5,"ccy":980}]}`).InvoiceStatus(t.Context(), "i")
	require.NoError(t, err)
	assert.Equal(t, acquiring.InvoiceSuccess, inv.Status)
	assert.Equal(t, money.New(100, currency.UAH), inv.Amount)
	assert.Len(t, inv.CancelList, 1)

	_, err = answering(`{"Payments":null,"pagination":{}}`).
		SubscriptionPayments(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: time.Unix(1, 0)})
	require.NoError(t, err)
}

// The exported type, which a webhook is decoded into, stays strict about
// paymentInfo; the call leaves out what it cannot read.
func TestInvoiceStatusResponse_unreadablePaymentInfo(t *testing.T) {
	for _, info := range []string{`{"maskedPan":1}`, `"x"`, `[]`} {
		body := `{"invoiceId":"i","status":"success","amount":1,"ccy":980,"paymentInfo":` + info + `}`
		require.Error(t, json.Unmarshal([]byte(body), new(acquiring.InvoiceStatusResponse)), info)

		inv, err := answering(body).InvoiceStatus(t.Context(), "i")
		require.NoError(t, err, info)
		assert.Nil(t, inv.PaymentInfo)
	}
}

// The error of a refusal names the operation, as any other of a write does.
func TestRefusalIn200_namesTheOperation(t *testing.T) {
	cli := answering(`{"errCode":"X"}`)
	_, err := cli.CancelInvoicePartial(t.Context(), &acquiring.PartialCancelRequest{InvoiceID: "inv-7", ExtRef: "r", Amount: 1})
	require.ErrorContains(t, err, "the operation (inv-7) may have been done")
	_, err = cli.POSTransactionCancelWithResponse(t.Context(), &acquiring.POSTransactionCancelRequest{RRN: "rrn-7", Amount: 1})
	require.ErrorContains(t, err, "the operation (rrn-7) may have been done")
}

// A page with an errCode is an error, with rows and without.
func TestLists_errCode(t *testing.T) {
	const (
		row  = `{"subscriptionId":"s","status":"active","amount":100,"ccy":980}`
		page = `"pagination":{"totalPages":0}`
	)
	subscriptions := func(body string) error {
		_, err := answering(body).SubscriptionList(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(1767225600, 0)})

		return err
	}
	payments := func(body string) error {
		_, err := answering(body).SubscriptionPayments(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: time.Unix(1767225600, 0)})

		return err
	}
	terminals := func(body string) error {
		_, err := answering(body).Terminals(t.Context())

		return err
	}
	for name, err := range map[string]error{
		"no rows":           subscriptions(`{"errCode":"X","list":[],` + page + `}`),
		"null":              subscriptions(`{"errCode":"X","list":null,` + page + `}`),
		"rows":              subscriptions(`{"errCode":"X","list":[` + row + `]}`),
		"rows of terminals": terminals(`{"errCode":"X","list":[{"code":"c"}]}`),
		"no payments":       payments(`{"errCode":"X","payments":[],` + page + `}`),
	} {
		require.Equal(t, acquiring.ErrCode("X"), acquiring.Code(err), name)
	}
	require.NoError(t, subscriptions(`{"errCode":"","list":[],`+page+`}`))
	require.NoError(t, terminals(`{"list":[{"code":"c"}]}`))
	require.NoError(t, payments(`{"errCode":null,"payments":[],`+page+`}`))
}

// A needed field that cannot be read does not hide the code either.
func TestUnreadableField_namesTheErrCode(t *testing.T) {
	for _, body := range []string{
		`{"errCode":"Q7","invoiceId":400,"status":"created","amount":1,"ccy":980}`,
		`{"errCode":"Q7","invoiceId":"400","status":400,"amount":1,"ccy":980}`,
		`{"errCode":"Q7","invoiceId":"400","status":"created","amount":1,"ccy":0}`,
	} {
		_, err := answering(body).InvoiceStatus(t.Context(), "400")
		require.ErrorContains(t, err, ", but errCode Q7", body)
	}
}

// The code of a failed payment is data of these answers.
func TestPaymentAnswers_errCode(t *testing.T) {
	const body = `{"invoiceId":"i","status":"failure","failureReason":"no money","errCode":59,"amount":100,"ccy":980}`
	cli := answering(body)
	direct, err := cli.PaymentDirect(t.Context(), &acquiring.PaymentDirectRequest{
		Amount: 100, CardData: acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"},
	})
	require.NoError(t, err)
	wallet, err := cli.WalletPayment(t.Context(), &acquiring.WalletPaymentRequest{
		Amount: 100, Currency: currency.UAH, CardToken: "t", InitiationKind: acquiring.InitMerchant,
	})
	require.NoError(t, err)
	sync, err := cli.SyncPayment(t.Context(), &acquiring.SyncPaymentRequest{
		Amount: 100, Currency: currency.UAH, ApplePay: applePay(),
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"59", "59", "59"}, []string{direct.ErrCode, wallet.ErrCode, sync.ErrCode})

	out, err := json.Marshal(acquiring.PaymentDirectResponse{})
	require.NoError(t, err)
	assert.NotContains(t, string(out), "errCode")
}

// The status of a refund is not lost beside an errCode; without a status and a
// tranId there is no result.
func TestPOSTransactionCancel_besideAnErrCode(t *testing.T) {
	for body, want := range map[string]*acquiring.POSTransactionCancelResponse{
		`{"errCode":"Q7","status":"processing"}`: {Status: "processing"},
		`{"errCode":"Q7","tranId":"T"}`:          {TranID: "T"},
		`{"errCode":"Q7","status":" "}`:          nil,
		`{"errCode":"Q7"}`:                       nil,
	} {
		out, err := answering(body).POSTransactionCancelWithResponse(t.Context(), &acquiring.POSTransactionCancelRequest{RRN: "r", Amount: 100})
		assert.Equal(t, acquiring.ErrCode("Q7"), acquiring.Code(err), body)
		assert.Equal(t, want, out, body)
	}
}

// The ID by which the merchant finds the payment is in the error, escaped; a
// card has none that may be.
func TestLostRows_nameTheID(t *testing.T) {
	from := time.Unix(statementFrom, 0)
	statement := func(c *acquiring.Client) error { _, err := c.Statement(t.Context(), from, time.Time{}, ""); return err }
	const list, refund = "acquiring: rows that cannot be used: list[0]", `{"invoiceId":"i","status":"success","amount":1,"ccy":980,"cancelList":[`
	for name, tc := range map[string]struct {
		body, want string
		call       func(*acquiring.Client) error
	}{
		"invoice": {`{"list":[{"invoiceId":"i\nx"}]}`, list + ` (invoiceId i\nx): the answer has no status`, statement},
		"no id":   {`{"list":[{"invoiceId":["MARK"]}]}`, list + `: `, statement},
		"rrn":     {`{"list":[` + refund + `{"rrn":"r1","ccy":980}]}]}`, list + ` (invoiceId i): cancelList[0] (rrn r1): the answer has no amount`, statement},
		"extRef":  {refund + `{"extRef":"e1"}]}`, `cancelList[0] (extRef e1): the answer has no status`, func(c *acquiring.Client) error { _, err := c.InvoiceStatus(t.Context(), "i"); return err }},
		"card":    {`{"wallet":[{"cardToken":"MARK"}]}`, `wallet[0]: the answer has no maskedPan`, func(c *acquiring.Client) error { _, err := c.Wallet(t.Context(), ""); return err }},
		"subscription": {`{"list":[{"subscriptionId":"s1"}]}`, list + ` (subscriptionId s1): the answer has no status`, func(c *acquiring.Client) error {
			_, err := c.SubscriptionList(t.Context(), acquiring.SubscriptionListOptions{DateFrom: from})
			return err
		}},
		"charge": {`{"payments":[{"subscriptionId":"s1"}]}`, `payments[0] (subscriptionId s1): the answer has no status`, func(c *acquiring.Client) error {
			_, err := c.SubscriptionPayments(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s1", DateFrom: from})
			return err
		}},
	} {
		err := tc.call(answering(tc.body))
		require.ErrorContains(t, err, tc.want, name)
		assert.NotContains(t, err.Error(), "MARK", name)
	}
}

// What came beside the code of a refusal is not lost, and a poll ends with it,
// as before the answer without an invoiceId was a refusal (#711).
func TestInvoiceStatus_stateBesideARefusal(t *testing.T) {
	for body, want := range map[string]*acquiring.InvoiceStatusResponse{
		`{"errCode":"Q7"}`: nil,
		`{"errCode":"Q7","message":"m","errText":"t","traceId":"t"}`:  nil,
		`{"errCode":"Q6","errCode":"Q7"}`:                             nil,
		`{"errCode":"Q7","failureReason":"r"}`:                        {FailureReason: "r", ErrCode: "Q7"},
		`{"errCode":"Q7","status":"failure","failureReason":"r"}`:     {Status: acquiring.InvoiceFailure, FailureReason: "r", ErrCode: "Q7"},
		`{"errCode":"Q7","status":"processing","amount":1,"ccy":980}`: {Status: acquiring.InvoiceProcessing, Amount: money.New(1, 980), FinalAmount: money.New(0, 980), Currency: 980, ErrCode: "Q7"},
	} {
		got, err := answering(body).InvoiceStatus(t.Context(), "a")
		assert.Equal(t, acquiring.ErrCode("Q7"), acquiring.Code(err), body)
		assert.Equal(t, want, got, body)
		if want != nil && want.Status == "" {
			want = nil // a poll gives a state only with a status
		}
		polled, err := answering(body).PollInvoice(t.Context(), "a", acquiring.PollOptions{})
		assert.Equal(t, acquiring.ErrCode("Q7"), acquiring.Code(err), body)
		assert.Equal(t, want, polled, body)
	}
	pay, err := answering(`{"errCode":"Q7","failureReason":"r"}`).PaymentDirect(t.Context(),
		&acquiring.PaymentDirectRequest{Amount: 1, CardData: docsCard(), InitiationKind: acquiring.InitMerchant})
	assert.Equal(t, acquiring.ErrCode("Q7"), acquiring.Code(err))
	require.NotNil(t, pay)
	assert.Equal(t, "r", pay.FailureReason)
	pay, err = answering(`{"errCode":"Q7","message":"m"}`).PaymentDirect(t.Context(),
		&acquiring.PaymentDirectRequest{Amount: 1, CardData: docsCard(), InitiationKind: acquiring.InitMerchant})
	assert.Equal(t, acquiring.ErrCode("Q7"), acquiring.Code(err))
	assert.Nil(t, pay)
	// An error of another field comes alone, whatever the invoice.
	got, err := answering(`{"errorDescription":"no","invoiceId":"a","status":"failure","amount":1,"ccy":980}`).InvoiceStatus(t.Context(), "a")
	require.Error(t, err)
	assert.Nil(t, got)
}
