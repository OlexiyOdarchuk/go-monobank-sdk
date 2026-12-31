package acquiring_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// Every code the docs list under a status must satisfy that status's
// predicate, not only the first one.
func TestPredicates_documentedCodes(t *testing.T) {
	for _, code := range []string{"BAD_REQUEST", "1001", "INVALID_MERCHANT_PAYM_INFO",
		"ORDER_IN_PROGRESS", "HOLD_INVOICE_NOT_FINALIZED", "WRONG_CANCEL_AMOUNT", "TOKEN_NOT_FOUND"} {
		assert.True(t, acquiring.IsBadRequest(apiErr(400, `{"errCode":"`+code+`"}`)), code)
	}
	assert.True(t, acquiring.IsNotFound(apiErr(404, `{"errCode":"1004"}`)))
	assert.True(t, acquiring.IsInternalError(apiErr(500, `{"errCode":"CANCEL_NOT_AVAILABLE"}`)))

	// The status alone decides, even for a code the SDK does not know.
	assert.True(t, acquiring.IsNotFound(apiErr(404, `{"errCode":"SOMETHING_NEW"}`)))
	// A documented code still matches on an unexpected status.
	assert.True(t, acquiring.IsNotFound(apiErr(400, `{"errCode":"NOT_FOUND"}`)))
	// And nothing crosses classes.
	assert.False(t, acquiring.IsBadRequest(apiErr(404, `{"errCode":"1004"}`)))
	assert.False(t, acquiring.IsInternalError(apiErr(400, `{"errCode":"WRONG_CANCEL_AMOUNT"}`)))
}

