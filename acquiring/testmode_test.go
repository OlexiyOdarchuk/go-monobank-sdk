package acquiring_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

const (
	testModeToken    = "uTestModeToken0123456789"
	testModeReceiver = "receiverMustNotLeak"
	testModeInvoice  = "invoiceMustNotLeak"
	testModeEmail    = "buyer-must-not-leak@example.com"
)

// recorder is a fake bank that answers {} and keeps every request as it
// arrived.
type recorder struct {
	srv *httptest.Server

	mu       sync.Mutex
	requests []string
}

func newRecorder(t *testing.T) *recorder {
	t.Helper()
	rec := &recorder{}
	rec.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dump, err := httputil.DumpRequest(r, true)
		assert.NoError(t, err)
		rec.mu.Lock()
		rec.requests = append(rec.requests, string(dump))
		rec.mu.Unlock()
		_, _ = w.Write([]byte(strings.NewReplacer(
			`"id":"i"`, `"id":"`+testModeReceiver+`"`, `"invoiceId":"i"`, `"invoiceId":"`+testModeInvoice+`"`,
		).Replace(anyAnswer)))
	}))
	t.Cleanup(rec.srv.Close)

	return rec
}

func (r *recorder) client(opts ...monobank.Option) *acquiring.Client {
	return acquiring.New(testModeToken, append([]monobank.Option{monobank.WithBaseURL(r.srv.URL)}, opts...)...)
}

// take returns the requests received since the previous call.
func (r *recorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.requests
	r.requests = nil

	return out
}

func basketOf(receivers ...string) *acquiring.MerchantPaymInfo {
	info := &acquiring.MerchantPaymInfo{}
	for _, id := range receivers {
		info.BasketOrder = append(info.BasketOrder, acquiring.BasketItem{
			Name: "item", Qty: 1, Sum: 100, Code: "sku", SplitReceiverID: id,
		})
	}

	return info
}

// errOf drops the value of a call, leaving its error.
func errOf[T any](_ T, err error) error { return err }

type acquiringCall struct {
	// name is the client's method, optionally followed by "/" and the case.
	name string
	call func(context.Context, *acquiring.Client) error
}

// splitCalls are the calls a test client refuses unless it has
// WithSplitOnTestToken.
func splitCalls() []acquiringCall {
	calls := make([]acquiringCall, 0, 10)
	calls = append(calls, []acquiringCall{
		{"SplitReceivers", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SplitReceivers(ctx))
		}},
		{"SplitReceiverByID", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SplitReceiverByID(ctx, testModeReceiver))
		}},
	}...)
	// One split line is enough, wherever it stands in the basket.
	for _, b := range []struct {
		name      string
		receivers []string
	}{
		{"only line", []string{testModeReceiver}},
		{"last line", []string{"", "", testModeReceiver}},
	} {
		info := basketOf(b.receivers...)
		calls = append(calls,
			acquiringCall{"CreateInvoice/" + b.name, func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 100, MerchantPaymInfo: info}))
			}},
			acquiringCall{"PaymentDirect/" + b.name, func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{Amount: 100, CardData: docsCard(), MerchantPaymInfo: info}))
			}},
			acquiringCall{"WalletPayment/" + b.name, func(ctx context.Context, c *acquiring.Client) error {
				return errOf(c.WalletPayment(ctx, &acquiring.WalletPaymentRequest{
					CardToken: "tok", Amount: 100, Currency: currency.UAH, InitiationKind: acquiring.InitMerchant, MerchantPaymInfo: info,
				}))
			}},
		)
	}

	return calls
}

func receiptCalls() []acquiringCall {
	return []acquiringCall{
		{"Receipt/no email", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.Receipt(ctx, testModeInvoice, ""))
		}},
		{"Receipt/email", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.Receipt(ctx, testModeInvoice, testModeEmail))
		}},
	}
}

func assertRefused(t *testing.T, err error, tc acquiringCall, reason, way, section string) {
	t.Helper()
	method, _, _ := strings.Cut(tc.name, "/")
	require.ErrorIs(t, err, acquiring.ErrTestMode)
	msg := err.Error()
	assert.Contains(t, msg, "acquiring: "+method+" refused on a test token: ")
	assert.Contains(t, msg, reason)
	assert.Contains(t, msg, "\nTo test this: ")
	assert.Contains(t, msg, way)
	assert.Contains(t, msg, "https://monobank.ishawyha.dev/go/en/guides/acquiring/testing/"+section)
	for _, secret := range []string{testModeToken, testModeReceiver, testModeInvoice, testModeEmail} {
		assert.NotContains(t, msg, secret)
	}
}

