package acquiring

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retrywait"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// IsTerminal reports whether the status is a final invoice state —
// one Mono will not move away from on its own. success, failure,
// reversed and expired are terminal; created, processing and hold are
// transient (hold is awaiting a finalize/cancel decision from the
// merchant). It ends polling; whether you may charge again for the order
// is another question, see "Unknown outcomes" in the package
// documentation.
func (s InvoiceStatus) IsTerminal() bool {
	switch s {
	case InvoiceSuccess, InvoiceFailure, InvoiceReversed, InvoiceExpired:
		return true
	default:
		return false
	}
}

// PollOptions tunes [Client.PollInvoice].
type PollOptions struct {
	// Interval between status polls. Default 2s; values below 500ms
	// are raised to 500ms to stay friendly to the rate limiter.
	Interval time.Duration
	// Timeout caps the total wait. Zero relies entirely on the
	// context's own deadline/cancellation.
	Timeout time.Duration
	// TreatHoldAsTerminal stops polling when the invoice reaches the
	// "hold" state. Use it for auth-then-capture flows where "hold" is
	// the state you are waiting for (you then call FinalizeInvoice).
	// By default hold is treated as transient.
	TreatHoldAsTerminal bool
}

const (
	defaultPollInterval = 2 * time.Second
	minPollInterval     = 500 * time.Millisecond
)

// ErrPollTimeout is returned by [Client.PollInvoice] when the invoice
// did not reach a terminal state before Timeout / the context
// deadline elapsed. The last observed status, if any, is in the
// message and is returned next to the error.
var ErrPollTimeout = errors.New("acquiring: invoice did not reach a terminal status before timeout")

// PollInvoice polls [Client.InvoiceStatus] until the invoice reaches
// a terminal state ([InvoiceStatus.IsTerminal], plus "hold" when
// [PollOptions.TreatHoldAsTerminal] is set) and returns that final
// state. It is the reconciliation fallback for a missed webhook, and
// the way to see "expired" for most unpaid invoices: a webhook for it
// comes only for a hold that was not finalized in time and for an
// unpaid invoice created with SaveCardData.
// The docs warn against using the status endpoint as the main way to
// track invoices, so prefer webhooks and keep Interval modest.
//
// It returns:
//   - the terminal [InvoiceStatusResponse] and nil on success;
//   - the last observed status and an error wrapping [ErrPollTimeout]
//     and [context.DeadlineExceeded] when Timeout or the context
//     deadline elapses first, whether between polls or during a
//     request, or a golang.org/x/time/rate limiter or the pause before a
//     retry would last past that deadline; the status is nil if no poll
//     had answered yet;
//   - the last observed status and ctx.Err() if the context is
//     cancelled;
//   - nil and any other error from InvoiceStatus. The client has already
//     retried a transient one ([monobank.WithRetry]). A Retry-After above
//     its longest pause, 30 s by default, is such an error even when it
//     also passes the deadline: the call returns the 429 or 5xx at once,
//     without [ErrPollTimeout] and the last observed status.
//
// Example:
//
//	inv, err := cli.PollInvoice(ctx, id, acquiring.PollOptions{
//	    Interval: time.Second, Timeout: 2 * time.Minute,
//	})
//
// An empty or blank invoiceID returns [ErrEmptyID] before the request.
func (c *Client) PollInvoice(ctx context.Context, invoiceID string, opts PollOptions) (*InvoiceStatusResponse, error) {
	if blankID(invoiceID) {
		return nil, emptyID("invoiceID")
	}
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	if interval < minPollInterval {
		interval = minPollInterval
	}

	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	terminal := func(s InvoiceStatus) bool {
		return s.IsTerminal() || (opts.TreatHoldAsTerminal && s == InvoiceHold)
	}

	timer := time.NewTimer(0) // fire immediately for the first poll
	defer timer.Stop()

	var last *InvoiceStatusResponse
	for {
		select {
		case <-ctx.Done():
			return last, pollDone(ctx.Err(), last, ctx.Err())
		case <-timer.C:
			inv, err := c.InvoiceStatus(ctx, invoiceID)
			if err != nil {
				// A deadline that fires while the request is in flight
				// is the same timeout as one that fires in the sleep, so
				// it gets the same answer.
				if ctx.Err() != nil {
					return last, pollDone(ctx.Err(), last, err)
				}
				// And so is a deadline the rate limiter sees coming: it
				// fails at once, while ctx is still live. The client
				// does the same with a retry pause that would outlast it.
				if waitsPastDeadline(ctx, err) {
					return last, pollDone(context.DeadlineExceeded, last, err)
				}
				return nil, err
			}
			last = inv
			if terminal(inv.Status) {
				return inv, nil
			}
			timer.Reset(interval)
		}
	}
}

