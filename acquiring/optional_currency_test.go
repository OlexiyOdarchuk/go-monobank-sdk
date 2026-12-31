package acquiring

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// noCurrency are the values of a ccy that name no currency, as a body has
// them after the field before.
var noCurrency = map[string]string{
	"absent": "", "null": `,"ccy":null`, "empty": `,"ccy":""`, "blank": `,"ccy":" \t"`, "0": `,"ccy":0`,
}

// badCurrency are the values that are no currency code, with the type that a
// report gives.
var badCurrency = map[string]string{
	`"zz"`: "string", `"0"`: "string", `-980`: "integer", `1000`: "integer", `"1000"`: "string", `"000"`: "string", `3000000000`: "integer", `98.5`: "number", `true`: "boolean", `[]`: "array",
}

const (
	openInvoice = `{"invoiceId":"a","status":"success","amount":1`
	invoice     = openInvoice + `,"ccy":980`
)

// currencyOf is a call that reads a ccy, and returns the one it read.
type currencyOf struct {
	before, after string // the body around the ccy
	path          string
	call          func(context.Context, *Client) (currency.Code, error)
}

func (c currencyOf) seen(t *testing.T, ccy string) (code currency.Code, warns string, reports []string, err error) {
	t.Helper()
	warns, reports, err = seen(t, c.before+ccy+c.after, func(ctx context.Context, cl *Client) (err error) {
		code, err = c.call(ctx, cl)

		return err
	})

	return code, warns, reports, err
}

func refundOf(inv *InvoiceStatusResponse, err error) (currency.Code, error) {
	if inv == nil || len(inv.CancelList) != 1 {
		return -1, err
	}

	return inv.CancelList[0].Currency, err
}

func pollInvoice(ctx context.Context, c *Client) (*InvoiceStatusResponse, error) {
	return c.PollInvoice(ctx, "a", PollOptions{})
}

// The spec requires these.
func neededCurrencies() map[string]currencyOf {
	rows := func(ctx context.Context, c *Client) (currency.Code, error) {
		_, err := c.Statement(ctx, time.Unix(1, 0), time.Unix(2, 0), "")

		return 0, err
	}

	return map[string]currencyOf{
		"InvoiceStatus": {openInvoice, `}`, "ccy", func(ctx context.Context, c *Client) (currency.Code, error) {
			return 0, invoiceStatus(ctx, c)
		}},
		"PollInvoice": {openInvoice, `}`, "ccy", func(ctx context.Context, c *Client) (currency.Code, error) {
			_, err := pollInvoice(ctx, c)

			return 0, err
		}},
		"Statement":         {`{"list":[` + openInvoice, `}]}`, "list[].ccy", rows},
		"Statement, refund": {`{"list":[` + invoice + `,"cancelList":[{"amount":1`, `}]}]}`, "list[].cancelList[].ccy", rows},
		"SubscriptionStatus": {
			`{"subscriptionId":"a","status":"active","amount":1`, `}`, "ccy",
			func(ctx context.Context, c *Client) (currency.Code, error) {
				_, err := c.SubscriptionStatus(ctx, "a")

				return 0, err
			},
		},
		"SubscriptionPayments": {
			`{"payments":[{"status":"success","amount":1`, `}]}`, "payments[].ccy",
			func(ctx context.Context, c *Client) (currency.Code, error) {
				_, err := c.SubscriptionPayments(ctx, SubscriptionPaymentsOptions{SubscriptionID: "a", DateFrom: time.Unix(1, 0)})

				return 0, err
			},
		},
	}
}

// The spec does not require these.
func optionalCurrencies() map[string]currencyOf {
	refund := invoice + `,"cancelList":[{"status":"success","amount":1`

	return map[string]currencyOf{
		"InvoiceStatus, refund": {refund, `}]}`, "cancelList[].ccy", func(ctx context.Context, c *Client) (currency.Code, error) {
			return refundOf(c.InvoiceStatus(ctx, "a"))
		}},
		"PollInvoice, refund": {refund, `}]}`, "cancelList[].ccy", func(ctx context.Context, c *Client) (currency.Code, error) {
			return refundOf(pollInvoice(ctx, c))
		}},
		"QRDetails": {`{"shortQrId":"a","amount":1`, `}`, "ccy", func(ctx context.Context, c *Client) (currency.Code, error) {
			qr, err := c.QRDetails(ctx, "a")
			if err != nil {
				return -1, err
			}

			return qr.Currency, nil
		}},
	}
}