func TestCancelItem_splitReceiverID(t *testing.T) {
	b, err := json.Marshal(acquiring.CancelRequest{
		InvoiceID: "p2_1",
		Amount:    3000,
		Items: []acquiring.CancelItem{{
			Name: "Товар", Qty: 1, Sum: 3000, Code: "product_1", SplitReceiverID: "sr_aB3dC5eF7g",
		}},
	})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"splitReceiverId":"sr_aB3dC5eF7g"`)

	// Outside the split scheme the field stays off the wire.
	b, err = json.Marshal(acquiring.CancelItem{Name: "X", Qty: 1, Sum: 1, Code: "c"})
	require.NoError(t, err)
	assert.NotContains(t, string(b), "splitReceiverId")
}

func TestStatementInvoice_agentFeeAndSplitReceivers(t *testing.T) {
	var s acquiring.StatementInvoice
	require.NoError(t, json.Unmarshal([]byte(`{
		"invoiceId":"p2_1","status":"success","maskedPan":"4441**1111",
		"date":"2024-06-01T14:15:22Z","paymentScheme":"full",
		"amount":10000,"profitAmount":9800,"agentFee":100,"ccy":980,
		"splitReceiverList":[
			{"splitReceiverId":"sr_1","amount":6000,"profit":5900,"agentFee":60},
			{"splitReceiverId":"sr_2","amount":4000,"profit":3900}
		]
	}`), &s))

	assert.Equal(t, int64(100), s.AgentFee.Minor)
	assert.Equal(t, currency.UAH, s.AgentFee.Code)
	require.Len(t, s.SplitReceiverList, 2)
	first := s.SplitReceiverList[0]
	assert.Equal(t, "sr_1", first.SplitReceiverID)
	assert.Equal(t, int64(6000), first.Amount.Minor)
	assert.Equal(t, int64(5900), first.Profit.Minor)
	assert.Equal(t, int64(60), first.AgentFee.Minor)
	assert.Equal(t, currency.UAH, first.Amount.Code)
	assert.Equal(t, currency.UAH, first.Profit.Code)
	assert.Equal(t, int64(0), s.SplitReceiverList[1].AgentFee.Minor)
}

func TestWalletPaymentRequest_walletTokens(t *testing.T) {
	b, err := json.Marshal(acquiring.WalletPaymentRequest{
		GToken:         `{"signature":"MEUCI"}`,
		Amount:         10000,
		Currency:       currency.UAH,
		InitiationKind: acquiring.InitClient,
	})
	require.NoError(t, err)
	s := string(b)
	assert.Contains(t, s, `"gToken":"{\"signature\":\"MEUCI\"}"`)
	assert.NotContains(t, s, "cardToken", "an empty card token must not be sent next to gToken")
	assert.NotContains(t, s, "aToken")

	b, err = json.Marshal(acquiring.WalletPaymentRequest{AToken: `{"data":""}`, Amount: 1, Currency: currency.UAH})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"aToken":"{\"data\":\"\"}"`)

	// The saved-card flow is unchanged.
	b, err = json.Marshal(acquiring.WalletPaymentRequest{CardToken: "tok", Amount: 1, Currency: currency.UAH})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"cardToken":"tok"`)
	assert.Contains(t, string(b), `"initiationKind":""`)
}

func TestWithCMS_onlyOnDocumentedEndpoints(t *testing.T) {
	seen := map[string][2]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = [2]string{r.Header.Get("X-Cms"), r.Header.Get("X-Cms-Version")}
		switch r.URL.Path {
		case "/api/merchant/invoice/create":
			_, _ = w.Write([]byte(`{"invoiceId":"p2_1","pageUrl":"https://pay"}`))
		default:
			_, _ = w.Write([]byte(`{"invoiceId":"p2_1","status":"created","amount":1,"ccy":980}`))
		}
	}))
	t.Cleanup(srv.Close)
	cli := acquiring.New("tok",
		monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		acquiring.WithCMS("WooCommerce", "8.9"))

	ctx := context.Background()
	_, err := cli.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 1})
	require.NoError(t, err)
	_, err = cli.InvoiceStatus(ctx, "p2_1")
	require.NoError(t, err)

	assert.Equal(t, [2]string{"WooCommerce", "8.9"}, seen["/api/merchant/invoice/create"])
	assert.Equal(t, [2]string{"", ""}, seen["/api/merchant/invoice/status"])
}

// cmsDocumentedPaths are the operations of the acquiring spec (v2412)
// that list the optional X-Cms and X-Cms-Version headers, copied from
// the spec rather than from the SDK so that the test can tell when the
// two differ.
var cmsDocumentedPaths = []string{
	"/api/merchant/invoice/create",
	"/api/merchant/invoice/payment-direct",
	"/api/merchant/wallet/payment",
	"/api/merchant/invoice/sync-payment",
}

// cmsExtraCalls are the calls that the other tables in this package
// leave out, so that a header on a path nobody listed is seen too.
func cmsExtraCalls() []acquiringCall {
	return []acquiringCall{
		{"SyncPayment", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SyncPayment(ctx, &acquiring.SyncPaymentRequest{
				Amount: 100, Currency: currency.UAH, CardData: &acquiring.SyncCardData{},
			}))
		}},
		{"SyncPayment/with order data", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SyncPayment(ctx, &acquiring.SyncPaymentRequest{
				Amount: 100, Currency: currency.UAH, CardData: &acquiring.SyncCardData{},
				MerchantPaymInfo: &acquiring.SyncMerchantPaymInfo{Reference: "ref-1", Destination: "order"},
			}))
		}},
		{"WalletPayment", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.WalletPayment(ctx, &acquiring.WalletPaymentRequest{
				CardToken: "tok", Amount: 100, Currency: currency.UAH, InitiationKind: acquiring.InitMerchant,
			}))
		}},
		{"PaymentDirect", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{Amount: 100}))
		}},
		{"MonoPayKeyImport", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.MonoPayKeyImport(ctx, &acquiring.MonoPayKeyImportRequest{KeyValue: "key"}))
		}},
		{"POSTransactionCancelWithResponse", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.POSTransactionCancelWithResponse(ctx, &acquiring.POSTransactionCancelRequest{RRN: "rrn", Amount: 1}))
		}},
		{"SubscriptionList", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SubscriptionList(ctx, acquiring.SubscriptionListOptions{DateFrom: time.Unix(1_700_000_000, 0)}))
		}},
		{"SubscriptionPayments", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SubscriptionPayments(ctx, acquiring.SubscriptionPaymentsOptions{
				SubscriptionID: "sub", DateFrom: time.Unix(1_700_000_000, 0),
			}))
		}},
	}
}

// WithCMS names the module on the four operations that document the
// headers, SyncPayment among them, and on no other path.
func TestWithCMS_exactlyTheDocumentedEndpoints(t *testing.T) {
	type sent struct{ path, cms, version string }
	var (
		mu   sync.Mutex
		seen []sent
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, sent{r.URL.Path, r.Header.Get("X-Cms"), r.Header.Get("X-Cms-Version")})
		mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	cli := acquiring.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		acquiring.WithCMS("WooCommerce", "8.9"))

	reached := map[string]bool{}
	var calls []acquiringCall
	calls = append(calls, splitCalls()...)
	calls = append(calls, receiptCalls()...)
	calls = append(calls, unguardedCalls()...)
	calls = append(calls, cmsExtraCalls()...)
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			seen = nil
			mu.Unlock()
			// The fake answers {}, which some calls refuse. Only what was
			// sent matters here.
			_ = tc.call(t.Context(), cli)
			mu.Lock()
			got := append([]sent(nil), seen...)
			mu.Unlock()
			require.Len(t, got, 1)

			reached[got[0].path] = true
			if slices.Contains(cmsDocumentedPaths, got[0].path) {
				assert.Equal(t, sent{got[0].path, "WooCommerce", "8.9"}, got[0])
			} else {
				assert.Equal(t, sent{got[0].path, "", ""}, got[0])
			}
		})
	}
	for _, p := range cmsDocumentedPaths {
		assert.True(t, reached[p], "no call reached %s", p)
	}
}

func TestWithCMS_emptyIsNoop(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Cms")
		_, _ = w.Write([]byte(`{"invoiceId":"p2_1","pageUrl":"https://pay"}`))
	}))
	t.Cleanup(srv.Close)
	cli := acquiring.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		acquiring.WithCMS("", ""))
	_, err := cli.CreateInvoice(context.Background(), &acquiring.CreateInvoiceRequest{Amount: 1})
	require.NoError(t, err)
	assert.Empty(t, got)
}
