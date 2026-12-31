package acquiring

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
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
//     request, or the wait in a limiter ([monobank.Limiter] or that of
//     golang.org/x/time/rate) or the pause before a retry would last past
//     that deadline; the status is nil if no poll
//     had answered yet;
//   - the last observed status and an error that wraps [context.Canceled] if
//     the context is cancelled: compare it with [errors.Is];
//   - the last observed status, nil if there was none, and any other error
//     from InvoiceStatus that waiting does not help: a 4xx other than a
//     408 and a rate limit, a 501 and a 505, an answer that cannot be used, a
//     certificate that does not verify, a side that does not speak TLS or has
//     no version of it in common with this one, a failure of the client
//     itself. If only the refund history cannot be read, that status is the
//     one just received.
//
// A 408, a 429, a 5xx but 501 and 505, and a request without a whole answer do
// not end the polling: it asks again after Interval, or after the bank's
// Retry-After if that is longer. If the pause would pass the deadline, it
// returns the timeout at once.
//
// When the context or Timeout ends the polling and the last poll that was
// finished had failed, the error also wraps that failure, so [errors.Is]
// and [errors.As] find both. A failure that a later poll was answered after
// is not in it. That failure may be a request that timed out, so after a cancel
// the error can match [context.DeadlineExceeded] too: tell a timeout of the
// polling by [ErrPollTimeout]. The polling is on top of the client's own retries
// ([monobank.WithRetry]). Without Timeout and a context deadline an
// unreachable bank is asked until the context is cancelled, so set one.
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
	if ctx == nil {
		return nil, nilctx.Err(ctx)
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
	var failure error // of the poll before, nil if it was answered
	for {
		select {
		case <-ctx.Done():
			return last, pollDone(ctx.Err(), last, nil, failure)
		case <-timer.C:
			callCtx, sent := notsent.Track(ctx)
			inv, err := c.InvoiceStatus(callCtx, invoiceID)
			// The state can come with an error, of its refund history.
			if inv != nil && inv.Status != "" {
				last = inv
			}
			if err != nil {
				// A deadline that fires while the request is in flight
				// is the same timeout as one that fires in the sleep, so
				// it gets the same answer.
				if ctx.Err() != nil {
					return last, pollDone(ctx.Err(), last, err, failure)
				}
				// And so is a deadline the rate limiter sees coming: it
				// fails at once, while ctx is still live. The client
				// does the same with a retry pause that would outlast it.
				if waitsPastDeadline(ctx, err) {
					return last, pollDone(context.DeadlineExceeded, last, err, failure)
				}
				pause, ok := pauseAfter(err, sent)
				if !ok {
					return last, err
				}
				pause = max(pause, interval)
				// A pause that outlasts the deadline would only delay the
				// same answer.
				if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= pause {
					return last, pollDone(context.DeadlineExceeded, last, nil, err)
				}
				failure = err
				timer.Reset(pause)

				continue
			}
			if terminal(inv.Status) {
				return inv, nil
			}
			failure = nil
			timer.Reset(interval)
		}
	}
}

// pauseAfter reports whether err of a status request passes by waiting: a
// 408, or an answer that the clients repeat a read after ([retry.Temporary]), or
// a request that got no whole answer. pause is what the bank asked for, 0 if
// it did not say. Another 4xx, a 501, a 505, an answer that cannot be
// used, a failure of the client itself (its rate limiter, a header), a
// certificate that does not verify and a side without a common TLS would only
// repeat.
func pauseAfter(err error, sent *notsent.Tracker) (pause time.Duration, ok bool) {
	var apiErr *monobank.APIError
	if errors.As(err, &apiErr) {
		// The error of a lost refund may stand beside the bank's answer.
		if joined, ok := errors.AsType[*answerError](err); ok {
			err = joined.causes[0]
		}
		// An error with another cause beside the bank's answer is of a retry
		// that the client gave up, because its limiter failed for example.
		temporary := onlyCause(err, apiErr) &&
			(IsTooManyRequests(apiErr) || apiErr.StatusCode == http.StatusRequestTimeout ||
				retry.Temporary(apiErr.StatusCode))

		return apiErr.RetryAfter, temporary
	}
	var unusable *answerError
	var badCertificate *tls.CertificateVerificationError
	if errors.As(err, &unusable) || errors.As(err, &badCertificate) || noCommonTLS(err) || errors.Is(err, monobank.ErrResponseTooLarge) {
		return 0, false
	}
	_, local := sent.NotSent(err)

	return 0, !local
}