func TestCurrency_needed(t *testing.T) {
	for name, tt := range neededCurrencies() {
		for value, ccy := range noCurrency {
			_, warns, reports, err := tt.seen(t, ccy)
			require.Error(t, err, "%s, %s", name, value)
			assert.Contains(t, warns, ", and "+tt.path+" was missing", "%s, %s", name, value)
			assert.Empty(t, reports, "%s, %s", name, value)
		}
	}
}

func TestCurrency_optional(t *testing.T) {
	for name, tt := range optionalCurrencies() {
		for value, ccy := range noCurrency {
			code, warns, reports, err := tt.seen(t, ccy)
			require.NoError(t, err, "%s, %s", name, value)
			assert.Zero(t, code, "%s, %s", name, value)
			assert.NotContains(t, warns, "undocumented API behaviour", "%s, %s", name, value)
			assert.Empty(t, reports, "%s, %s", name, value)
		}
		for _, ccy := range []string{`,"ccy":980`, `,"ccy":"980"`, `,"ccy":"UAH"`} {
			code, _, reports, err := tt.seen(t, ccy)
			require.NoError(t, err, "%s, %s", name, ccy)
			assert.Equal(t, currency.UAH, code, "%s, %s", name, ccy)
			assert.Empty(t, reports, "%s, %s", name, ccy)
		}
	}
}

// A value that is no code is an error, but where the currency is not needed a
// number outside 1 to 999 is no currency, and the report names the field.
func TestCurrency_notACode(t *testing.T) {
	for optional, calls := range map[bool]map[string]currencyOf{false: neededCurrencies(), true: optionalCurrencies()} {
		for name, tt := range calls {
			for ccy, got := range badCurrency {
				if optional && got == "integer" {
					code, _, reports, err := tt.seen(t, `,"ccy":`+ccy)
					require.NoError(t, err, "%s, %s", name, ccy)
					assert.Zero(t, code, "%s, %s", name, ccy)
					require.Len(t, reports, 1, "%s, %s", name, ccy)
					assert.Contains(t, reports[0], `"path":"`+tt.path+`"`, "%s, %s", name, ccy)

					continue
				}
				_, _, reports, err := tt.seen(t, `,"ccy":`+ccy)
				require.Error(t, err, "%s, %s", name, ccy)
				require.Len(t, reports, 1, "%s, %s", name, ccy)
				assert.Regexp(t, `"expected":\{"path":"`+regexp.QuoteMeta(tt.path)+`","type":"integer"\},"got":\{"type":"`+got+`"\}`,
					reports[0], "%s, %s", name, ccy)
			}
		}
	}
}

