//go:build integration

// Package acquiring integration tests hit the real api.monobank.ua.
// They are excluded from the default `go test ./...` run; enable with:
//
//	MONO_ACQUIRING_TOKEN=xxx go test -tags=integration -run Integration ./acquiring/...
//
// Every test skips when its inputs are absent, so the suite is a green
// no-op until someone supplies credentials. CI runs it weekly — see
// .github/workflows/integration.yaml.
//
// With a production token the suite is read-only by default. The two
// tests that move money need MONO_ALLOW_REFUND on top of the token:
// [TestIntegration_POSTransactionCancel], which also wants an RRN the
// operator chose and will never pick one itself, and
// [TestIntegrationReceipt], which waits for the operator to pay a small
// invoice and refunds it.
//
// [TestIntegration_TestMode] is the one test on a test token. It reads
// MONO_ACQUIRING_TEST_TOKEN, takes no money and never touches split.
package acquiring_test

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// refundOptIn is the value MONO_ALLOW_REFUND must carry before a live
// refund is attempted. A long, deliberate string rather than "1": this
// switch spends real money and should never be flipped by accident.
const refundOptIn = "yes-refund-real-money"

func envOrSkip(t *testing.T, key string) string {
	t.Helper()
	v := os.Getenv(key)
	if v == "" {
		t.Skipf("%s is not set", key)
	}
	return v
}

func liveClient(t *testing.T) *acquiring.Client {
	t.Helper()
	cli := acquiring.New(envOrSkip(t, "MONO_ACQUIRING_TOKEN"))
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func liveContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// The cheapest proof that the token and the transport work at all —
// run this first when the rest of the file starts failing.
func TestIntegration_MerchantDetails(t *testing.T) {
	out, err := liveClient(t).MerchantDetails(liveContext(t))
	require.NoError(t, err, "live /api/merchant/details call must succeed")
	assert.NotEmpty(t, out.MerchantID, "merchant id must come back")
}

// Terminals is read-only and costs nothing; an empty list is a valid
// answer for a merchant without tap-to-pay.
func TestIntegration_Terminals(t *testing.T) {
	list, err := liveClient(t).Terminals(liveContext(t))
	require.NoError(t, err, "live /api/merchant/t2p/terminal/list call must succeed")
	for _, term := range list {
		assert.NotEmpty(t, term.Terminal, "every terminal must carry its id")
	}
}

// The SDK's T2PPaymentStatusResponse is modelled on the documented
// webhook payload, because monobank publishes no machine-readable
// schema for this endpoint. This test is what closes that gap: set
// MONO_T2P_EXTERNAL_PAYMENT_ID to a payment from the last 90 days and
// it reports which documented fields the bank actually sends.
func TestIntegration_T2PPaymentStatus(t *testing.T) {
	id := envOrSkip(t, "MONO_T2P_EXTERNAL_PAYMENT_ID")

	out, err := liveClient(t).T2PPaymentStatus(liveContext(t), id)
	require.NoError(t, err, "live T2P status call must succeed")
	assert.True(t, id == out.ExternalPaymentID, "the id must echo back")
	assert.NotEmpty(t, out.Status, "status is the point of the call")

	// Not assertions: the fields below are carried over from the
	// callback table and this is the only place we learn whether the
	// bank really sends them. Read the log, then tighten the godoc. Only
	// whether a field is set: the payment is somebody's.
	t.Logf("set: bank=%t terminal=%t paymentType=%t ccy=%t internalPaymentId=%t "+
		"transactionId=%t dataTime=%t responseCode=%t errorMessage=%t",
		out.Bank != "", out.Terminal != "", out.PaymentType != "", out.Currency != "",
		out.InternalPaymentID != "", out.TransactionID != "", out.DataTime != "",
		out.ResponseCode != "", out.ErrorMessage != "")
	t.Logf("set, may come later: maskedPan=%t cardMask=%t approvalCode=%t "+
		"rrn=%t countryCard=%t", out.MaskedPan != "", out.CardMask != "",
		out.ApprovalCode != "", out.RRN != "", out.CountryCard != "")
}

// An id the bank has never seen must map onto ErrNotFound rather than
// a bare 4xx — cheap to check and it needs no real payment.
func TestIntegration_T2PPaymentStatus_unknownID(t *testing.T) {
	_, err := liveClient(t).T2PPaymentStatus(liveContext(t),
		"sdk-integration-probe-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	require.Error(t, err, "an unknown externalPaymentId must not succeed")
	assert.True(t, acquiring.IsNotFound(err) || acquiring.IsBadRequest(err),
		"unknown id should map to a typed 404/400, got %v", err)
}

// liveBasket is one line of 1 UAH without a split receiver. A test token
// that has ever used split accepts only invoices with a basket.
func liveBasket(t *testing.T) []acquiring.BasketItem {
	t.Helper()
	items, err := acquiring.NewBasket().AddItem("go-monobank-sdk test", "sdk-test", 1, 100).Build(100)
	require.NoError(t, err)

	return items
}

// An invoice on a test token, created, read back and removed. Nobody
// pays it. No split call belongs here: one can change the token for good.
func TestIntegration_TestMode(t *testing.T) {
	cli := acquiring.New(envOrSkip(t, "MONO_ACQUIRING_TEST_TOKEN"), acquiring.WithMode(acquiring.ModeTest))
	t.Cleanup(func() { _ = cli.Close() })
	ctx := liveContext(t)

	_, err := cli.MerchantDetails(ctx)
	require.NoError(t, err, "live /api/merchant/details call must succeed on a test token")

	inv, err := cli.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
		Amount:           100,
		Validity:         600,
		MerchantPaymInfo: &acquiring.MerchantPaymInfo{BasketOrder: liveBasket(t)},
	})
	require.NoError(t, err, "live invoice create must succeed on a test token")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		assert.NoError(t, cli.RemoveInvoice(ctx, inv.InvoiceID), "the unpaid invoice must be removed")
	})

	out, err := cli.InvoiceStatus(ctx, inv.InvoiceID)
	require.NoError(t, err, "live invoice status call must succeed on a test token")
	assert.Equal(t, acquiring.InvoiceCreated, out.Status)
}

