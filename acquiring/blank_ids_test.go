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
	call  func(ctx context.Context, c *acquiring.Client, id string) error
}

func errorOf[T any](_ T, err error) error { return err }

var idCalls = []idCall{
	{"InvoiceStatus", true, "invoiceId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.InvoiceStatus(ctx, id))
	}},
	{"PollInvoice", true, "invoiceId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.PollInvoice(ctx, id, acquiring.PollOptions{}))
	}},
	{"FiscalChecks", true, "invoiceId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.FiscalChecks(ctx, id))
	}},
	{"Receipt", true, "invoiceId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.Receipt(ctx, id, ""))
	}},
	{"CancelInvoice", false, "invoiceId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: id}))
	}},
	{"CancelInvoicePartial", false, "invoiceId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{InvoiceID: id, Amount: 1}))
	}},
	{"FinalizeInvoice", false, "invoiceId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.FinalizeInvoice(ctx, &acquiring.FinalizeRequest{InvoiceID: id, Amount: 1}))
	}},
	{"FinalizeInvoicePartial", false, "invoiceId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.FinalizeInvoicePartial(ctx, &acquiring.PartialFinalizeRequest{InvoiceID: id, Amount: 1}))
	}},
	{"RemoveInvoice", false, "invoiceId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.RemoveInvoice(ctx, id)
	}},
	{"POSTransactionCancel", false, "rrn", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.POSTransactionCancel(ctx, &acquiring.POSTransactionCancelRequest{RRN: id, Amount: 1})
	}},
	{"POSTransactionCancelWithResponse", false, "rrn", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.POSTransactionCancelWithResponse(ctx,
			&acquiring.POSTransactionCancelRequest{RRN: id, Amount: 1}))
	}},
	{"POSTransactionCancelStatus", true, "cancelRef", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.POSTransactionCancelStatus(ctx, id))
	}},
	{"QRDetails", true, "qrId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.QRDetails(ctx, id))
	}},
	{"QRResetAmount", false, "qrId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.QRResetAmount(ctx, id)
	}},
	{"SplitReceiverByID", true, "splitReceiverId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.SplitReceiverByID(ctx, id))
	}},
	{"SubscriptionEdit", false, "subscriptionId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{
			SubscriptionID: id, Action: acquiring.SubscriptionCancel,
		})
	}},
	{"SubscriptionRemove", false, "subscriptionId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.SubscriptionRemove(ctx, id)
	}},
	{"SubscriptionStatus", true, "subscriptionId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.SubscriptionStatus(ctx, id))
	}},
	{"SubscriptionPayments", true, "subscriptionId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.SubscriptionPayments(ctx, acquiring.SubscriptionPaymentsOptions{
			SubscriptionID: id, DateFrom: time.Unix(1, 0),
		}))
	}},
	{"SubscriptionPaymentsAll", true, "subscriptionId", func(ctx context.Context, c *acquiring.Client, id string) error {
		for _, err := range c.SubscriptionPaymentsAll(ctx, acquiring.SubscriptionPaymentsOptions{
			SubscriptionID: id, DateFrom: time.Unix(1, 0),
		}) {
			return err
		}
		return nil
	}},
	{"T2PPaymentStatus", true, "externalPaymentId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return errorOf(c.T2PPaymentStatus(ctx, id))
	}},
	{"DeleteCard", true, "cardToken", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.DeleteCard(ctx, id)
	}},
	{"MonoPayKeyDelete", false, "keyId", func(ctx context.Context, c *acquiring.Client, id string) error {
		return c.MonoPayKeyDelete(ctx, id)
	}},
}

func TestBlankIDs_refusedBeforeRequest(t *testing.T) {
	for _, tc := range idCalls {
		t.Run(tc.name, func(t *testing.T) {
			cli, sent := countingClient(t)
			for _, id := range pathidtest.Blank() {
				require.ErrorIs(t, tc.call(t.Context(), cli, id), acquiring.ErrEmptyID, "%q", id)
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
	}

	got, err := acquiring.SignMonoPayOrder(key, " a b ", []byte(monoPayOrder))
	require.NoError(t, err)
	assert.Equal(t, " a b ", got.RequestID)
}
