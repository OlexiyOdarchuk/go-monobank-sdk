package acquiring

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// What a merchant counts before the next refund comes whole with the answer of
// SyncPayment, or an error says what is missing, the same as that of
// InvoiceStatus (#707).
func TestSyncPayment_refunds(t *testing.T) {
	const (
		first = `{"status":"success","amount":1,"ccy":980,"extRef":"e1","rrn":"r1","approvalCode":"c1"}`
		third = `{"status":"processing","amount":3,"ccy":840,"extRef":"e3","rrn":"r3","approvalCode":"c3"}`
	)
	var out *InvoiceStatusResponse
	sync := func(ctx context.Context, c *Client) (err error) {
		out, err = c.SyncPayment(ctx, &SyncPaymentRequest{Amount: 1, Currency: 980, ApplePay: &ApplePayPayload{Exp: "0642"}})

		return err
	}
	status := func(ctx context.Context, c *Client) (err error) {
		out, err = c.InvoiceStatus(ctx, "a")

		return err
	}
	refs := func() (refs []string) {
		for _, r := range out.CancelList {
			refs = append(refs, r.ExtRef+" "+r.RRN+" "+r.ApprovalCode)
		}

		return refs
	}

	for name, body := range map[string]string{
		"as documented": invoice + `,"cancelList":[` + first + `,{"status":"failure","amount":2,"ccy":1000,"extRef":"e2","rrn":"r2","approvalCode":"c2"},` + third + `]}`,
		"other case":    invoice + `,"CANCELLIST":[` + first + `,{"status":"failure","amount":2,"CCY":-1,"extRef":"e2","rrn":"r2","approvalCode":"c2"},` + third + `]}`,
	} {
		_, reports, err := seen(t, body, sync)
		require.NoError(t, err, name)
		assert.Equal(t, []string{"e1 r1 c1", "e2 r2 c2", "e3 r3 c3"}, refs(), name)
		odd := out.CancelList[1]
		assert.EqualValues(t, 0, odd.Currency, name)
		assert.EqualValues(t, 2, odd.Amount.Minor, name)
		assert.Equal(t, StatusFailure, odd.Status, name)
		assert.EqualValues(t, 840, out.CancelList[2].Currency, name)
		require.Len(t, reports, 1, name)
		assert.Contains(t, reports[0], `cancelList[].ccy`, name)
	}

	for entry, field := range map[string]string{
		`{"status":"success","amount":2,"ccy":"1000","extRef":"e2"}`:         "ccy",
		`{"status":"success","amount":"x","ccy":980,"extRef":"e2"}`:          "amount",
		`{"amount":2,"ccy":980,"extRef":"e2"}`:                               "status",
		`{"status":"success","amount":2,"amount":3,"ccy":980,"extRef":"e2"}`: "amount",
		`{"status":"success","amount":2,"ccy":980,"extRef":"e2","CCY":1000}`: "ccy",
		`null`: "",
	} {
		body := invoice + `,"cancelList":[` + first + `,` + entry + `,` + third + `]}`
		_, wantReports, want := seen(t, body, status)
		require.Error(t, want, entry)
		_, reports, err := seen(t, body, sync)
		require.ErrorContains(t, err, want.Error(), entry)
		assert.Contains(t, err.Error(), "cancelList[1]", entry)
		assert.Contains(t, err.Error(), field, entry)
		assert.Len(t, reports, len(wantReports), entry)
		_, isRow := errors.AsType[*monobank.RowError](err)
		assert.False(t, isRow, entry)
		assert.True(t, monobank.MayHaveBeenDone(err), entry)
		assert.Equal(t, "a", out.InvoiceID, entry)
		assert.Equal(t, []string{"e1 r1 c1", "e3 r3 c3"}, refs(), entry)
	}

	// No refund at all can be read.
	_, _, err := seen(t, invoice+`,"cancelList":7}`, sync)
	require.ErrorContains(t, err, "cancelList")
	assert.True(t, monobank.MayHaveBeenDone(err))
	assert.Equal(t, "a", out.InvoiceID)

	// Beside a refusal the result comes too, and what it lacks is said.
	_, _, err = seen(t, invoice+`,"errorDescription":"no","cancelList":[`+first+`,5,`+third+`]}`, sync)
	var refused *monobank.APIError
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, err.Error(), "cancelList[1]")
	assert.True(t, monobank.MayHaveBeenDone(err))
	assert.Equal(t, []string{"e1 r1 c1", "e3 r3 c3"}, refs())
}