// waitsPastDeadline reports whether err says that a wait was refused
// because it would end after ctx's deadline. Two things refuse one:
//
//   - the SDK, for the pause before a retry and in [monobank.Limiter]. Its
//     error is marked, see
//     [retrywait.ErrPastDeadline]: any other [context.DeadlineExceeded]
//     here is of a request or a limiter that timed out by itself;
//   - *rate.Limiter from golang.org/x/time, see [isLimiterRefusal].
func waitsPastDeadline(ctx context.Context, err error) bool {
	if _, ok := ctx.Deadline(); !ok {
		return false
	}

	return retrywait.IsPastDeadline(err) || isLimiterRefusal(err)
}

// isLimiterRefusal looks in the tree of err for the error with which
// *rate.Limiter refuses a wait past the deadline. That error has no type
// and wraps nothing, so only its text tells it apart from a limiter that
// failed for another reason; and before a retry the client wraps it
// together with the bank's last answer, so the text of err as a whole is
// not enough.
func isLimiterRefusal(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if strings.HasPrefix(msg, "rate: Wait(n=") && strings.HasSuffix(msg, ") would exceed context deadline") {
		return true
	}
	switch e := err.(type) { //nolint:errorlint // walks the tree itself
	case interface{ Unwrap() error }:
		return isLimiterRefusal(e.Unwrap())
	case interface{ Unwrap() []error }:
		return slices.ContainsFunc(e.Unwrap(), isLimiterRefusal)
	}

	return false
}

// pollDone builds PollInvoice's error when ctxErr ends the polling. A
// deadline, from Timeout or from the caller's context, is
// [ErrPollTimeout] and also wraps cause, so errors.Is(err,
// context.DeadlineExceeded) keeps working; cancellation is returned as
// ctxErr.
func pollDone(ctxErr error, last *InvoiceStatusResponse, cause error) error {
	if !errors.Is(ctxErr, context.DeadlineExceeded) {
		return ctxErr
	}
	if !errors.Is(cause, context.DeadlineExceeded) {
		cause = fmt.Errorf("%w: %w", ctxErr, cause)
	}
	if last != nil {
		return fmt.Errorf("%w (last status %q): %w", ErrPollTimeout, last.Status, cause)
	}

	return fmt.Errorf("%w: %w", ErrPollTimeout, cause)
}

// LocalPayment is the merchant-side record of an invoice, used by
// [ReconcileStatement] to find rows that drifted from the bank's
// view.
type LocalPayment struct {
	// Amount is the original payment amount. Its currency is compared
	// with the statement row's when both codes are set; otherwise only
	// minor units are compared.
	Amount money.Money
	// Status is optional: leave it "" to skip the status check. A row
	// that is only held, still processing or failed then passes as a
	// match, so set [StatusSuccess] for an invoice you count as paid.
	Status ProcessingStatus
	// Refunded is the total the merchant knows was refunded on this
	// invoice, in minor units of the payment's currency. When it is
	// set, it is compared with the sum of the row's CancelList, so a
	// refund made outside your system (in the web cabinet, or by the
	// bank) shows up as a "refund" mismatch. Point it at a zero amount
	// for an invoice with no known refunds; nil skips the check.
	Refunded *money.Money
}

// Mismatch is one invoice whose local record disagrees with the bank
// statement. Exactly one kind of disagreement is described per
// Mismatch; the Reason names which:
//   - "currency": LocalAmount and RemoteAmount carry different
//     currency codes (the amounts are then not compared);
//   - "amount": the original amounts differ;
//   - "status": LocalStatus and RemoteStatus differ;
//   - "refund": LocalRefunded and RemoteRefunded (the sum of the
//     row's CancelList) differ.
type Mismatch struct {
	InvoiceID      string
	Reason         string
	LocalAmount    money.Money
	RemoteAmount   money.Money
	LocalStatus    ProcessingStatus
	RemoteStatus   ProcessingStatus
	LocalRefunded  money.Money
	RemoteRefunded money.Money
}