// noCommonTLS reports whether the other side does not speak TLS, or no version
// of it that this one does. crypto/tls has no type for the latter: the alert's
// type is not exported, and the others are plain texts.
func noCommonTLS(err error) bool {
	if _, ok := errors.AsType[tls.RecordHeaderError](err); ok || errors.Is(err, http.ErrSchemeMismatch) {
		return true
	}
	// Under the URL, whose text is the caller's.
	if in, ok := errors.AsType[*url.Error](err); ok {
		err = in.Err
	}
	for _, text := range []string{
		"tls: protocol version not supported",
		"tls: server selected unsupported protocol version",
		"tls: no supported versions satisfy MinVersion and MaxVersion",
	} {
		if strings.Contains(err.Error(), text) {
			return true
		}
	}

	return false
}

// onlyCause reports whether err is cause or wraps it with nothing beside it.
func onlyCause(err, cause error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if err == cause { //nolint:errorlint // identity is the point
			return true
		}
	}

	return false
}

// waitsPastDeadline reports whether err says that a wait was refused
// because it would end after ctx's deadline. Two things refuse one:
//
//   - the SDK, for the pause before a retry and in [monobank.Limiter]. Its
//     error is marked, see [retrywait.ErrPastDeadline]: any other
//     [context.DeadlineExceeded] here is of a request or a limiter that timed
//     out by itself;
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

// pollDone builds PollInvoice's error when ctxErr ends the polling: as
// [ErrPollTimeout] for a deadline, from Timeout or from the caller's context,
// and as it is for a cancellation. cause is the error of the poll that it cut
// short, and failure that of the one before; either may be nil. The error wraps
// ctxErr and both of them.
func pollDone(ctxErr error, last *InvoiceStatusResponse, cause, failure error) error {
	switch {
	case cause == nil:
		cause = ctxErr
	case !errors.Is(cause, ctxErr):
		cause = fmt.Errorf("%w: %w", ctxErr, cause)
	}
	if failure != nil {
		cause = fmt.Errorf("%w; the last poll failed: %w", cause, failure)
	}
	switch {
	case !errors.Is(ctxErr, context.DeadlineExceeded):
		return cause
	case last != nil:
		return fmt.Errorf("%w (last status %q): %w", ErrPollTimeout, last.Status, cause)
	default:
		return fmt.Errorf("%w: %w", ErrPollTimeout, cause)
	}
}

// LocalPayment is the merchant-side record of an invoice, used by
// [ReconcileStatement] to find rows that drifted from the bank's
// view.
type LocalPayment struct {
	// Amount is the original payment amount. Its currency is compared
	// with the statement row's when both codes are set; otherwise only
	// minor units are compared.
	Amount money.Money
	// Status is optional. With "" only a row in [StatusHold] or
	// [StatusProcessing] is a "status" mismatch: its money has not been taken
	// yet. A row that failed then passes as a match, so set [StatusSuccess]
	// for an invoice you count as paid.
	Status ProcessingStatus
	// Refunded is the total the merchant knows was refunded on this
	// invoice, in minor units of the payment's currency; nil means that
	// you know of none. It is compared with the sum of the row's
	// CancelList, so a refund made outside your system (in the web
	// cabinet, or by the bank) shows up as a "refund" mismatch. Its currency
	// is compared like that of Amount.
	//
	// So without Refunded one refund in the statement makes
	// [Reconciliation.Clean] false. If you do not keep track of refunds, do not
	// ask Clean: check that OnlyRemote and OnlyLocal are empty and that
	// Mismatches has only the Reason "refund".
	Refunded *money.Money
}

