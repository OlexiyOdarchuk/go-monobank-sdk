package acquiring_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// The id that an answer is compared by is read, also when the result has no
// field for it: a repeated one is an error at the top.
func TestAnswers_repeatedID(t *testing.T) {
	finalize := func(ctx context.Context, c *acquiring.Client) error {
		_, err := c.FinalizeInvoice(ctx, &acquiring.FinalizeRequest{InvoiceID: "a1", Amount: 1})

		return err
	}
	for name, tc := range map[string]struct {
		field, body string
		write       bool
		call        func(context.Context, *acquiring.Client) error
	}{
		"CancelInvoice": {"invoiceId", `"status":"success"`, true, func(ctx context.Context, c *acquiring.Client) error {
			_, err := c.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: "a1", ExtRef: "r"})

			return err
		}},
		"FinalizeInvoice": {"invoiceId", `"status":"success"`, true, finalize},
		"RemoveInvoice":   {"invoiceId", `"x":1`, true, func(ctx context.Context, c *acquiring.Client) error { return c.RemoveInvoice(ctx, "a1") }},
		"Receipt": {"invoiceId", `"file":"JVBERi0="`, false, func(ctx context.Context, c *acquiring.Client) error {
			_, err := c.Receipt(ctx, "a1", "")

			return err
		}},
		"QRDetails": {"qrId", `"shortQrId":"q"`, false, func(ctx context.Context, c *acquiring.Client) error {
			_, err := c.QRDetails(ctx, "a1")

			return err
		}},
		"Wallet": {"walletId", `"wallet":[]`, false, func(ctx context.Context, c *acquiring.Client) error {
			_, err := c.Wallet(ctx, "a1")

			return err
		}},
		"FiscalChecks": {"invoiceId", `"checks":[]`, false, func(ctx context.Context, c *acquiring.Client) error {
			_, err := c.FiscalChecks(ctx, "a1")

			return err
		}},
		"SubscriptionPayments": {"subscriptionId", `"payments":[],"pagination":{"totalPages":1}`, false, func(ctx context.Context, c *acquiring.Client) error {
			_, err := c.SubscriptionPayments(ctx, acquiring.SubscriptionPaymentsOptions{SubscriptionID: "a1", DateFrom: time.Unix(1, 0)})

			return err
		}},
		"MonoPayKeyDelete, result": {"keyId", ``, true, func(ctx context.Context, c *acquiring.Client) error { return c.MonoPayKeyDelete(ctx, "a1") }},
	} {
		for _, twice := range []string{`"` + tc.field + `":"OTHER","` + tc.field + `":"a1"`, `"` + tc.field + `":"a1","` + tc.field + `":"a1"`} {
			body := `{` + twice + `,` + tc.body + `}`
			if tc.body == "" {
				body = `{"result":{` + twice + `}}`
			}
			cli, _ := countedPages(t, body)
			err := tc.call(t.Context(), cli)
			require.ErrorContains(t, err, tc.field+`" is repeated`, "%s: %s", name, body)
			assert.NotContains(t, err.Error(), "OTHER", name)
			assert.Equal(t, tc.write, monobank.MayHaveBeenDone(err), name)
			_, ok := errors.AsType[*monobank.RowError](err)
			assert.False(t, ok, name)
		}
	}
}

// In a row it costs that row.
func TestLists_repeatedIDInARow(t *testing.T) {
	const pagination = `,"pagination":{"totalPages":1}`
	for name, tc := range map[string]struct {
		list, field, row, after string
		call                    func(context.Context, *acquiring.Client) (int, error)
	}{
		"Wallet": {"wallet", "walletId", `"cardToken":"c","maskedPan":"4*1"`, "", func(ctx context.Context, c *acquiring.Client) (int, error) {
			out, err := c.Wallet(ctx, "a1")

			return len(out), err
		}},
		"SubscriptionPayments": {"payments", "subscriptionId", `"status":"success","amount":1,"ccy":980`, pagination, func(ctx context.Context, c *acquiring.Client) (int, error) {
			out, err := c.SubscriptionPayments(ctx, acquiring.SubscriptionPaymentsOptions{SubscriptionID: "a1", DateFrom: time.Unix(1, 0)})

			return len(out.Payments), err
		}},
		"FiscalChecks": {"checks", "invoiceId", `"id":"f"`, "", func(ctx context.Context, c *acquiring.Client) (int, error) {
			out, err := c.FiscalChecks(ctx, "a1")

			return len(out), err
		}},
	} {
		good := `{"` + tc.field + `":"a1",` + tc.row + `}`
		for _, id := range []string{"OTHER", "a1"} {
			bad := `{"` + tc.field + `":"` + id + `","` + tc.field + `":"` + id + `",` + tc.row + `}`
			cli, _ := countedPages(t, `{"`+tc.list+`":[`+good+`,`+bad+`,`+good+`]`+tc.after+`}`)
			n, err := tc.call(t.Context(), cli)
			assert.Equal(t, 2, n, name)
			row, ok := errors.AsType[*monobank.RowError](err)
			require.True(t, ok, "%s: %v", name, err)
			assert.Equal(t, 1, row.Index, name)
			require.ErrorContains(t, err, `field "`+tc.field+`" is repeated`, name)
			assert.NotContains(t, err.Error(), "OTHER", name)
		}
	}
}

// SyncPayment reads its answer as a whole, the refunds with it, and InvoiceStatus
// the refunds one by one.
func TestInvoice_repeatedFieldOfARefund(t *testing.T) {
	const body = `{"invoiceId":"a1","status":"success","amount":100,"ccy":980,"cancelList":[{"status":"success","amount":100,"amount":1,"ccy":980}]}`
	cli, _ := countedPages(t, body, body)
	_, err := cli.SyncPayment(t.Context(), &acquiring.SyncPaymentRequest{
		Amount: 100, Currency: 980, ApplePay: &acquiring.ApplePayPayload{Token: "a", Exp: "0130"},
	})
	require.ErrorContains(t, err, `field "cancelList[].amount" is repeated`)
	assert.True(t, monobank.MayHaveBeenDone(err))
	out, err := cli.InvoiceStatus(t.Context(), "a1")
	require.ErrorContains(t, err, `cancelList[0]: field "amount" is repeated`)
	assert.Equal(t, "a1", out.InvoiceID)
}

// An errCode that is not read, in a row, is a field like any other, and the keys
// of metadata are the merchant's own.
func TestStatement_repeatedFieldThatIsNotRead(t *testing.T) {
	cli, _ := countedPages(t, `{"list":[{"invoiceId":"i","status":"success","amount":1,"ccy":980,"errCode":"","errCode":null,"metadata":{"a":"1","a":"2"}}]}`)
	rows, err := cli.Statement(t.Context(), time.Unix(1, 0), time.Unix(2, 0), "")
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

// Without an id asked for there is nothing to compare, so it is not read.
func TestWallet_repeatedIDThatIsNotAskedFor(t *testing.T) {
	cli, _ := countedPages(t, `{"walletId":"a","walletId":"b","wallet":[{"walletId":"a","walletId":"b","cardToken":"c","maskedPan":"4*1"}]}`)
	cards, err := cli.Wallet(t.Context(), "")
	require.NoError(t, err)
	assert.Len(t, cards, 1)
}
