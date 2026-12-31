package acquiring_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// asksFor is what a method of the package asks about, and what is compared with
// the same id in the answer.
type asksFor struct {
	// id is its name in the answer, "" if the method asks about nothing that the
	// bank has already.
	id string
	// good is an answer that the call can use, without the id.
	good string
	// promised: the spec requires the id, so an answer without it is an error too.
	promised bool
	// rows are the lists whose rows are looked at too.
	rows []string
	// write: the error has to say that the operation may have been done.
	write bool
	// secret: neither of the two ids is in the error.
	secret bool
	call   func(ctx context.Context, c *acquiring.Client, id string) error
}

// asks is every method of [acquiring.API] and PollInvoice with the id it
// compares.
func asks() map[string]asksFor {
	const (
		paid = `"status":"success","amount":4200,"ccy":980`
		none = `"x":1`
	)
	from := time.Unix(statementFrom, 0)

	return map[string]asksFor{
		"InvoiceStatus": {id: "invoiceId", promised: true, good: paid, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingOr(c.InvoiceStatus(ctx, id))
		}},
		"PollInvoice": {id: "invoiceId", promised: true, good: paid, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingOr(c.PollInvoice(ctx, id, acquiring.PollOptions{}))
		}},
		"CancelInvoice": {id: "invoiceId", good: paid, write: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return errOf(c.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: id}))
		}},
		"CancelInvoicePartial": {id: "invoiceId", good: paid, write: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return errOf(c.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{InvoiceID: id, Amount: 1}))
		}},
		"FinalizeInvoice": {id: "invoiceId", good: paid, write: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return errOf(c.FinalizeInvoice(ctx, &acquiring.FinalizeRequest{InvoiceID: id, Amount: 1}))
		}},
		"FinalizeInvoicePartial": {id: "invoiceId", good: paid, write: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return errOf(c.FinalizeInvoicePartial(ctx, &acquiring.PartialFinalizeRequest{InvoiceID: id, Amount: 1}))
		}},
		"RemoveInvoice": {id: "invoiceId", good: none, write: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return c.RemoveInvoice(ctx, id)
		}},
		"Receipt": {id: "invoiceId", good: `"file":"cGRm"`, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingOr(c.Receipt(ctx, id, ""))
		}},
		"FiscalChecks": {id: "invoiceId", good: `"checks":[]`, rows: []string{"checks"}, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingIn(c.FiscalChecks(ctx, id))
		}},
		"QRDetails": {id: "qrId", good: `"shortQrId":"OBJE"`, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingOr(c.QRDetails(ctx, id))
		}},
		"QRResetAmount": {id: "qrId", good: none, write: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return c.QRResetAmount(ctx, id)
		}},
		"Wallet": {id: "walletId", good: `"wallet":[]`, rows: []string{"wallet"}, secret: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingIn(c.Wallet(ctx, id))
		}},
		"DeleteCard": {id: "cardToken", good: none, write: true, secret: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return c.DeleteCard(ctx, id)
		}},
		"SubscriptionStatus": {id: "subscriptionId", promised: true, good: `"status":"active","amount":4200,"ccy":980`, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingOr(c.SubscriptionStatus(ctx, id))
		}},
		"SubscriptionEdit": {id: "subscriptionId", good: none, write: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{SubscriptionID: id, Action: acquiring.SubscriptionCancel})
		}},
		"SubscriptionRemove": {id: "subscriptionId", good: none, write: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return c.SubscriptionRemove(ctx, id)
		}},
		"SubscriptionPayments": {id: "subscriptionId", good: `"payments":[]`, rows: []string{"payments"}, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingOr(c.SubscriptionPayments(ctx, acquiring.SubscriptionPaymentsOptions{SubscriptionID: id, DateFrom: from}))
		}},
		"MonoPayKeyDelete": {id: "keyId", good: none, write: true, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return c.MonoPayKeyDelete(ctx, id)
		}},
		"SplitReceiverByID": {id: "id", promised: true, good: `"status":"active"`, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingOr(c.SplitReceiverByID(ctx, id))
		}},
		"T2PPaymentStatus": {id: "externalPaymentId", good: `"status":"success"`, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingOr(c.T2PPaymentStatus(ctx, id))
		}},
		"POSTransactionCancelStatus": {id: "cancelRef", good: `"status":"new"`, call: func(ctx context.Context, c *acquiring.Client, id string) error {
			return nothingOr(c.POSTransactionCancelStatus(ctx, id))
		}},

		// These make something new: the id in the answer is the first one seen of it.
		"CreateInvoice": {}, "PaymentDirect": {}, "SyncPayment": {}, "WalletPayment": {},
		"SubscriptionCreate": {}, "MonoPayKeyImport": {},
		// The spec has no RRN in the answer: one there could be the refund's own.
		"POSTransactionCancel": {}, "POSTransactionCancelWithResponse": {},
		// These name nothing: they are about the merchant or about all there is.
		"MerchantDetails": {}, "Employees": {}, "PubKey": {}, "Submerchants": {}, "Statement": {}, "QRList": {},
		"SubscriptionList": {}, "MonoPayKeyList": {}, "SplitReceivers": {}, "Terminals": {},
	}
}