func TestTestModeRefusesSplit(t *testing.T) {
	rec := newRecorder(t)
	cli := rec.client(acquiring.WithMode(acquiring.ModeTest))
	for _, tc := range splitCalls() {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call(t.Context(), cli)
			assertRefused(t, err, tc,
				"split mode cannot be switched off on a test token, and every later invoice would need basketOrder",
				"acquiring.WithSplitOnTestToken()", "#split-payments")
			assert.Empty(t, rec.take(), "a refused call must not reach the server")
		})
	}
}

func TestTestModeSplitOptOut(t *testing.T) {
	rec := newRecorder(t)
	cli := rec.client(acquiring.WithMode(acquiring.ModeTest), acquiring.WithSplitOnTestToken())
	for _, tc := range splitCalls() {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, tc.call(t.Context(), cli))
			assert.Len(t, rec.take(), 1)
		})
	}
}

func TestTestModeRefusesReceipt(t *testing.T) {
	for name, opts := range map[string][]monobank.Option{
		"test": {acquiring.WithMode(acquiring.ModeTest)},
		"test with split allowed": {
			acquiring.WithMode(acquiring.ModeTest), acquiring.WithSplitOnTestToken(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := newRecorder(t)
			cli := rec.client(opts...)
			for _, tc := range receiptCalls() {
				t.Run(tc.name, func(t *testing.T) {
					err := tc.call(t.Context(), cli)
					assertRefused(t, err, tc,
						"monobank does not support invoice/receipt with a test token",
						"mock the call with monobanktest", "#receipts")
					assert.Empty(t, rec.take(), "a refused call must not reach the server")
				})
			}
		})
	}
}

func TestProductionModeRefusesNothing(t *testing.T) {
	for name, opts := range map[string][]monobank.Option{
		"default":             nil,
		"explicit":            {acquiring.WithMode(acquiring.ModeProduction)},
		"split option alone":  {acquiring.WithSplitOnTestToken()},
		"last WithMode wins":  {acquiring.WithMode(acquiring.ModeTest), acquiring.WithMode(acquiring.ModeProduction)},
		"empty mode is unset": {acquiring.WithMode("")},
	} {
		t.Run(name, func(t *testing.T) {
			rec := newRecorder(t)
			cli := rec.client(opts...)
			assert.Equal(t, acquiring.ModeProduction, cli.Mode())
			for _, tc := range append(splitCalls(), receiptCalls()...) {
				require.NoError(t, tc.call(t.Context(), cli), tc.name)
				assert.Len(t, rec.take(), 1, tc.name)
			}
		})
	}
}

// A basket without split lines is an ordinary invoice, and on a token
// that has used split it is the only kind that works.
func TestTestModeSendsBasketWithoutSplit(t *testing.T) {
	rec := newRecorder(t)
	cli := rec.client(acquiring.WithMode(acquiring.ModeTest))
	ctx := t.Context()
	for _, info := range []*acquiring.MerchantPaymInfo{nil, {}, basketOf("", "")} {
		_, err := cli.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 100, MerchantPaymInfo: info})
		require.NoError(t, err)
		_, err = cli.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{Amount: 100, CardData: docsCard(), MerchantPaymInfo: info})
		require.NoError(t, err)
		_, err = cli.WalletPayment(ctx, &acquiring.WalletPaymentRequest{
			CardToken: "tok", Amount: 100, Currency: currency.UAH, InitiationKind: acquiring.InitMerchant, MerchantPaymInfo: info,
		})
		require.NoError(t, err)
		assert.Len(t, rec.take(), 3)
	}
}

// sync-payment has no basket, so a test client has no split line to
// refuse in it: the call is always sent.
func TestTestModeSendsSyncPayment(t *testing.T) {
	rec := newRecorder(t)
	cli := rec.client(acquiring.WithMode(acquiring.ModeTest))
	ctx := t.Context()
	for _, info := range []*acquiring.SyncMerchantPaymInfo{nil, {}, {Reference: "ref-1", Destination: "order"}} {
		_, err := cli.SyncPayment(ctx, &acquiring.SyncPaymentRequest{
			Amount: 100, Currency: currency.UAH, CardData: docsSyncCard(), MerchantPaymInfo: info,
		})
		require.NoError(t, err)
		assert.Len(t, rec.take(), 1)
	}
}