// Mismatch is one invoice whose local record disagrees with the bank
// statement. Exactly one kind of disagreement is described per
// Mismatch; the Reason names which:
//   - "currency": LocalAmount and RemoteAmount carry different
//     currency codes (the amounts are then not compared);
//   - "amount": the original amounts differ;
//   - "status": LocalStatus and RemoteStatus differ, or LocalStatus is "" and
//     RemoteStatus is [StatusHold] or [StatusProcessing];
//   - "extra": the statement has one more paid row of the invoice, with
//     RemoteAmount and RemoteStatus;
//   - "refund": LocalRefunded and RemoteRefunded (the sum of
//     CancelList) differ. RemoteRefunded has only the refunds in the
//     currency of the invoice; one in another currency, or a sum over
//     int64, or one that no compared row has, is always a mismatch,
//     even if the two look equal.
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
// page you already fetched. It cannot know of rows that [Client.Statement] left
// out: do not reconcile a statement that came with an error, or a payment that
// the bank has can be in OnlyLocal.
//
// For each invoiceId it reports: present only in the statement
// (OnlyRemote), present only locally (OnlyLocal), or present on both
// with a different currency, amount, status or refunded total
// (Mismatches).
//
// An invoice in EUR or USD: monobank is reported to settle it in hryvnias, so
// its row may be in UAH. That was said in monobank's developer chat (noted
// 2026-12-17), and the specs do not say it. Such a row is a "currency"
// mismatch with a local record in the currency you asked for, and its amounts
// are not compared. Look at it by hand.
//
// Currency is compared only when both the local Amount
// and the row carry a currency code. Without a Status in the local record a row
// with [StatusHold] or [StatusProcessing] is a "status" mismatch, and any other
// status is not compared. Refunds are always compared (see [LocalPayment]): without
// Refunded any refund is a mismatch. The statement's refund entries carry no
// status, so every entry in CancelList counts as refunded.
//
// If the statement has several rows of one invoice, a row with
// [StatusSuccess] explains its rows with [StatusFailure], and those with
// [StatusHold] or [StatusProcessing] whose Date is earlier; these are left
// out. A hold or processing row with the same Date, or if either Date cannot
// be read, is compared, so that a person sees it; so is every other row. The
// local record stands for one payment, so each further row with
// [StatusSuccess] is an "extra" mismatch, and the refunds of all the compared
// rows are added up. A local Status of "reversed" ([InvoiceReversed]) matches
// a [StatusSuccess] row whose refunds add up to its amount; Refunded is
// compared all the same.
//
// Rows that are the same in every field count as one, in OnlyRemote too, if
// their Date can be read; one moment written in two time zones is the same
// Date. So a payment taken twice is not found when the statement shows it with
// two such rows, equal to the second. Without a
// readable Date each row counts, and a second paid one is an "extra" mismatch.
// A Date in year 1 is no date. OnlyRemote has all the other rows.
//
// A refund that only a row left out has is a "refund" mismatch, even if the
// sum is that of the local record. Two different rows with [StatusHold] that
// match the local record are read as clean.
//
// The order of the rows in the statement does not matter. Of two paid rows
// that fit the local record alike, the newer one is compared, then the one of
// the lower amount, and the other is the "extra" one.
//
// No status of a row shows a refund: a refunded row stays [StatusSuccess], and
// only its CancelList says that the money went back.
//
//	local := map[string]acquiring.LocalPayment{
//	    "inv-1": {
//	        Amount: money.UAH(149.99), Status: acquiring.StatusSuccess,
//	    },
//	}
//	rec := acquiring.ReconcileStatement(stmt, local)
//	if !rec.Clean() { /* alert / investigate */ }
func ReconcileStatement(statement []StatementInvoice, local map[string]LocalPayment) *Reconciliation {
	rec := &Reconciliation{}
	rows := make(map[string][]*StatementInvoice, len(statement))
	unknown := map[string][]*StatementInvoice{}
	var order []string // the IDs that both sides have, as the statement has them

	for i := range statement {
		row := withMoments(&statement[i])
		if _, ok := local[row.InvoiceID]; !ok {
			if !repeats(row, unknown[row.InvoiceID]) {
				unknown[row.InvoiceID] = append(unknown[row.InvoiceID], row)
				rec.OnlyRemote = append(rec.OnlyRemote, statement[i])
			}

			continue
		}
		if _, ok := rows[row.InvoiceID]; !ok {
			order = append(order, row.InvoiceID)
		}
		if !repeats(row, rows[row.InvoiceID]) {
			rows[row.InvoiceID] = append(rows[row.InvoiceID], row)
		}
	}
	for _, id := range order {
		slices.SortStableFunc(rows[id], orderRows)
		compared, explained := splitExplained(rows[id])
		rec.Mismatches = append(rec.Mismatches, compareRows(compared, explained, local[id])...)
	}

	for id := range local {
		if _, ok := rows[id]; !ok {
			rec.OnlyLocal = append(rec.OnlyLocal, id)
		}
	}
	// Map iteration order is random; sort so the result is
	// deterministic (stable logs, comparable in tests).
	sort.Strings(rec.OnlyLocal)

	return rec
}