var errSomething = errors.New("the answer came with the error")

// nothingOr is err, which must come without the answer: it is about something else.
func nothingOr[T any](out *T, err error) error {
	if err != nil && out != nil {
		return fmt.Errorf("%w: %w", errSomething, err)
	}

	return err
}

// nothingIn is [nothingOr] for a list.
func nothingIn[T any](out []T, err error) error {
	if err != nil && out != nil {
		return fmt.Errorf("%w: %w", errSomething, err)
	}

	return err
}

func TestAnswers_aboutAnotherObject(t *testing.T) {
	table := asks()
	for m := range reflect.TypeFor[acquiring.API]().Methods() {
		assert.Contains(t, table, m.Name)
	}
	for name, a := range table {
		if a.id == "" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			// answer is the answer with raw as the id.
			answer := func(raw string) string { return `{"` + a.id + `":` + raw + `,` + a.good + `}` }
			refused := func(body, asked, came string) {
				t.Helper()
				err := a.call(t.Context(), answering(body), asked)
				require.Error(t, err, body)
				require.NotErrorIs(t, err, errSomething, body)
				require.ErrorIs(t, err, monobank.ErrEmptyResponse, body)
				_, isRefusal := acquiring.AsAPIError(err)
				assert.False(t, isRefusal, body)
				assert.ErrorContains(t, err, a.id)
				if a.secret {
					assert.NotContains(t, err.Error(), asked)
					assert.NotContains(t, err.Error(), came)
				} else {
					assert.ErrorContains(t, err, asked)
					assert.ErrorContains(t, err, came)
				}
				assert.Equal(t, a.write, strings.Contains(err.Error(), mayHaveBeenDone), err)
			}

			require.NoError(t, a.call(t.Context(), answering(answer(`"Mine-1"`)), "Mine-1"))
			refused(answer(`"other-2"`), "Mine-1", "other-2")
			// The comparison is exact.
			refused(answer(`"mine-1"`), "Mine-1", "mine-1")
			refused(answer(`"Mine-1 "`), "Mine-1", "Mine-1")
			refused(answer(`42`), "Mine-1", "42")
			// Of an answer that is about something else the rest does not matter.
			refused(`{"`+a.id+`":"other-2"}`, "Mine-1", "other-2")
			for _, list := range a.rows {
				refused(`{"`+list+`":[{"`+a.id+`":"Mine-1"},{"`+a.id+`":"other-2"}]}`, "Mine-1", "other-2")
			}
			for _, body := range []string{answer(`null`), answer(`""`), answer(`" "`), `{` + a.good + `}`} {
				err := a.call(t.Context(), answering(body), "Mine-1")
				if a.promised {
					require.ErrorContains(t, err, "the answer has no "+a.id, body)
				} else {
					require.NoError(t, err, body)
				}
			}
		})
	}
}

// iOS writes a UUID in upper case, and the id of a T2P payment is often one.
// Every other text is compared as it is, and so is a UUID in any other method.
func TestT2PPaymentStatus_letterCaseOfAUUID(t *testing.T) {
	const lower, upper = "3f2504e0-4f89-41d3-9a0c-0305e82c3301", "3F2504E0-4F89-41D3-9A0C-0305E82C3301"
	for _, tc := range []struct {
		asked, came string
		same        bool
	}{
		{upper, lower, true},
		{lower, upper, true},
		{lower, "3f2504E0-4f89-41d3-9A0C-0305e82c3301", true},
		{lower, "3f2504e0-4f89-41d3-9a0c-0305e82c3302", false},
		{"3f2504e04f8941d39a0c0305e82c3301", "3F2504E04F8941D39A0C0305E82C3301", false},
		{"{" + lower + "}", "{" + upper + "}", false},
		{lower, "3F2504E04F8941D39A0C0305E82C3301", false},
		{lower[:35] + "g", upper[:35] + "G", false},
		{"3f2504e0-4f89-41d3-9a0c0-305e82c3301", "3F2504E0-4F89-41D3-9A0C0-305E82C3301", false},
		{"3f2504e0a4f89-41d3-9a0c-0305e82c3301", "3F2504E0A4F89-41D3-9A0C-0305E82C3301", false},
		{"Order-1", "order-1", false},
	} {
		_, err := answering(`{"externalPaymentId":"`+tc.came+`","status":"success"}`).T2PPaymentStatus(t.Context(), tc.asked)
		if tc.same {
			require.NoError(t, err, tc)
		} else {
			require.ErrorIs(t, err, monobank.ErrEmptyResponse, tc)
		}
	}
	_, err := answering(`{"invoiceId":"`+upper+`","status":"success","amount":1,"ccy":980}`).InvoiceStatus(t.Context(), lower)
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
}