// A ccy that the answer of a call does not have is a new field, and nothing else.
func TestUndocumented_currencyOfAnotherAnswer(t *testing.T) {
	for name, tt := range map[string]struct {
		body string
		call func(context.Context, *Client) error
	}{
		"Receipt": {`{"file":"YQ==","ccy":1000}`, func(ctx context.Context, c *Client) error {
			_, err := c.Receipt(ctx, "a", "")

			return err
		}},
		"Terminals": {`{"list":[],"ccy":1000,"cancelList":[{"ccy":1000}]}`, func(ctx context.Context, c *Client) error {
			_, err := c.Terminals(ctx)

			return err
		}},
	} {
		_, reports, err := seen(t, tt.body, tt.call)
		require.NoError(t, err, name)
		assert.NotEmpty(t, reports, name)
		for _, r := range reports {
			assert.Contains(t, r, "new-field", name)
		}
	}
}

// An error of another field does not hide that a refund is missing (#711).
func TestInvoice_lostRefundBesideAnotherError(t *testing.T) {
	const (
		good  = `{"status":"success","amount":1,"ccy":980,"extRef":"e1"}`
		lost  = `"cancelList":[` + good + `,5]`
		entry = "cancelList[1]"
		twice = `field "cancelList" is repeated`
	)
	for body, tt := range map[string]struct {
		texts  []string
		status bool // InvoiceStatus gives a result too
	}{
		`{"invoiceId":"a","amount":1,"ccy":980,` + lost + `}`:                                                  {[]string{"no status", entry}, true},
		`{"invoiceId":"a","status":"success","amount":1,"ccy":980,"finalAmount":"x",` + lost + `}`:             {[]string{entry}, true},
		`{"invoiceId":"a","status":"success","amount":1,"amount":1,"ccy":980,` + lost + `}`:                    {[]string{`field "amount" is repeated`, entry}, false},
		`{"invoiceId":"a","status":"success","amount":1,"amount":1,"ccy":980,"cancelList":[],"CancelList":[]}`: {[]string{`field "amount" is repeated`, twice}, false},
		`{"invoiceId":"a","status":"success","amount":1,"ccy":980,"cancelList":[],"cancelList":[]}`:            {[]string{twice}, false},
		`{"invoiceId":"a","status":"success","amount":1,"ccy":980,` + lost + `,"x":`:                           {[]string{"decode response", entry}, false},
		`{"invoiceId":"a","status":"success","errorDescription":"declined",` + lost + `}`:                      {[]string{"declined", entry}, false},
		`{"invoiceId":"a","status":"success","errorDescription":"declined","cancelList":[],"cancelList":[]}`:   {[]string{"declined", twice}, false},
		`{"status":"success","errCode":"Q7",` + lost + `}`:                                                     {[]string{"Q7", entry}, true},
		`{"status":"success","errCode":"Q7","cancelList":[],"CANCELLIST":[]}`:                                  {[]string{"Q7", twice}, true},
	} {
		var out *InvoiceStatusResponse
		check := func(err error, texts []string) {
			t.Helper()
			for _, text := range texts {
				require.ErrorContains(t, err, text, body)
				assert.Equal(t, 1, strings.Count(err.Error(), text), "%s: %v", body, err)
			}
			_, isRow := errors.AsType[*monobank.RowError](err)
			assert.False(t, isRow, body)
			if strings.Contains(body, "Q7") {
				assert.Equal(t, ErrCode("Q7"), Code(err), body)
			}
		}
		_, _, err := seen(t, body, func(ctx context.Context, c *Client) (err error) {
			out, err = c.SyncPayment(ctx, &SyncPaymentRequest{Amount: 1, Currency: 980, ApplePay: &ApplePayPayload{Exp: "0642"}})

			return err
		})
		check(err, tt.texts)
		assert.True(t, monobank.MayHaveBeenDone(err), body)
		require.NotNil(t, out, body)
		if strings.Contains(body, lost) {
			assert.Len(t, out.CancelList, 1, body)
		}

		_, _, err = seen(t, body, func(ctx context.Context, c *Client) (err error) {
			out, err = c.InvoiceStatus(ctx, "a")

			return err
		})
		if !tt.status {
			require.Error(t, err, body)
			assert.Nil(t, out, body)

			continue
		}
		check(err, tt.texts)
		require.NotNil(t, out, body)
	}
}