// repeats reports whether row is an exact copy of one of seen, with a date.
// Equal rows without a readable date may be two payments.
func repeats(row *StatementInvoice, seen []*StatementInvoice) bool {
	_, dated := rowDate(row)

	return dated && slices.ContainsFunc(seen, func(r *StatementInvoice) bool { return reflect.DeepEqual(r, row) })
}

// splitExplained splits the rows of one invoice. explained are those that a
// paid row explains: an attempt that failed, and a hold or a processing from
// before it.
func splitExplained(rows []*StatementInvoice) (compared, explained []*StatementInvoice) {
	for _, row := range rows {
		byPaid := slices.ContainsFunc(rows, func(paid *StatementInvoice) bool {
			if paid.Status != StatusSuccess {
				return false
			}
			switch row.Status {
			case StatusFailure:
				return true
			case StatusHold, StatusProcessing:
				return older(row, paid)
			default:
				return false
			}
		})
		if byPaid {
			explained = append(explained, row)
		} else {
			compared = append(compared, row)
		}
	}

	return compared, explained
}

// missingRefunds returns the refunds of row that known does not have, each
// as many times as it is missing.
func missingRefunds(row *StatementInvoice, known []StatementRefund) []StatementRefund {
	var out []StatementRefund
	left := slices.Clone(known)
	for _, r := range row.CancelList {
		if i := slices.Index(left, r); i >= 0 {
			left = slices.Delete(left, i, i+1)
		} else {
			out = append(out, r)
		}
	}

	return out
}

// older reports whether row is certainly from before other: both dates can be
// read, and they are not the same.
func older(row, other *StatementInvoice) bool {
	a, okA := rowDate(row)
	b, okB := rowDate(other)

	return okA && okB && a.Before(b)
}

// rowDate returns the date of row, false if it has none.
func rowDate(row *StatementInvoice) (time.Time, bool) { return readDate(row.Date) }

// readDate reads a date of the statement, false if it cannot be read or is
// none, see [noDate].
func readDate(text string) (time.Time, bool) {
	t, err := parseTimestamp("Date", text)

	return t, err == nil
}

// withMoments returns a copy of row whose dates are equal as texts if they are
// the same moment, and whose CancelList is nil when it is empty.
func withMoments(row *StatementInvoice) *StatementInvoice {
	inUTC := func(text string) string {
		if t, ok := readDate(text); ok {
			return t.UTC().Format(time.RFC3339Nano)
		}

		return text
	}
	out := *row
	out.Date = inUTC(row.Date)
	out.CancelList = append([]StatementRefund(nil), row.CancelList...)
	for i := range out.CancelList {
		out.CancelList[i].Date = inUTC(out.CancelList[i].Date)
	}

	return &out
}

// orderRows is the order in which the rows of an invoice are compared, so that
// the one of the statement does not matter: the newest first, those without a
// date last, then by what is compared.
func orderRows(a, b *StatementInvoice) int {
	dateA, okA := rowDate(a)
	dateB, okB := rowDate(b)
	if okA != okB {
		if okA {
			return -1
		}

		return 1
	}
	amountA, amountB := rowAmount(a), rowAmount(b)

	return cmp.Or(
		dateB.Compare(dateA),
		cmp.Compare(a.Status, b.Status),
		cmp.Compare(amountA.Minor, amountB.Minor),
		cmp.Compare(amountA.Code, amountB.Code),
		slices.CompareFunc(slices.SortedFunc(slices.Values(a.CancelList), orderRefunds),
			slices.SortedFunc(slices.Values(b.CancelList), orderRefunds), orderRefunds),
	)
}

func orderRefunds(a, b StatementRefund) int {
	return cmp.Or(
		cmp.Compare(a.Amount.Minor, b.Amount.Minor),
		cmp.Compare(cmp.Or(a.Currency, a.Amount.Code), cmp.Or(b.Currency, b.Amount.Code)),
		cmp.Compare(a.Date, b.Date),
	)
}