// Reconciliation is the result of comparing a bank statement against
// local records. A clean reconciliation has all three slices empty
// ([Reconciliation.Clean] is true).
type Reconciliation struct {
	// OnlyRemote are statement rows with no matching local record —
	// invoices the bank knows about but the merchant DB does not
	// (missed webhook, dropped write). Check each before you ship: only
	// Status [StatusSuccess] means that it was paid, and a refund shows
	// only in its CancelList.
	OnlyRemote []StatementInvoice
	// OnlyLocal are local invoiceIDs absent from the statement —
	// records the merchant has but the bank did not report for the
	// period (for example, a wrong period). This does not prove that the
	// buyer was not charged: check each with [Client.InvoiceStatus].
	OnlyLocal []string
	// Mismatches are invoices present on both sides whose amount or
	// status disagree.
	Mismatches []Mismatch
}

// Clean reports whether the comparison found no difference. It does not
// cover the checks that a [LocalPayment] skips.
func (r *Reconciliation) Clean() bool {
	return len(r.OnlyRemote) == 0 && len(r.OnlyLocal) == 0 && len(r.Mismatches) == 0
}

// ReconcileStatement diffs a bank statement (from [Client.Statement])
// against local records keyed by invoiceId. It is a pure function —
// no I/O — so it is trivial to unit-test and can run over a statement
// page you already fetched.
//
// For each invoiceId it reports: present only in the statement
// (OnlyRemote), present only locally (OnlyLocal), or present on both
// with a different currency, amount, status or refunded total
// (Mismatches). Currency is compared only when both the local Amount
// and the row carry a currency code, Status only when the local record
// sets one, and refunds only
// when the local record sets Refunded (see [LocalPayment]). The
// statement's refund entries carry no status, so every entry in
// CancelList counts as refunded.
//
// No status of a row shows a refund. A refunded row with [StatusSuccess]
// therefore matches a local record without Refunded, and
// [Reconciliation.Clean] can be true. To see refunds, set Refunded on
// every record, to a zero amount when you know of none.
//
//	local := map[string]acquiring.LocalPayment{
//	    "inv-1": {Amount: money.UAH(149.99), Status: acquiring.StatusSuccess},
//	}
//	rec := acquiring.ReconcileStatement(stmt, local)
//	if !rec.Clean() { /* alert / investigate */ }
func ReconcileStatement(statement []StatementInvoice, local map[string]LocalPayment) *Reconciliation {
	rec := &Reconciliation{}
	seen := make(map[string]struct{}, len(statement))

	for _, row := range statement {
		seen[row.InvoiceID] = struct{}{}
		lp, ok := local[row.InvoiceID]
		if !ok {
			rec.OnlyRemote = append(rec.OnlyRemote, row)
			continue
		}
		remoteCcy := row.Currency
		if remoteCcy == 0 {
			remoteCcy = row.Amount.Code
		}
		remoteAmount := money.New(row.Amount.Minor, remoteCcy)
		switch {
		case lp.Amount.Code != 0 && remoteCcy != 0 && lp.Amount.Code != remoteCcy:
			rec.Mismatches = append(rec.Mismatches, Mismatch{
				InvoiceID:    row.InvoiceID,
				Reason:       "currency",
				LocalAmount:  lp.Amount,
				RemoteAmount: remoteAmount,
			})
		case lp.Amount.Minor != row.Amount.Minor:
			rec.Mismatches = append(rec.Mismatches, Mismatch{
				InvoiceID:    row.InvoiceID,
				Reason:       "amount",
				LocalAmount:  lp.Amount,
				RemoteAmount: remoteAmount,
			})
		}
		if lp.Status != "" && lp.Status != row.Status {
			rec.Mismatches = append(rec.Mismatches, Mismatch{
				InvoiceID:    row.InvoiceID,
				Reason:       "status",
				LocalStatus:  lp.Status,
				RemoteStatus: row.Status,
			})
		}
		if lp.Refunded != nil {
			var refunded int64
			for _, r := range row.CancelList {
				refunded += r.Amount.Minor
			}
			if lp.Refunded.Minor != refunded {
				rec.Mismatches = append(rec.Mismatches, Mismatch{
					InvoiceID:      row.InvoiceID,
					Reason:         "refund",
					LocalRefunded:  *lp.Refunded,
					RemoteRefunded: money.New(refunded, remoteCcy),
				})
			}
		}
	}

	for id := range local {
		if _, ok := seen[id]; !ok {
			rec.OnlyLocal = append(rec.OnlyLocal, id)
		}
	}
	// Map iteration order is random; sort so the result is
	// deterministic (stable logs, comparable in tests).
	sort.Strings(rec.OnlyLocal)
	return rec
}