// TestIntegrationReceipt TAKES A REAL PAYMENT of 1 UAH and refunds it:
// the receipt endpoint does not work with a test token. The test prints
// a payment page and waits for the operator to pay it, so it needs -v;
// without -v go test shows nothing until the test is over.
//
//	MONO_ACQUIRING_TOKEN=... MONO_ALLOW_REFUND=yes-refund-real-money \
//		go test -tags=integration -v -run IntegrationReceipt ./acquiring/...
//
// Whether the bank keeps its fee on the refund has not been checked.
func TestIntegrationReceipt(t *testing.T) {
	if os.Getenv("MONO_ALLOW_REFUND") != refundOptIn {
		t.Skipf("this test takes a real payment and refunds it; set MONO_ALLOW_REFUND=%s to run", refundOptIn)
	}
	cli := liveClient(t)
	if !testing.Verbose() {
		t.Skip("run with -v: the test prints a payment page and waits until it is paid")
	}

	// When go test's -timeout expires, the binary dies without running
	// the cleanup that refunds, so the wait ends a minute before that.
	wait := 5 * time.Minute
	if deadline, ok := t.Deadline(); ok {
		wait = min(wait, time.Until(deadline)-time.Minute)
	}
	if wait < time.Minute {
		t.Skip("-timeout leaves too little time to pay the invoice and refund it; raise it")
	}

	inv, err := cli.CreateInvoice(liveContext(t), &acquiring.CreateInvoiceRequest{
		Amount:           100,
		Validity:         int64(wait / time.Second),
		MerchantPaymInfo: &acquiring.MerchantPaymInfo{BasketOrder: liveBasket(t)},
	})
	require.NoError(t, err, "live invoice create must succeed")
	t.Cleanup(func() { settleInvoice(t, cli, inv.InvoiceID) })

	t.Logf("pay 1 UAH within %s, the test refunds it: %s", wait, inv.PageURL)
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	paid, err := cli.PollInvoice(ctx, inv.InvoiceID, acquiring.PollOptions{Interval: 5 * time.Second})
	require.NoError(t, err, "the invoice must be paid before the wait is over")
	require.Equal(t, acquiring.InvoiceSuccess, paid.Status)

	out, err := cli.Receipt(liveContext(t), inv.InvoiceID, "")
	require.NoError(t, err, "live /api/merchant/invoice/receipt call must succeed")
	assert.NotEmpty(t, out.File, "the receipt must come back")
}

// settleInvoice runs after [TestIntegrationReceipt], passed or failed: a
// paid invoice is refunded and an unpaid one is removed. Anything else
// fails the test with the invoice id, for the operator to look at.
func settleInvoice(t *testing.T, cli *acquiring.Client, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	inv, err := cli.InvoiceStatus(ctx, id)
	if err != nil {
		t.Errorf("check invoice %s by hand and refund it if it is paid: status unknown: %v", id, err)
		return
	}
	switch inv.Status {
	case acquiring.InvoiceSuccess:
		out, err := cli.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: id, ExtRef: "sdk-receipt-test-" + id})
		switch {
		case err != nil:
			t.Errorf("check invoice %s by hand: it is paid and the outcome of the refund is unknown: %v", id, err)
		case out.Status == acquiring.StatusFailure:
			t.Errorf("refund invoice %s by hand: the bank answered %s", id, out.Status)
		default:
			t.Logf("refund of invoice %s: %s", id, out.Status)
		}
	case acquiring.InvoiceCreated:
		if err := cli.RemoveInvoice(ctx, id); err != nil {
			t.Errorf("check invoice %s by hand: it was not removed and may still be paid: %v", id, err)
		}
	case acquiring.InvoiceFailure, acquiring.InvoiceExpired, acquiring.InvoiceReversed:
		// Nothing was taken, or it is already back.
	default:
		t.Errorf("check invoice %s by hand and refund it if it is paid: status is %s", id, inv.Status)
	}
}

// TestIntegration_POSTransactionCancel issues a REAL REFUND against a
// REAL transaction. It needs three things and skips unless all are
// present: the RRN to refund, the amount in minor units, and
// MONO_ALLOW_REFUND set to the opt-in constant.
//
// Pick an RRN deliberately — the test refuses to discover one on its
// own, because "find a recent POS sale and reverse part of it" is not
// something a test suite should decide.
func TestIntegration_POSTransactionCancel(t *testing.T) {
	if os.Getenv("MONO_ALLOW_REFUND") != refundOptIn {
		t.Skipf("refunds move real money; set MONO_ALLOW_REFUND=%s to run", refundOptIn)
	}
	rrn := envOrSkip(t, "MONO_POS_RRN")
	raw := envOrSkip(t, "MONO_POS_AMOUNT")

	amount, err := strconv.ParseInt(raw, 10, 64)
	require.NoError(t, err, "MONO_POS_AMOUNT must be an integer in minor units")
	require.Positive(t, amount, "a refund of zero or less makes no sense")

	out, err := liveClient(t).POSTransactionCancelWithResponse(liveContext(t),
		&acquiring.POSTransactionCancelRequest{RRN: rrn, Amount: amount})
	require.NoError(t, err, "live POS refund must be accepted")
	t.Logf("refund accepted: status=%s, tranId set=%t", out.Status, out.TranID != "")
}
