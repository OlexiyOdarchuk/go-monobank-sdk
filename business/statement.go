package business

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// Statement returns operations on account within [from, to]
// (inclusive). A zero to omits the path segment, which the spec
// describes as "буде підставлено поточний час" (the current time).
// limit and direction map to the matching query parameters; pass
// StatementDirection("") for the API default (DOWN). The spec allows a
// limit of at most [StatementMaxLimit]: a larger one is refused with
// [ErrInvalidRequest] before any request is made, and a limit of 0 or
// less is left out of the request, so the API default (10) applies. A
// window the URL cannot carry is [ErrInvalidTimeRange], and it is
// checked first. After the limit, an account that has not the form of an IBAN
// returns [ErrInvalidRequest] without sending a request. See [StatementDirection]
// for the order. The API takes
// both bounds in whole seconds. [Client.StatementAll] sends a larger page
// size, and 0, as [StatementMaxLimit].
//
// A period of more than 31 days is sent as it is: the spec states no maximum,
// unlike the 31-day limit of the Personal and Corporate Open API. This is not
// checked against the live API.
//
// An operation that was pending keeps its time when it is done or declined, so
// read a period that had pending operations again: see [StatementItem], which
// also tells about reversals.
//
// A row that cannot be read is left out, and a [monobank.RowError] comes beside
// the others. So is one without an amount, or with null for it; the error then
// wraps [monobank.ErrEmptyResponse] too. A row without a time is returned with a
// zero Time.
// https://corp-api.monobank.ua/docs/#operation/get-statement
func (c *Client) Statement(ctx context.Context, account string, from, to time.Time,
	direction StatementDirection, limit int) (StatementItems, error) {

	page, err := c.statementPage(ctx, account, from, to, direction, limit)
	if err != nil {
		return nil, err
	}

	return page.items, lostRows("", page.lost)
}

// statementPage is an answer of [Client.Statement].
type statementPage struct {
	items StatementItems
	lost  []rowerr.Lost
	// came is the number of rows, the lost ones included.
	came int
}

func (c *Client) statementPage(ctx context.Context, account string, from, to time.Time,
	direction StatementDirection, limit int) (*statementPage, error) {

	// Refuse to construct a URL with the zero value of time.Time,
	// which encodes to Unix=-62135596800 and silently asks the bank for
	// a window that starts in the year 1. A "to" of zero is allowed and
	// means "up to now".
	if from.IsZero() || from.Unix() < 0 {
		return nil, fmt.Errorf("%w: from must be a real (post-epoch) time", ErrInvalidTimeRange)
	}
	// The URL carries whole seconds, so compare those: a to later than
	// from within the same second would reach the bank as from == to,
	// which it refuses with 400.
	if !to.IsZero() && to.Unix() <= from.Unix() {
		return nil, fmt.Errorf("%w: to must be at least a second after from", ErrInvalidTimeRange)
	}
	if limit > StatementMaxLimit {
		return nil, fmt.Errorf("%w: limit must be at most %d", ErrInvalidRequest, StatementMaxLimit)
	}
	if err := checkIBAN("account", account); err != nil {
		return nil, err
	}

	uri := "/ext/v1/statement/" + url.PathEscape(account) + "/" + strconv.FormatInt(from.Unix(), 10)
	if !to.IsZero() {
		uri += "/" + strconv.FormatInt(to.Unix(), 10)
	}
	q := url.Values{}
	if direction != "" {
		q.Set("direction", string(direction))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if s := q.Encode(); s != "" {
		uri += "?" + s
	}

	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var list rowerr.List[statementRow]
	if err := c.do(req, &list, http.StatusOK); err != nil {
		return nil, err
	}
	out := make(StatementItems, len(list.Rows))
	for i := range list.Rows {
		out[i] = list.Rows[i].StatementItem
	}
	_ = seen.Rows(lostRows("", list.Lost)) // the caller makes it again

	return &statementPage{out, list.Lost, list.Len()}, nil
}

// StatementMaxLimit is the largest limit the spec allows for
// [Client.Statement].
const StatementMaxLimit = 500

// ErrStatementOrder is wrapped by the error [Client.StatementAll]
// yields when a page is not oldest first, as the spec describes
// direction=DOWN, or holds an operation outside the period it asked for.
// The iterator pages by the time of the newest operation on each page, so
// with such a page it would skip operations; it stops instead.
var ErrStatementOrder = errors.New("business: statement page is not oldest first")

// ErrStatementOverflow is matched by [*StatementOverflowError].
var ErrStatementOverflow = errors.New("business: statement has too many operations in one second")

// StatementOverflowError is yielded by [Client.StatementAll] for a
// second that holds [StatementMaxLimit] operations or more. The
// endpoint pages only by time, so the operations of that second past
// the first page cannot be fetched. The ones that could be fetched were
// yielded before the error.
type StatementOverflowError struct {
	// Second is the second that overflowed.
	Second time.Time
}

func (e *StatementOverflowError) Error() string {
	return fmt.Sprintf("business: %d or more operations at %s (%d); the statement cannot page within one second",
		StatementMaxLimit, e.Second.UTC().Format(time.RFC3339), e.Second.Unix())
}

// Is makes [errors.Is] match [ErrStatementOverflow].
func (e *StatementOverflowError) Is(target error) bool { return target == ErrStatementOverflow }

// ErrOperationRefRequired is returned by [Client.Operation] when both
// id and externalReference are empty or blank, or one of them is blank
// without being empty.
var ErrOperationRefRequired = errors.New("business: operation id or externalReference is required")

// Operation returns a single operation by Mono's id or by your
// externalReference; either one is enough, and an empty one is not
// sent. One of whitespace only is refused with [ErrOperationRefRequired]
// before the request. Useful for confirming that your payment really landed in the
// statement.
//
// An answer without an id or an amount, or with null for it, is an error
// wrapping [monobank.ErrEmptyResponse].
// https://corp-api.monobank.ua/docs/#operation/get-payment-from-statement
func (c *Client) Operation(ctx context.Context, id, externalReference string) (*StatementItem, error) {
	idBlank := strings.TrimSpace(id) == ""
	blankReference := strings.TrimSpace(externalReference) == ""
	switch {
	case idBlank && blankReference:
		return nil, ErrOperationRefRequired
	case idBlank && id != "":
		return nil, fmt.Errorf("%w: id is blank", ErrOperationRefRequired)
	case blankReference && externalReference != "":
		return nil, fmt.Errorf("%w: externalReference is blank", ErrOperationRefRequired)
	}
	q := url.Values{}
	if id != "" {
		q.Set("id", id)
	}
	if externalReference != "" {
		q.Set("externalReference", externalReference)
	}
	uri := "/ext/v1/statement?" + q.Encode()

	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var row statementRow
	if err := c.do(req, &row, http.StatusOK); err != nil {
		return nil, err
	}
	if blank(row.ID) {
		return nil, seen.Missing("id", noFieldError("id"))
	}
	if !row.hasAmount {
		return nil, seen.Missing("amount", noFieldError("amount"))
	}

	return &row.StatementItem, nil
}
