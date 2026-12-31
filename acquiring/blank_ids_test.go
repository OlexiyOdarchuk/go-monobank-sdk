package acquiring_test

import (
	"context"
	"crypto/elliptic"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathidtest"
)

// idCall is a method that puts an id into the query or the body.
type idCall struct {
	name  string
	query bool // where the id goes: the query or the JSON body
	field string
	arg   string // the name the error gives
	call  func(ctx context.Context, c *acquiring.Client, id string) error
}

func errorOf[T any](_ T, err error) error { return err }

var idCalls = []idCall{
	{"InvoiceStatus", true, "invoiceId", "invoiceID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.InvoiceStatus(ctx, id))
	}},
	{"PollInvoice", true, "invoiceId", "invoiceID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.PollInvoice(ctx, id, acquiring.PollOptions{}))
	}},
	{"FiscalChecks", true, "invoiceId", "invoiceID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.FiscalChecks(ctx, id))
	}},
	{"Receipt", true, "invoiceId", "invoiceID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.Receipt(ctx, id, ""))
	}},
	{"CancelInvoice", false, "invoiceId", "InvoiceID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: id}))
	}},
	{"CancelInvoicePartial", false, "invoiceId", "InvoiceID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{InvoiceID: id, Amount: 1}))
	}},
	{"FinalizeInvoice", false, "invoiceId", "InvoiceID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.FinalizeInvoice(ctx, &acquiring.FinalizeRequest{InvoiceID: id, Amount: 1}))
	}},
	{"FinalizeInvoicePartial", false, "invoiceId", "InvoiceID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.FinalizeInvoicePartial(ctx, &acquiring.PartialFinalizeRequest{InvoiceID: id, Amount: 1}))
	}},
	{"RemoveInvoice", false, "invoiceId", "invoiceID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.RemoveInvoice(ctx, id)
	}},
	{"POSTransactionCancel", false, "rrn", "RRN", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.POSTransactionCancel(ctx, &acquiring.POSTransactionCancelRequest{RRN: id, Amount: 1})
	}},
	{"POSTransactionCancelWithResponse", false, "rrn", "RRN", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.POSTransactionCancelWithResponse(ctx,
			&acquiring.POSTransactionCancelRequest{RRN: id, Amount: 1}))
	}},
	{"POSTransactionCancelStatus", true, "cancelRef", "cancelRef", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.POSTransactionCancelStatus(ctx, id))
	}},
	{"QRDetails", true, "qrId", "qrID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.QRDetails(ctx, id))
	}},
	{"QRResetAmount", false, "qrId", "qrID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.QRResetAmount(ctx, id)
	}},
	{"SplitReceiverByID", true, "splitReceiverId", "splitReceiverID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.SplitReceiverByID(ctx, id))
	}},
	{"SubscriptionEdit", false, "subscriptionId", "SubscriptionID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{
			SubscriptionID: id, Action: acquiring.SubscriptionCancel,
		})
	}},
	{"SubscriptionRemove", false, "subscriptionId", "subscriptionID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.SubscriptionRemove(ctx, id)
	}},
	{"SubscriptionStatus", true, "subscriptionId", "subscriptionID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.SubscriptionStatus(ctx, id))
	}},
	{"SubscriptionPayments", true, "subscriptionId", "SubscriptionPayments: SubscriptionID is required", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.SubscriptionPayments(ctx, acquiring.SubscriptionPaymentsOptions{
			SubscriptionID: id, DateFrom: time.Unix(1, 0),
		}))
	}},
	{"SubscriptionPaymentsAll", true, "subscriptionId", "SubscriptionPayments: SubscriptionID is required", func(ctx context.Context, c *acquiring.Client, id string) error {
		for _, err := range c.SubscriptionPaymentsAll(ctx, acquiring.SubscriptionPaymentsOptions{
			SubscriptionID: id, DateFrom: time.Unix(1, 0),
		}) {
			return err
		}
		return nil
	}},
	{"T2PPaymentStatus", true, "externalPaymentId", "externalPaymentID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.T2PPaymentStatus(ctx, id))
	}},
	{"DeleteCard", true, "cardToken", "cardToken", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.DeleteCard(ctx, id)
	}},
	{"MonoPayKeyDelete", false, "keyId", "keyID", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.MonoPayKeyDelete(ctx, id)
	}},
}