// compareRows returns the differences between the rows of one invoice and
// its local record, which stands for one payment: any paid row beside the
// one that fits it best is a difference. So is a refund that only the
// explained rows have.
func compareRows(rows, explained []*StatementInvoice, lp LocalPayment) []Mismatch {
	var paid *StatementInvoice
	for _, row := range rows {
		if row.Status != StatusSuccess {
			continue
		}
		if paid == nil {
			paid = row

			continue
		}
		// Of two that fit alike the first one in the order of orderRows stays.
		if len(compareRow(row, lp)) < len(compareRow(paid, lp)) {
			paid = row
		}
	}

	var out, extra []Mismatch
	var refunds []StatementRefund
	for _, row := range rows {
		refunds = append(refunds, row.CancelList...)
		if row.Status == StatusSuccess && row != paid {
			extra = append(extra, Mismatch{
				InvoiceID:    row.InvoiceID,
				Reason:       "extra",
				LocalAmount:  lp.Amount,
				RemoteAmount: rowAmount(row),
				LocalStatus:  lp.Status,
				RemoteStatus: row.Status,
			})

			continue
		}
		for _, m := range compareRow(row, lp) {
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}

	inCompared := len(refunds)
	for _, row := range explained {
		refunds = append(refunds, missingRefunds(row, refunds)...)
	}

	main := cmp.Or(paid, rows[0])
	remoteCcy := rowAmount(main).Code
	invoiceCcy := cmp.Or(remoteCcy, lp.Amount.Code)
	found := len(refunds)
	// The greatest first: what does not fit in int64 is then always the same.
	slices.SortStableFunc(refunds, func(a, b StatementRefund) int { return orderRefunds(b, a) })
	refunded, whole := sumRefunds(refunds, invoiceCcy)
	known := money.New(0, lp.Amount.Code)
	if lp.Refunded != nil {
		known = *lp.Refunded
	}
	if found > inCompared || !whole || !sameRefund(known, refunded, invoiceCcy) {
		out = append(out, Mismatch{
			InvoiceID:      main.InvoiceID,
			Reason:         "refund",
			LocalRefunded:  known,
			RemoteRefunded: money.New(refunded, remoteCcy),
		})
	}

	return append(out, extra...)
}

// rowAmount returns the amount of row with the currency of the row.
func rowAmount(row *StatementInvoice) money.Money {
	return money.New(row.Amount.Minor, cmp.Or(row.Currency, row.Amount.Code))
}

// compareRow returns the differences in currency, amount and status between
// a statement row and the local record of its invoice.
func compareRow(row *StatementInvoice, lp LocalPayment) []Mismatch {
	var out []Mismatch
	remote := rowAmount(row)
	switch {
	case lp.Amount.Code != 0 && remote.Code != 0 && lp.Amount.Code != remote.Code:
		out = append(out, Mismatch{
			InvoiceID:    row.InvoiceID,
			Reason:       "currency",
			LocalAmount:  lp.Amount,
			RemoteAmount: remote,
		})
	case lp.Amount.Minor != remote.Minor:
		out = append(out, Mismatch{
			InvoiceID:    row.InvoiceID,
			Reason:       "amount",
			LocalAmount:  lp.Amount,
			RemoteAmount: remote,
		})
	}

	// The statement has no "reversed": it leaves such an invoice paid, with
	// the whole amount in CancelList.
	refunded, whole := sumRefunds(row.CancelList, cmp.Or(remote.Code, lp.Amount.Code))
	reversed := lp.Status == ProcessingStatus(InvoiceReversed) && row.Status == StatusSuccess &&
		whole && len(row.CancelList) > 0 && refunded == remote.Minor
	different := lp.Status != row.Status && !reversed
	if lp.Status == "" {
		different = row.Status == StatusHold || row.Status == StatusProcessing
	}
	if different {
		out = append(out, Mismatch{
			InvoiceID:    row.InvoiceID,
			Reason:       "status",
			LocalStatus:  lp.Status,
			RemoteStatus: row.Status,
		})
	}

	return out
}

// sameRefund reports whether local is minor units of the currency ccy. A
// code that is not set, of either, is not compared, and nothing refunded is
// the same in any currency.
func sameRefund(local money.Money, minor int64, ccy currency.Code) bool {
	return local.Minor == minor && (minor == 0 || local.Code == 0 || ccy == 0 || local.Code == ccy)
}

// sumRefunds adds up the refunds that are in the currency ccy or name none.
// whole is false if the sum is not all that was returned: a refund is in
// another currency, or does not fit in int64 any more and is left out.
func sumRefunds(refunds []StatementRefund, ccy currency.Code) (sum int64, whole bool) {
	whole = true
	for _, r := range refunds {
		code := cmp.Or(r.Currency, r.Amount.Code)
		if ccy == 0 {
			ccy = code
		}
		next, err := money.New(sum, ccy).Add(money.New(r.Amount.Minor, cmp.Or(code, ccy)))
		if err != nil {
			whole = false

			continue
		}
		sum = next.Minor
	}

	return sum, whole
}