func TestTestModeKeepsLocalChecks(t *testing.T) {
	cli := acquiring.New(testModeToken, acquiring.WithMode(acquiring.ModeTest))
	ctx := t.Context()

	_, err := cli.CreateInvoice(ctx, nil)
	assert.ErrorIs(t, err, acquiring.ErrNilRequest)
	_, err = cli.PaymentDirect(ctx, nil)
	assert.ErrorIs(t, err, acquiring.ErrNilRequest)
	_, err = cli.SyncPayment(ctx, nil)
	assert.ErrorIs(t, err, acquiring.ErrNilRequest)
	_, err = cli.WalletPayment(ctx, nil)
	assert.ErrorIs(t, err, acquiring.ErrNilRequest)
}

func TestMode(t *testing.T) {
	// New keeps its published signature: it is still assignable to this
	// type and still takes a slice of monobank.Option.
	signature := func(func(string, ...monobank.Option) *acquiring.Client) {}
	signature(acquiring.New)
	opts := []monobank.Option{acquiring.WithMode(acquiring.ModeTest)}
	assert.Equal(t, acquiring.ModeTest, acquiring.New(testModeToken, opts...).Mode())

	for _, tc := range []struct {
		given, want acquiring.Mode
	}{
		{acquiring.ModeProduction, acquiring.ModeProduction},
		{acquiring.ModeTest, acquiring.ModeTest},
		{"Test", acquiring.ModeTest},
		{"sandbox", acquiring.ModeTest},
	} {
		assert.Equal(t, tc.want, acquiring.New(testModeToken, acquiring.WithMode(tc.given)).Mode(), "WithMode(%q)", tc.given)
	}

	assert.Equal(t, acquiring.ModeProduction, new(acquiring.Client).Mode(), "zero Client")
}

// The option order is the caller's: the mode does not depend on it.
func TestTestModeOptionOrder(t *testing.T) {
	rec := newRecorder(t)
	cli := acquiring.New(testModeToken,
		acquiring.WithSplitOnTestToken(),
		monobank.WithBaseURL(rec.srv.URL),
		acquiring.WithMode(acquiring.ModeTest),
		monobank.WithUserAgent("order-test"),
	)
	assert.Equal(t, acquiring.ModeTest, cli.Mode())
	_, err := cli.SplitReceivers(t.Context())
	require.NoError(t, err)
	_, err = cli.Receipt(t.Context(), testModeInvoice, "")
	require.ErrorIs(t, err, acquiring.ErrTestMode)
	assert.Len(t, rec.take(), 1)
}

const wireInvoiceID = "inv"

