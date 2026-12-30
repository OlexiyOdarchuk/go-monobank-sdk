package installment_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// The expected values below are from the published spec:
//
//	OrderDataRequest
//	  .order_id  required, format uuid
//	  .invoice   optional
//	OrderDataRequestInvoice.number  optional, minLength 1
//
// An empty number is not set: it is left out of the request, so an invoice
// may have only a date. The SDK's own rule: whitespace only is not an id nor
// a number. That an order_id is a UUID is left to the bank.

const wantNumberError = "installment: invalid invoice: invoice.number is only whitespace"

// validLetter has the examples of the spec.
func validLetter() *installment.OrderDataRequest {
	return &installment.OrderDataRequest{
		OrderID: testUUID,
		Invoice: &installment.OrderDataRequestInvoice{Number: "INV-002334", Date: "2024-01-23"},
	}
}

type letterCall func(*installment.Client, context.Context, *installment.OrderDataRequest) error

func eachLetterCall(t *testing.T, check func(*testing.T, letterCall)) {
	t.Helper()
	for name, call := range map[string]letterCall{
		"GuaranteeLetterPDF": func(c *installment.Client, ctx context.Context, in *installment.OrderDataRequest) error {
			return errOf(c.GuaranteeLetterPDF(ctx, in))
		},
		"GuaranteeLetterData": func(c *installment.Client, ctx context.Context, in *installment.OrderDataRequest) error {
			return errOf(c.GuaranteeLetterData(ctx, in))
		},
		"GuaranteeLetterDataV2": func(c *installment.Client, ctx context.Context, in *installment.OrderDataRequest) error {
			return errOf(c.GuaranteeLetterDataV2(ctx, in))
		},
	} {
		t.Run(name, func(t *testing.T) { check(t, call) })
	}
}

func sendLetter(t *testing.T, call letterCall, in *installment.OrderDataRequest) ([][]byte, error) {
	t.Helper()

	return send(t, func(c *installment.Client) error { return call(c, t.Context(), in) })
}

func requireLetterRefused(t *testing.T, call letterCall, in *installment.OrderDataRequest, want error, text string) {
	t.Helper()
	sent, err := sendLetter(t, call, in)
	require.ErrorIs(t, err, want)
	require.EqualError(t, err, text)
	require.Empty(t, sent, "a refused request is not sent")
}

// requireLetterSent does not check the answer of the fake server, only what
// it got.
func requireLetterSent(t *testing.T, call letterCall, in *installment.OrderDataRequest) {
	t.Helper()
	want, err := json.Marshal(in)
	require.NoError(t, err)
	sent, err := sendLetter(t, call, in)
	require.NotErrorIs(t, err, installment.ErrEmptyOrderID)
	require.NotErrorIs(t, err, installment.ErrInvalidInvoice)
	require.Len(t, sent, 1)
	require.JSONEq(t, string(want), string(sent[0]))
}

func TestGuaranteeLetter_blankOrderID(t *testing.T) {
	eachLetterCall(t, func(t *testing.T, call letterCall) {
		in := validLetter()
		for _, id := range blanksAnd("") {
			in.OrderID = id
			requireLetterRefused(t, call, in, installment.ErrEmptyOrderID, "installment: order ID is empty")
		}
		for _, id := range acceptedIDs {
			in.OrderID = id
			requireLetterSent(t, call, in)
		}
	})
}

func TestGuaranteeLetter_blankInvoiceNumber(t *testing.T) {
	eachLetterCall(t, func(t *testing.T, call letterCall) {
		in := validLetter()
		for _, number := range blanksAnd() {
			in.Invoice.Number = number
			requireLetterRefused(t, call, in, installment.ErrInvalidInvoice, wantNumberError)
		}
		for _, number := range acceptedIDs {
			in.Invoice.Number = number
			requireLetterSent(t, call, in)
		}
	})
}

// Every field of the invoice is optional, and so is the invoice.
func TestGuaranteeLetter_validRequests(t *testing.T) {
	for name, tc := range map[string]struct {
		invoice *installment.OrderDataRequestInvoice
		want    string
	}{
		"no invoice": {nil, `{"order_id":"` + testUUID + `"}`},
		"empty invoice": {
			&installment.OrderDataRequestInvoice{}, `{"order_id":"` + testUUID + `","invoice":{}}`,
		},
		"date only": {
			&installment.OrderDataRequestInvoice{Date: "2024-01-23"},
			`{"order_id":"` + testUUID + `","invoice":{"date":"2024-01-23"}}`,
		},
		"number only": {
			&installment.OrderDataRequestInvoice{Number: "INV-002334"},
			`{"order_id":"` + testUUID + `","invoice":{"number":"INV-002334"}}`,
		},
		"both": {
			validLetter().Invoice,
			`{"order_id":"` + testUUID + `","invoice":{"number":"INV-002334","date":"2024-01-23"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			eachLetterCall(t, func(t *testing.T, call letterCall) {
				in := &installment.OrderDataRequest{OrderID: testUUID, Invoice: tc.invoice}
				requireLetterSent(t, call, in)
				sent, _ := sendLetter(t, call, in)
				require.Len(t, sent, 1)
				require.JSONEq(t, tc.want, string(sent[0]))
			})
		})
	}
}

// The godoc of the three calls promises this order. Every field is wrong at
// first, and they are put right one at a time.
func TestGuaranteeLetter_checkOrder(t *testing.T) {
	eachLetterCall(t, func(t *testing.T, call letterCall) {
		requireLetterRefused(t, call, nil, installment.ErrNilRequest, installment.ErrNilRequest.Error())
		in := &installment.OrderDataRequest{Invoice: &installment.OrderDataRequestInvoice{Number: " "}}
		requireLetterRefused(t, call, in, installment.ErrEmptyOrderID, "installment: order ID is empty")
		in.OrderID = "o"
		requireLetterRefused(t, call, in, installment.ErrInvalidInvoice, wantNumberError)
		in.Invoice.Number = "1"
		requireLetterSent(t, call, in)
	})
}

func TestGuaranteeLetterInvoiceDate(t *testing.T) {
	eachLetterCall(t, func(t *testing.T, call letterCall) {
		in := validLetter()
		for _, date := range []string{" ", "2025-02-29", "2024-2-01", "2024-01-23T00:00:00Z", "PRIVATE"} {
			in.Invoice.Date = date
			requireLetterRefused(t, call, in, installment.ErrInvalidInvoice, "installment: invalid invoice: invoice.date must be a date in the form YYYY-MM-DD")
		}
		in.Invoice.Number = " "
		requireLetterRefused(t, call, in, installment.ErrInvalidInvoice, wantNumberError)
		in.Invoice.Number = ""
		in.Invoice.Date = "2024-02-29"
		requireLetterSent(t, call, in)
	})
}