// The spec requires a ccy of the first three, but an answer to a payment needs
// only its id and status: an error would say that the payment may not be done.
// The ccy of a T2P payment is text and not required.
func TestCurrency_notNeededByTheCall(t *testing.T) {
	refund := invoice + `,"cancelList":[{"status":"success","amount":1`
	sync := func(ctx context.Context, c *Client) (*SyncPaymentResponse, error) {
		return c.SyncPayment(ctx, &SyncPaymentRequest{Amount: 1, Currency: 980, ApplePay: &ApplePayPayload{Exp: "0642"}})
	}
	for name, tt := range map[string]currencyOf{
		"PaymentDirect": {openInvoice, `}`, "", func(ctx context.Context, c *Client) (currency.Code, error) {
			out, err := c.PaymentDirect(ctx, &PaymentDirectRequest{Amount: 1, CardData: CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"}})
			if err != nil {
				return -1, err
			}

			return out.Currency, nil
		}},
		"WalletPayment": {openInvoice, `}`, "", func(ctx context.Context, c *Client) (currency.Code, error) {
			out, err := c.WalletPayment(ctx, &WalletPaymentRequest{CardToken: "a", Amount: 1, Currency: 980, InitiationKind: "merchant"})
			if err != nil {
				return -1, err
			}

			return out.Currency, nil
		}},
		"SyncPayment": {openInvoice, `}`, "", func(ctx context.Context, c *Client) (currency.Code, error) {
			out, err := sync(ctx, c)
			if err != nil {
				return -1, err
			}

			return out.Currency, nil
		}},
		"SyncPayment, refund": {refund, `}]}`, "", func(ctx context.Context, c *Client) (currency.Code, error) {
			out, err := sync(ctx, c)
			if err != nil || len(out.CancelList) != 1 {
				return -1, err
			}

			return out.CancelList[0].Currency, nil
		}},
		"T2PPaymentStatus": {`{"status":"success","amount":1`, `}`, "", func(ctx context.Context, c *Client) (currency.Code, error) {
			out, err := c.T2PPaymentStatus(ctx, "a")
			if err != nil {
				return -1, err
			}

			return out.Amount.Code, nil
		}},
	} {
		for value, ccy := range noCurrency {
			code, warns, reports, err := tt.seen(t, ccy)
			require.NoError(t, err, "%s, %s", name, value)
			assert.Zero(t, code, "%s, %s", name, value)
			assert.NotContains(t, warns, "undocumented API behaviour", "%s, %s", name, value)
			assert.Empty(t, reports, "%s, %s", name, value)
		}
	}
}

func TestCurrency_webhook(t *testing.T) {
	for value, ccy := range noCurrency {
		inv, reason := readWebhookEvent([]byte(openInvoice + ccy + `}`))
		assert.Nil(t, inv, value)
		assert.Equal(t, "ccy: missing", reason, value)

		inv, reason = readWebhookEvent([]byte(invoice + `,"cancelList":[{"status":"success","amount":1` + ccy + `}]}`))
		require.Empty(t, reason, value)
		require.Len(t, inv.CancelList, 1, value)
		assert.Zero(t, inv.CancelList[0].Currency, value)
	}
	_, reason := readWebhookEvent([]byte(`{"status":"success","amount":1,"ccy":""}`))
	assert.Equal(t, "invoiceId: missing", reason, "the first that is missing")

	for ccy, got := range map[string]string{
		`"zz"`: "a string", `true`: "a boolean", `-5`: "an integer out of range", `1000`: "an integer out of range", `"000"`: "a string", `3000000000`: "an integer out of range",
	} {
		want := "ccy: expected an integer, got " + got
		_, reason = readWebhookEvent([]byte(openInvoice + `,"ccy":` + ccy + `}`))
		assert.Equal(t, want, reason)
		_, reason = readWebhookEvent([]byte(invoice + `,"cancelList":[{"status":"success","amount":1,"ccy":` + ccy + `}]}`))
		assert.Equal(t, "cancelList[]."+want, reason)
	}
}

// ParseWebhook refuses a blank ccy of the invoice, as its callers may not
// check the currency. The other values that name none are left to them.
func TestCurrency_parseWebhook(t *testing.T) {
	for value, ccy := range noCurrency {
		inv, err := ParseWebhook([]byte(openInvoice + ccy + `}`))
		if value == "empty" || value == "blank" {
			require.ErrorContains(t, err, "ccy", value)
			assert.Nil(t, inv, value)
		} else {
			require.NoError(t, err, value)
			assert.Zero(t, inv.Currency, value)
		}

		inv, err = ParseWebhook([]byte(invoice + `,"cancelList":[{"status":"success","amount":1` + ccy + `}]}`))
		require.NoError(t, err, value)
		assert.Zero(t, inv.CancelList[0].Currency, value)
	}
	_, err := ParseWebhook([]byte(openInvoice + `,"CCY":""}`))
	require.Error(t, err)
}