// The key is deleted by the id that stands in result where the bank gives one.
func TestMonoPayKeyDelete_anotherKeyInResult(t *testing.T) {
	require.NoError(t, answering(`{"result":{"keyId":"k-1"}}`).MonoPayKeyDelete(t.Context(), "k-1"))
	require.NoError(t, answering(`{"result":"ok"}`).MonoPayKeyDelete(t.Context(), "k-1"))
	err := answering(`{"result":{"keyId":"k-2"}}`).MonoPayKeyDelete(t.Context(), "k-1")
	require.ErrorContains(t, err, "k-2")
	assert.ErrorContains(t, err, mayHaveBeenDone)
	// A list may be the keys that are left.
	require.NoError(t, answering(`{"result":[{"keyId":"k-2"}]}`).MonoPayKeyDelete(t.Context(), "k-1"))
}

func TestPOSTransactionCancel_theRRNOfTheAnswerIsNotCompared(t *testing.T) {
	in := &acquiring.POSTransactionCancelRequest{RRN: "rrn-1", Amount: 1}
	c := answering(`{"rrn":"rrn-2","status":"ok"}`)
	require.NoError(t, c.POSTransactionCancel(t.Context(), in))
	out, err := c.POSTransactionCancelWithResponse(t.Context(), in)
	require.NoError(t, err)
	assert.EqualValues(t, "ok", out.Status)
	// Nothing at all is compared, not even under a name that is empty.
	require.NoError(t, answering(`{"":"rrn-2"}`).POSTransactionCancel(t.Context(), in))
	// An answer that cannot be used still names the refund.
	assert.ErrorContains(t, answering(`<html>`).POSTransactionCancel(t.Context(), in), "(rrn-1) "+mayHaveBeenDone)
}

// A count of 0 says that there is nothing, so the list is not needed to say it.
func TestLists_absentBesideACountOfZero(t *testing.T) {
	from := time.Unix(statementFrom, 0)
	for name, call := range map[string]func(*acquiring.Client) (int, error){
		"list": func(c *acquiring.Client) (int, error) {
			out, err := c.SubscriptionList(t.Context(), acquiring.SubscriptionListOptions{DateFrom: from})
			if err != nil {
				return 0, err
			}

			return len(out.List), nil
		},
		"payments": func(c *acquiring.Client) (int, error) {
			out, err := c.SubscriptionPayments(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: from})
			if err != nil {
				return 0, err
			}

			return len(out.Payments), nil
		},
	} {
		n, err := call(answering(`{"pagination":{"totalItems":0,"itemsPerPage":20,"currentPage":1,"totalPages":0}}`))
		require.NoError(t, err, name)
		assert.Zero(t, n, name)
		for _, pagination := range []string{
			`{"totalItems":1}`, `{"totalItems":-1}`, `{"totalItems":null}`, `{"totalItems":"0"}`, `{"totalPages":0}`, `{}`, `null`, `[]`, `0`,
		} {
			_, err := call(answering(`{"pagination":` + pagination + `}`))
			require.ErrorIs(t, err, monobank.ErrEmptyResponse, name+pagination)
			assert.ErrorContains(t, err, "the answer has no "+name, pagination)
		}
	}
	rows := 0
	for _, err := range answering(`{"pagination":{"totalItems":0,"itemsPerPage":20,"currentPage":1,"totalPages":0}}`).
		SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: from}) {
		require.NoError(t, err)
		rows++
	}
	assert.Zero(t, rows)
}