// unguardedCalls are calls a test client sends like any other client.
func unguardedCalls() []acquiringCall {
	return []acquiringCall{
		{name: "MerchantDetails", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.MerchantDetails(ctx))
		}},
		{name: "Employees", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.Employees(ctx))
		}},
		{name: "PubKey", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.PubKey(ctx))
		}},
		{name: "Submerchants", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.Submerchants(ctx))
		}},
		{name: "Statement", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.Statement(ctx, time.Unix(1_700_000_000, 0), time.Unix(1_700_086_400, 0), "code"))
		}},
		{name: "CreateInvoice", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 4200, MerchantPaymInfo: basketOf("")}))
		}},
		{name: "InvoiceStatus", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.InvoiceStatus(ctx, wireInvoiceID))
		}},
		{name: "CancelInvoice", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: wireInvoiceID}))
		}},
		{name: "CancelInvoicePartial", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{InvoiceID: wireInvoiceID, Amount: 1}))
		}},
		{name: "FinalizeInvoice", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.FinalizeInvoice(ctx, &acquiring.FinalizeRequest{InvoiceID: wireInvoiceID, Amount: 1}))
		}},
		{name: "FinalizeInvoicePartial", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.FinalizeInvoicePartial(ctx, &acquiring.PartialFinalizeRequest{InvoiceID: wireInvoiceID, Amount: 1}))
		}},
		{name: "RemoveInvoice", call: func(ctx context.Context, c *acquiring.Client) error {
			return c.RemoveInvoice(ctx, wireInvoiceID)
		}},
		{name: "FiscalChecks", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.FiscalChecks(ctx, wireInvoiceID))
		}},
		{name: "QRList", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.QRList(ctx))
		}},
		{name: "QRDetails", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.QRDetails(ctx, "qr"))
		}},
		{name: "QRResetAmount", call: func(ctx context.Context, c *acquiring.Client) error {
			return c.QRResetAmount(ctx, "qr")
		}},
		{name: "Wallet", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.Wallet(ctx, "wallet"))
		}},
		{name: "DeleteCard", call: func(ctx context.Context, c *acquiring.Client) error {
			return c.DeleteCard(ctx, "card")
		}},
		{name: "SubscriptionCreate", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SubscriptionCreate(ctx, &acquiring.SubscriptionCreateRequest{Amount: 100, Interval: "1m"}))
		}},
		{name: "SubscriptionEdit", call: func(ctx context.Context, c *acquiring.Client) error {
			return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{SubscriptionID: "sub", Action: acquiring.SubscriptionCancel})
		}},
		{name: "SubscriptionRemove", call: func(ctx context.Context, c *acquiring.Client) error {
			return c.SubscriptionRemove(ctx, "sub")
		}},
		{name: "SubscriptionStatus", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SubscriptionStatus(ctx, "sub"))
		}},
		{name: "MonoPayKeyDelete", call: func(ctx context.Context, c *acquiring.Client) error {
			return c.MonoPayKeyDelete(ctx, "key")
		}},
		{name: "MonoPayKeyList", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.MonoPayKeyList(ctx))
		}},
		{name: "Terminals", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.Terminals(ctx))
		}},
		{name: "T2PPaymentStatus", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.T2PPaymentStatus(ctx, "payment"))
		}},
		{name: "POSTransactionCancel", call: func(ctx context.Context, c *acquiring.Client) error {
			return c.POSTransactionCancel(ctx, &acquiring.POSTransactionCancelRequest{RRN: "rrn", Amount: 1})
		}},
		{name: "POSTransactionCancelStatus", call: func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.POSTransactionCancelStatus(ctx, "ref"))
		}},
	}
}

func TestTestModeSameBytesOnTheWire(t *testing.T) {
	rec := newRecorder(t)
	cms := acquiring.WithCMS("shop", "1.0")
	production := rec.client(cms)
	// Split is allowed so that the guarded calls can be compared too.
	test := rec.client(cms, acquiring.WithMode(acquiring.ModeTest), acquiring.WithSplitOnTestToken())
	for _, tc := range append(splitCalls(), unguardedCalls()...) {
		t.Run(tc.name, func(t *testing.T) {
			// Some of these calls refuse the fake's {} as a response. Only
			// what was sent matters here.
			_ = tc.call(t.Context(), production)
			want := rec.take()
			require.Len(t, want, 1)
			_ = tc.call(t.Context(), test)
			assert.Equal(t, want, rec.take())
		})
	}
}

func TestTestModeInFmt(t *testing.T) {
	test := acquiring.New(testModeToken, acquiring.WithMode(acquiring.ModeTest))
	production := acquiring.New(testModeToken)
	for _, v := range []any{test, *test} {
		assert.NotContains(t, printedAll(v), testModeToken, "%T", v)
	}
	assert.Contains(t, fmt.Sprintf("%+v", test), "mode:test")
	assert.Contains(t, fmt.Sprintf("%+v", *test), "mode:test")
	assert.Contains(t, fmt.Sprintf("%#v", test), "mode:test")
	assert.Contains(t, fmt.Sprintf("%+v", production), "mode:production")

	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", "client", test)
	assert.Contains(t, buf.String(), "client.mode=test")
	assert.NotContains(t, buf.String(), testModeToken)
}

func TestTestModeInLogs(t *testing.T) {
	logged := func(t *testing.T, opts ...monobank.Option) string {
		t.Helper()
		rec := newRecorder(t)
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		cli := rec.client(append(opts, monobank.WithLogger(logger))...)
		_, err := cli.MerchantDetails(t.Context())
		require.NoError(t, err)

		return buf.String()
	}

	test := logged(t, acquiring.WithMode(acquiring.ModeTest))
	lines := strings.Split(strings.TrimSpace(test), "\n")
	require.Len(t, lines, 2, "a request record and a response record")
	for _, line := range lines {
		assert.Contains(t, line, `"mode":"test"`)
	}
	assert.NotContains(t, test, testModeToken)

	production := logged(t)
	assert.NotEmpty(t, production)
	assert.NotContains(t, production, `"mode"`)
}
