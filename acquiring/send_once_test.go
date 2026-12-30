package acquiring_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

type onceCase struct {
	name, method, path, body string
	call                     func(*acquiring.Client) error
}

func onceErr[T any](_ T, err error) error { return err }

// sendOnceMoney lists the methods that move money, create something that
// can be paid, or change what can still be paid or charged. The bank
// documents no deduplication for them. Add such a method here when adding
// it to the package.
func sendOnceMoney() []onceCase {
	ctx := context.Background()
	post := func(name, path string, call func(*acquiring.Client) error) onceCase {
		return onceCase{name, http.MethodPost, "/api/merchant/" + path, `{}`, call}
	}

	return []onceCase{
		post("CreateInvoice", "invoice/create", func(c *acquiring.Client) error {
			return onceErr(c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 100}))
		}),
		post("CancelInvoice", "invoice/cancel", func(c *acquiring.Client) error {
			return onceErr(c.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: "i"}))
		}),
		post("CancelInvoicePartial", "invoice/cancel", func(c *acquiring.Client) error {
			return onceErr(c.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{InvoiceID: "i", Amount: 1}))
		}),
		post("FinalizeInvoice", "invoice/finalize", func(c *acquiring.Client) error {
			return onceErr(c.FinalizeInvoice(ctx, &acquiring.FinalizeRequest{InvoiceID: "i", Amount: 1}))
		}),
		post("FinalizeInvoicePartial", "invoice/finalize", func(c *acquiring.Client) error {
			return onceErr(c.FinalizeInvoicePartial(ctx, &acquiring.PartialFinalizeRequest{InvoiceID: "i", Amount: 1}))
		}),
		post("RemoveInvoice", "invoice/remove", func(c *acquiring.Client) error {
			return c.RemoveInvoice(ctx, "i")
		}),
		post("PaymentDirect", "invoice/payment-direct", func(c *acquiring.Client) error {
			return onceErr(c.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{
				Amount: 1, InitiationKind: acquiring.InitMerchant,
			}))
		}),
		post("SyncPayment", "invoice/sync-payment", func(c *acquiring.Client) error {
			return onceErr(c.SyncPayment(ctx, &acquiring.SyncPaymentRequest{Amount: 1}))
		}),
		post("WalletPayment", "wallet/payment", func(c *acquiring.Client) error {
			return onceErr(c.WalletPayment(ctx, &acquiring.WalletPaymentRequest{
				CardToken: "t", Amount: 1, InitiationKind: acquiring.InitMerchant,
			}))
		}),
		post("POSTransactionCancelWithResponse", "pos-transaction-cancel", func(c *acquiring.Client) error {
			return onceErr(c.POSTransactionCancelWithResponse(ctx, &acquiring.POSTransactionCancelRequest{RRN: "r", Amount: 1}))
		}),
		post("POSTransactionCancel", "pos-transaction-cancel", func(c *acquiring.Client) error {
			return c.POSTransactionCancel(ctx, &acquiring.POSTransactionCancelRequest{RRN: "r", Amount: 1}) //nolint:staticcheck // the deprecated method follows the same rule
		}),
		post("QRResetAmount", "qr/reset-amount", func(c *acquiring.Client) error {
			return c.QRResetAmount(ctx, "q")
		}),
		post("SubscriptionCreate", "subscription/create", func(c *acquiring.Client) error {
			return onceErr(c.SubscriptionCreate(ctx, &acquiring.SubscriptionCreateRequest{Amount: 1}))
		}),
		post("SubscriptionEdit with a refund", "subscription/edit", func(c *acquiring.Client) error {
			return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{
				SubscriptionID: "s", Action: acquiring.SubscriptionCancel, RefundAmount: 1,
			})
		}),
		post("SubscriptionEdit without a refund", "subscription/edit", func(c *acquiring.Client) error {
			return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{
				SubscriptionID: "s", Action: acquiring.SubscriptionCancel,
			})
		}),
		post("SubscriptionRemove", "subscription/remove", func(c *acquiring.Client) error {
			return c.SubscriptionRemove(ctx, "s")
		}),
	}
}

// The other writes change nothing about money, so WithUnsafeRetries still
// covers them.
func TestKeyCallsAreRetriedOnlyWithUnsafeRetries(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []onceCase{
		{"MonoPayKeyImport", http.MethodPost, "/api/merchant/monopay/pubkey-import", `{"result":{"keyId":"k"}}`,
			func(c *acquiring.Client) error {
				return onceErr(c.MonoPayKeyImport(ctx, &acquiring.MonoPayKeyImportRequest{KeyValue: "v"}))
			}},
		{"MonoPayKeyDelete", http.MethodPost, "/api/merchant/monopay/pubkey-delete", `{}`,
			func(c *acquiring.Client) error { return c.MonoPayKeyDelete(ctx, "k") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli, n := flakyServer(t, tc.method, tc.path, tc.body, monobank.WithUnsafeRetries(true))
			require.NoError(t, tc.call(cli))
			assert.Equal(t, int32(2), n.Load(), "with the option")

			cli, n = flakyServer(t, tc.method, tc.path, tc.body)
			require.Error(t, tc.call(cli))
			assert.Equal(t, int32(1), n.Load(), "by default")
		})
	}
}

// net/http refuses a nil context; the mark must not panic on it first.
func TestCreateInvoice_nilContextIsAnError(t *testing.T) {
	c := acquiring.New("token")
	var (
		ctx context.Context
		err error
	)
	require.NotPanics(t, func() {
		_, err = c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 100})
	})
	require.ErrorContains(t, err, "nil Context")
}