// The code tells why the payment of the other invoice failed, not why this call did.
func TestInvoiceStatus_anotherInvoiceThatFailed(t *testing.T) {
	_, err := answering(`{"invoiceId":"p2_other","status":"failure","errCode":"59","amount":1,"ccy":980}`).
		InvoiceStatus(t.Context(), "p2_x")
	require.ErrorContains(t, err, "p2_other")
	assert.NotContains(t, err.Error(), "59")
}

// Of an answer with a page of the walk the caller gets nothing either.
func TestSubscriptionPaymentsAll_anotherSubscription(t *testing.T) {
	c := answering(`{"payments":[{"subscriptionId":"s-2","status":"success","amount":1,"ccy":980}],"pagination":{"totalPages":3}}`)
	n := 0
	for row, err := range c.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{
		SubscriptionID: "s-1", DateFrom: time.Unix(statementFrom, 0),
	}) {
		n++
		require.ErrorContains(t, err, "s-2")
		assert.Zero(t, row)
	}
	assert.Equal(t, 1, n)
}

// With an email the letter may be gone, whatever the answer is about.
func TestReceipt_anotherInvoiceWithAnEmail(t *testing.T) {
	out, err := answering(`{"invoiceId":"p2_other","file":"cGRm"}`).Receipt(t.Context(), "p2_x", "a@example.test")
	require.ErrorContains(t, err, "p2_other")
	assert.ErrorContains(t, err, "the letter may have been sent")
	assert.True(t, monobank.MayHaveBeenDone(err))
	assert.Nil(t, out)
}

// A wallet id that was not given is compared with nothing.
func TestWallet_noIDAskedFor(t *testing.T) {
	_, err := answering(`{"walletId":"w","wallet":[]}`).Wallet(t.Context(), "")
	require.NoError(t, err)
}

// The text stays on one line whatever the bank sent.
func TestAnswers_anotherIDIsEscaped(t *testing.T) {
	_, err := answering(`{"invoiceId":"a\nb"}`).InvoiceStatus(t.Context(), "p2_x")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "\n")
}

// Every list but the one of the terminals has to be there. null is an empty list.
func TestLists_haveToBeThere(t *testing.T) {
	from := time.Unix(statementFrom, 0)
	for name, list := range map[string]struct {
		field string
		call  func(ctx context.Context, c *acquiring.Client) error
	}{
		"Statement": {"list", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.Statement(ctx, from, time.Time{}, ""))
		}},
		"SubscriptionList": {"list", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SubscriptionList(ctx, acquiring.SubscriptionListOptions{DateFrom: from}))
		}},
		"SubscriptionPayments": {"payments", func(ctx context.Context, c *acquiring.Client) error {
			return errOf(c.SubscriptionPayments(ctx, acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: from}))
		}},
		"Wallet":         {"wallet", func(ctx context.Context, c *acquiring.Client) error { return errOf(c.Wallet(ctx, "w")) }},
		"QRList":         {"list", func(ctx context.Context, c *acquiring.Client) error { return errOf(c.QRList(ctx)) }},
		"Submerchants":   {"list", func(ctx context.Context, c *acquiring.Client) error { return errOf(c.Submerchants(ctx)) }},
		"Employees":      {"list", func(ctx context.Context, c *acquiring.Client) error { return errOf(c.Employees(ctx)) }}, //nolint:staticcheck // deprecated, but still a list
		"SplitReceivers": {"list", func(ctx context.Context, c *acquiring.Client) error { return errOf(c.SplitReceivers(ctx)) }},
		"FiscalChecks":   {"checks", func(ctx context.Context, c *acquiring.Client) error { return errOf(c.FiscalChecks(ctx, "i")) }},
		"MonoPayKeyList": {"result", func(ctx context.Context, c *acquiring.Client) error { return errOf(c.MonoPayKeyList(ctx)) }},
	} {
		for _, body := range []string{`{}`, `{"message":"maintenance"}`} {
			err := list.call(t.Context(), answering(body))
			require.ErrorIs(t, err, monobank.ErrEmptyResponse, name)
			assert.ErrorContains(t, err, "the answer has no "+list.field, name)
			assert.NotContains(t, err.Error(), "maintenance", name)
		}
		for _, raw := range []string{`null`, `[]`} {
			require.NoError(t, list.call(t.Context(), answering(`{"`+list.field+`":`+raw+`}`)), name+raw)
		}
	}
	// The docs say that this one may be missing if there is no terminal.
	for _, body := range []string{`{}`, `{"list":null}`, `{"list":[]}`} {
		out, err := answering(body).Terminals(t.Context())
		require.NoError(t, err, body)
		assert.Empty(t, out)
	}
}