func TestBlankIDs_refusedBeforeRequest(t *testing.T) {
	for _, tc := range idCalls {
		t.Run(tc.name, func(t *testing.T) {
			cli, sent := countingClient(t)
			for _, id := range pathidtest.Blank() {
				err := tc.call(t.Context(), cli, id)
				require.ErrorIs(t, err, acquiring.ErrEmptyID, "%q", id)
				require.EqualError(t, err, "acquiring: empty identifier: "+tc.arg)
			}
			assert.Equal(t, int32(0), sent.Load(), "requests sent")
		})
	}
}

func TestBlankIDs_surroundingSpacesAreSent(t *testing.T) {
	const id = " a b "
	for _, tc := range idCalls {
		t.Run(tc.name, func(t *testing.T) {
			var got []any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.query {
					got = append(got, r.URL.Query().Get(tc.field))
				} else {
					var body map[string]any
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					got = append(got, body[tc.field])
				}
				_, _ = w.Write([]byte(`{"status":"success"}`))
			}))
			defer srv.Close()
			cli := acquiring.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))

			// Only what was sent matters here, not how the answer decodes.
			_ = tc.call(t.Context(), cli, id)

			assert.Equal(t, []any{id}, got)
		})
	}
}

// The request id goes into the JSON that the widget sends.
func TestSignMonoPayOrder_requestID(t *testing.T) {
	key := newECKey(t, elliptic.P256())
	for _, id := range pathidtest.Blank() {
		_, err := acquiring.SignMonoPayOrder(key, id, []byte(monoPayOrder))
		require.ErrorIs(t, err, acquiring.ErrEmptyID, "%q", id)
		require.EqualError(t, err, "acquiring: empty identifier: requestID")
	}

	got, err := acquiring.SignMonoPayOrder(key, " a b ", []byte(monoPayOrder))
	require.NoError(t, err)
	assert.Equal(t, " a b ", got.RequestID)
}

// A token left empty is not sent, so a blank one is refused and the other
// two are not looked at.
func TestWalletPayment_blankToken(t *testing.T) {
	tokens := map[string]func(*acquiring.WalletPaymentRequest, string){
		"CardToken": func(r *acquiring.WalletPaymentRequest, s string) { r.CardToken = s },
		"GToken":    func(r *acquiring.WalletPaymentRequest, s string) { r.GToken = s },
		"AToken":    func(r *acquiring.WalletPaymentRequest, s string) { r.AToken = s },
	}
	wire := map[string]string{"CardToken": "cardToken", "GToken": "gToken", "AToken": "aToken"}
	for name, set := range tokens {
		t.Run(name, func(t *testing.T) {
			cli, sent := countingClient(t)
			for _, blank := range pathidtest.Blank() {
				if blank == "" {
					continue
				}
				in := acquiring.WalletPaymentRequest{Amount: 1, Currency: 980, InitiationKind: acquiring.InitMerchant}
				set(&in, blank)
				_, err := cli.WalletPayment(t.Context(), &in)
				require.ErrorIs(t, err, acquiring.ErrEmptyID, "%q", blank)
				require.EqualError(t, err, "acquiring: empty identifier: "+name)
			}
			assert.Equal(t, int32(0), sent.Load(), "requests sent")

			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				_, _ = w.Write([]byte(anyAnswer))
			}))
			defer srv.Close()
			cli = acquiring.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
			in := acquiring.WalletPaymentRequest{Amount: 1, Currency: 980, InitiationKind: acquiring.InitMerchant}
			set(&in, " a b ")
			_, err := cli.WalletPayment(t.Context(), &in)
			require.NoError(t, err)

			for field, key := range wire {
				if field == name {
					assert.Equal(t, " a b ", body[key])
				} else {
					assert.NotContains(t, body, key)
				}
			}
		})
	}
}
