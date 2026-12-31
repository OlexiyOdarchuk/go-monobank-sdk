// Package personal is the client for monobank's Personal Open API:
// a single individual, authorized by one X-Token issued at
// https://api.monobank.ua/.
//
// The [bank] package holds account and statement models shared with
// the corporate client. Personal payments have their own models here.
// All three payment calls require payments to be enabled for the token.
// [Client.CreatePayment] is sent once, whatever the retry options; its
// godoc says what to do when the outcome is unknown.
//
// Rate limits: the spec allows /personal/client-info and
// /personal/statement "не частіше ніж 1 раз у 60 секунд" each. It does
// not say whether the statement limit counts per account or per token;
// monobank support (December 2026) said it counts per token. The spec
// documents no Retry-After header. A 429 is retried like any transient
// failure, by default twice within about 1.5 s, and [monobank.WithRetry]
// caps every sleep at its maxDelay (30 s by default), so on their own
// retries do not wait out a 60-second limit — use
// [monobank.WithRateLimiter], or rely
// on the pacing [Client.TransactionsRange] applies between its own
// requests ([monobank.WithStatementPacing]).
//
// With [monobank.KeyedLimiter], all statement calls share one bucket,
// whatever the account, and each payment route has its own. ClientInfo
// and the other calls share the empty key. An explicit
// [monobank.WithLimiterKey] wins over the route default, so one
// KeyedLimiter used for several tokens needs an explicit key per token.
// A plain [monobank.Limiter] has one bucket for every call.
//
// The spec allows a statement window of up to 31 days + 1 hour
// (2682000 s) per call; monobank support (December 2026) said that
// limit is exact and does not depend on summer time. The SDK uses
// 31-day windows ([bank.MaxStatementWindow]) as a margin. For wider
// ranges use [Client.TransactionsRange] — it paginates transparently.
//
// Text that is not UTF-8 in a request, for example in windows-1251, is an error
// that names the field, and nothing is sent. It matches the error for that field
// or address, such as [ErrInvalidPurpose], or [ErrEmptyID] for an id.
package personal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/limitkey"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathid"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
)

// ErrInvalidWebHook is returned by [Client.SetWebHook] and
// [Client.SetWebHookWithFilter] when the address is empty or blank, cannot
// be parsed, is not an absolute http(s) URL with a host, or contains
// whitespace, userinfo, a fragment, or a host or port that cannot be, or
// may be read as another address (see [Client.SetWebHook]).
// [Client.SetWebHookWithFilter] returns it also
// when the filter is empty, blank, null or not valid JSON. The error text
// does not contain the address or the filter.
var ErrInvalidWebHook = errors.New("personal: invalid webhook address")

// ErrInsecureWebHook is returned by [Client.SetWebHook] and
// [Client.SetWebHookWithFilter] when the address is http:// on a host
// that is not loopback: statement events would travel to it in plain
// text. The error text does not contain the address.
var ErrInsecureWebHook = errors.New("personal: webhook address must be https for non-loopback hosts")

// errEmptyAccountID is ErrEmptyID with the name of the argument, so that it
// is told from the empty payment id of [Client.PaymentStatus].
var errEmptyAccountID = fmt.Errorf("%w: accountID", ErrEmptyID)

// checkAccountID refuses an account id that cannot be a part of the path.
func checkAccountID(id string) error {
	if pathid.Invalid(id) {
		return errEmptyAccountID
	}

	return reqtext.String(id, "accountID", "personal", ErrEmptyID)
}

// Client is the Open API client with a personal token.
type Client struct {
	c monobank.Client

	// now and sleep are test seams for the range helpers; nil means
	// time.Now and a context-aware timer.
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}

	return time.Now()
}

func (c *Client) pause(ctx context.Context, d time.Duration) error {
	if c.sleep != nil {
		return c.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// statementFetcher returns the fetch closure the range helpers hand to
// [bank.DrainWindow]. It spaces consecutive requests by the client's
// [monobank.Client.StatementPacing]; the first request is not delayed.
// The interval counts from the end of a call, not from its start: the
// client may have retried it, and the bank's limit applies to the last
// request it got.
func (c *Client) statementFetcher(ctx context.Context, accountID string) bank.StatementFetcher {
	every := c.c.StatementPacing()
	var last time.Time

	return func(from, to time.Time) (bank.Transactions, error) {
		if every > 0 && !last.IsZero() {
			if d := every - c.clock().Sub(last); d > 0 {
				if err := c.pause(ctx, d); err != nil {
					return nil, err
				}
			}
		}
		page, err := c.statementPage(ctx, accountID, from, to)
		last = c.clock()
		if err != nil {
			return nil, err
		}

		return page.All, nil
	}
}

// New returns a [Client] with the given personal token. Extra options
// (HTTP client, retry policy, base URL for tests) are forwarded to
// the base [monobank.New].
//
//	cli := personal.New(os.Getenv("MONO_TOKEN"))
//	info, err := cli.ClientInfo(ctx)
func New(token string, opts ...monobank.Option) *Client {
	base := []monobank.Option{monobank.WithAuth(auth.NewPersonal(token))}
	c := &Client{c: monobank.New(append(base, opts...)...)}
	undocopt.Install(&c.c, undocumented)

	return c
}

// Close releases the client's background resources (see
// [monobank.Client.Close]). Safe to defer right after [New].
func (c *Client) Close() error { return c.c.Close() }

// ClientInfo returns what the bank knows about the authorized user
// (name, accounts, jars). Rate limit per the spec: "не частіше ніж 1
// раз у 60 секунд". An answer without clientId, {} and null included, is
// an error wrapping [monobank.ErrEmptyResponse]; the [bank.ClientInfo]
// beside it holds what could be read. An optional field of an unexpected JSON
// type reads as absent; a list of accounts, jars or managed clients, or an id
// in it, that cannot be read is an error.
// https://api.monobank.ua/docs/#tag/Klientski-personalni-dani/paths/~1personal~1client-info/get
func (c *Client) ClientInfo(ctx context.Context) (*bank.ClientInfo, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/personal/client-info", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out bank.ClientInfo
	if err := c.do(req, lenient.Into(&out, lenient.ClientInfo("clientId")...), http.StatusOK); err != nil {
		return nil, err
	}
	// Here and not in bank.ClientInfo: the corporate API leaves clientId
	// out under some permissions.
	if strings.TrimSpace(out.ID) == "" {
		return &out, seen.Missing("clientId", nofield.Error("personal: the response has no clientId"))
	}

	return &out, nil
}

// maxStatementPeriod is the longest period of one call: "31 доба + 1 година
// (2682000 секунд)".
const maxStatementPeriod = 2_682_000

// checkPeriod refuses a period that the bank does not serve in one call, in
// the whole seconds that are sent, and a from that was not set (see
// [statement.CheckFrom]). A zero to is
// the bank's clock, so only the bank can check that one.
func checkPeriod(from, to time.Time) error {
	if err := statement.CheckFrom(from); err != nil {
		return err
	}
	if to.IsZero() {
		return nil
	}
	lo, hi := from.Unix(), to.Unix()
	if hi <= lo {
		return fmt.Errorf("%w: to (%d) is not after from (%d)", bank.ErrInvalidTimeRange, hi, lo)
	}
	// Unsigned, because the difference may not fit int64.
	if uint64(hi)-uint64(lo) > maxStatementPeriod { //nolint:gosec // G115: the wraparound is intended
		return fmt.Errorf("%w: %d..%d is longer than %d s, the most one call covers; TransactionsRange reads longer periods",
			bank.ErrInvalidTimeRange, lo, hi, maxStatementPeriod)
	}

	return nil
}

// Transactions returns statement entries for account accountID
// within [from, to] (inclusive). accountID is an account or jar id
// from [bank.ClientInfo], or "0" for the default account; an empty or blank one
// returns [ErrEmptyID] and nothing is sent. A zero to
// omits the {to} segment, which the spec defines as "until now". The
// bank returns at most [bank.StatementMaxRows] transactions per call
// over at most 31 days + 1 hour; monobank support (December 2026) said
// that limit is exact and does not depend on summer time. Use
// [Client.TransactionsRange] to read all pages, even for a short but
// busy period. Rate limit: 1 call per 60 s per token.
//
// A from that is not after 1970-01-01 UTC (an unset one), and a to that is not after from in whole seconds or is more than
// 2682000 s after it, is an error matching [bank.ErrInvalidTimeRange], and
// nothing is sent. A period with a zero to is not checked: it ends by the
// bank's clock.
//
// An answer of null, not a list, is an error wrapping
// [monobank.ErrEmptyResponse]. A row without id, time or amount is an error
// that names its place in the answer. A
// row whose id or time cannot be read is an error too. One with an amount
// or a currency code that cannot be read is left out, and the other rows come
// with an error matching [bank.ErrStatementRowsUnreadable]. Another field of an
// unexpected JSON type reads as absent.
//
// The rows do not carry the account currency, so Amount and Balance
// may come with a zero Code; [bank.Transaction] says when, and
// [bank.Transactions.SetAccountCurrency] sets it.
// https://api.monobank.ua/docs/#tag/Klientski-personalni-dani/paths/~1personal~1statement~1{account}~1{from}~1{to}/get
func (c *Client) Transactions(ctx context.Context, accountID string, from, to time.Time) (bank.Transactions, error) {
	page, err := c.statementPage(ctx, accountID, from, to)
	if err != nil {
		return nil, err
	}

	return page.Rows, page.Refused()
}

func (c *Client) statementPage(ctx context.Context, accountID string, from, to time.Time) (*statement.Page, error) {
	if err := checkAccountID(accountID); err != nil {
		return nil, err
	}
	if err := checkPeriod(from, to); err != nil {
		return nil, err
	}
	uri := "/personal/statement/" + url.PathEscape(accountID) +
		"/" + strconv.FormatInt(from.Unix(), 10)
	if !to.IsZero() {
		uri += "/" + strconv.FormatInt(to.Unix(), 10)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req = req.WithContext(limitkey.With(ctx, "/personal/statement"))
	out := new(statement.Page)
	if err := c.do(req, out, http.StatusOK); err != nil {
		return nil, err
	}

	return out, nil
}

// TransactionsRange returns the statement for an arbitrary range,
// newest transaction first. It slices the range into consecutive 31-day
// windows ([bank.MaxStatementWindow]) and reads them from to backwards.
//
// An empty or blank accountID returns [ErrEmptyID], before the range is looked at.
//
// A zero to means "until now". Both bounds are inclusive and counted in
// whole Unix seconds, as the API counts them: fractions of a second are
// dropped, and to equal to from returns the transactions of that
// second. If from is not after 1970-01-01 UTC or to is before from (with a zero to, if from is in
// the future), the error matches [bank.ErrInvalidTimeRange] and nothing is
// fetched.
//
// A to more than an hour ahead of the clock is cut to that hour, because
// the bank refuses a window that starts in the future; a from past it is
// [bank.ErrInvalidTimeRange]. So if the clock is more than an hour behind,
// rows newer than that hour are not returned, and there is no error, even
// when to comes from elsewhere (a webhook, a database, the last row).
//
// The rows that cannot be read are left out, and an error matching
// [bank.ErrStatementRowsUnreadable] comes at the end, after the rest of the
// range. If the error matches nothing else, no other row is missing, and there
// is no need to call again.
//
// The spec allows one statement call per 60 s, so consecutive requests
// of one range call are spaced by [monobank.WithStatementPacing]
// (default [monobank.DefaultStatementPacing]): a weekly range is 1
// request, a quarterly one 3-4 requests and about as many minutes,
// unless a page is full (each full page needs another request within
// the same window). The wait honors ctx.
//
// On error the transactions fetched before the failure are returned
// together with the error, so a caller can keep them. Rows come newest
// first, so only rows at the time of the last one or older are missing:
// call again with the same from and with to set to the time of the last
// row, and drop the rows of that second you already have. Wait at least
// 60 s first: pacing works within one call, so a new one sends its first
// request at once and can get 429.
//
// A 400 "Value field 'to' out of bounds" can mean the window ends
// before the account was opened, according to the corporate spec.
// The SDK returns this error even after delivering rows because it
// cannot reliably distinguish the end of history from an invalid range.
//
// When one second holds [bank.StatementMaxRows] transactions or more,
// a retry does not help: the rest of that second cannot be fetched, and
// the error matches [bank.ErrStatementOverflow] (see
// [bank.DrainWindow]).
//
// Consecutive windows do not overlap: the API window is inclusive on
// both ends, so the next window ends a second before the previous one
// starts. No request has from equal to to, which the bank answers with
// 400 ("Value 'to' must be greater than 'from'").
func (c *Client) TransactionsRange(ctx context.Context, accountID string, from, to time.Time) (bank.Transactions, error) {
	if err := checkAccountID(accountID); err != nil {
		return nil, err
	}
	now := c.clock()
	if to.IsZero() {
		to = now
	}
	var all bank.Transactions
	_, err := statement.Range(ctx, from, to, now, c.statementFetcher(ctx, accountID),
		func(tx bank.Transaction) bool {
			all = append(all, tx)

			return true
		})

	return all, err
}

// webhookRequest is the body of POST /personal/webhook. Filter is not a
// field of the bank's API: only [Client.SetWebHookWithFilter] sets it, and
// without it the body is the bank's.
type webhookRequest struct {
	WebHookURL string          `json:"webHookUrl"`
	Filter     json.RawMessage `json:"filter,omitempty"`
}

// SetWebHook subscribes the given URI to StatementItem events.
//
// uri must be https, or http on localhost or a loopback IP, without
// userinfo, a fragment or whitespace. Otherwise nothing is sent and the error matches
// [ErrInsecureWebHook] (http on another host) or [ErrInvalidWebHook].
// Neither error contains the uri, whose path may hold a secret. An empty
// or blank uri is an [ErrInvalidWebHook] too: to the bank it means "remove
// the webhook", which is [Client.DeleteWebHook].
//
// uri is sent as it is written. One that may be read as another address is
// an [ErrInvalidWebHook]: with a backslash or text that is not UTF-8; with a
// % in the host, or a character outside ASCII there that is not a letter, a
// digit or a mark, or is invisible or full-width; with a part of the host that
// mixes left-to-right and right-to-left scripts; or with a path segment "."
// or ".." (also written with %2e). A name that is refused, or that has a
// letter clients read differently (ß), can be given in its xn-- form.
//
// Per the spec, Mono first sends a GET to the URI and the server must
// answer "строго HTTP статус-кодом 200"; only then do POST events
// start. Each event must be answered with 200 within 5 s, otherwise
// Mono retries after 60 and 600 s, and if the third attempt also gets
// no answer the webhook is switched off. Bank support confirmed it
// (2026-12-30): after three failed deliveries it has to be registered
// again with this call to receive later transactions.
//
// monobank support (December 2026) said a 200 answer to
// POST /personal/webhook means the address was accepted and saved, and
// later events go to it. Support also said no test request is sent when
// the personal address is set; a server that answers a GET with 200
// anyway does no harm.
//
// Nothing in the answer is needed: an empty body or any JSON value without an
// error is a success. Another body, such as an HTML page, is an error that says
// that the operation may have been done.
// https://api.monobank.ua/docs/#tag/Klientski-personalni-dani/paths/~1personal~1webhook/post
func (c *Client) SetWebHook(ctx context.Context, uri string) error {
	if err := checkWebHookURI(uri); err != nil {
		return refusedWebHook(ctx, err)
	}

	return c.postWebHook(ctx, uri, nil)
}

// SetWebHookWithFilter is [Client.SetWebHook] for a relay: it also sends
// filter, which narrows the events the relay passes to uri. The body is
// {"webHookUrl": uri, "filter": filter}. The filter is not a field of the
// bank's API: a plain bank ignores or refuses an unknown field, so use this
// with the base URL of a relay (see [monobank.WithBaseURL] and the package
// webhook/relay), and [Client.SetWebHook] for the bank itself.
//
// filter is a JSON value that the SDK does not read; the relay gets the same
// JSON value, though whitespace and escapes (<, >, &, U+2028, U+2029) may
// differ. A relay's filter is its Filter type marshaled with encoding/json,
// or JSON written by hand. Filter.Validate of the relay package checks the
// rules of a filter; json.Marshal of a Filter does not, so call Validate
// first to learn of a mistake before the relay does. A filter the relay does
// not accept is answered with 400 BAD_FILTER, and one outside the key's
// scope with 403 OUT_OF_SCOPE. Both come back as a [*monobank.APIError]
// with the status, the code in [monobank.APIError.ErrorCode] and the text in
// [monobank.APIError.ErrorDescription].
//
//	filter, err := json.Marshal(relay.Filter{Direction: relay.Credit})
//	if err != nil { return err }
//	err = cli.SetWebHookWithFilter(ctx, "https://budget.example/mono/"+secret, filter)
//	var apiErr *monobank.APIError
//	if errors.As(err, &apiErr) {
//	    switch apiErr.ErrorCode {
//	    case "BAD_FILTER": // the relay does not accept the filter
//	    case "OUT_OF_SCOPE": // the key does not cover it
//	    }
//	}
//
// SetWebHook with the same address keeps the filter the relay already has,
// so a program that sets its webhook at each start does not widen it. To
// receive every event again, send the zero filter, {}: it is a filter like
// any other and is accepted.
//
// uri is checked as in [Client.SetWebHook], and first: a refused address
// gives the same error, whatever the filter is. An empty, blank or null
// filter is refused with [ErrInvalidWebHook] and nothing is sent, because
// that is a request without a filter member, which is [Client.SetWebHook];
// so is text that is not valid JSON. The error text holds neither the
// address nor the filter.
//
// The request is the one of SetWebHook: a POST with no idempotency key,
// which the client sends once, and retries only with
// [monobank.WithUnsafeRetries].
func (c *Client) SetWebHookWithFilter(ctx context.Context, uri string, filter json.RawMessage) error {
	if err := checkWebHookURI(uri); err != nil {
		return refusedWebHook(ctx, err)
	}
	if err := checkWebHookFilter(filter); err != nil {
		return refusedWebHook(ctx, err)
	}

	return c.postWebHook(ctx, uri, filter)
}

// refusedWebHook reports to the caller's tracker, if any, that an error of
// the two checks below means that nothing was sent, and returns it as it
// is. Their texts hold neither the address nor the filter.
func refusedWebHook(ctx context.Context, err error) error {
	notsent.Report(ctx, err, err.Error())

	return err
}

// checkWebHookURI refuses an address that SetWebHook and SetWebHookWithFilter
// do not send.
func checkWebHookURI(uri string) error {
	// To the bank an empty address means "remove the webhook", so an
	// unset variable must not get that far.
	if strings.TrimSpace(uri) == "" {
		return fmt.Errorf("%w: it is empty (DeleteWebHook removes the webhook)", ErrInvalidWebHook)
	}

	return webhookurl.Check(uri, ErrInvalidWebHook, ErrInsecureWebHook)
}

// checkWebHookFilter refuses what is not a filter to send. Nothing of it is
// quoted: a filter can hold account ids. The whitespace trimmed for the
// empty and null cases is the whitespace of JSON, no more, because the bytes
// that are sent are the original ones: what encoding/json would refuse to
// marshal must be refused here.
func checkWebHookFilter(filter json.RawMessage) error {
	trimmed := bytes.Trim(filter, " \t\r\n")
	switch {
	case len(trimmed) == 0:
		return fmt.Errorf("%w: the filter is empty (SetWebHook sends no filter)", ErrInvalidWebHook)
	case bytes.Equal(trimmed, []byte("null")):
		return fmt.Errorf("%w: the filter is null (SetWebHook sends no filter)", ErrInvalidWebHook)
	case !json.Valid(filter):
		return fmt.Errorf("%w: the filter is not valid JSON", ErrInvalidWebHook)
	}

	return nil
}

// DeleteWebHook switches the webhook off. It sends the same request as
// [Client.SetWebHook] with an empty webHookUrl, which the spec defines as
// switching off; the field is required even then.
//
// Repeating the call ends in the same state, but it is a POST, so the
// client retries it only with [monobank.WithUnsafeRetries]; otherwise it is
// sent once.
// https://api.monobank.ua/docs/#tag/Klientski-personalni-dani/paths/~1personal~1webhook/post
func (c *Client) DeleteWebHook(ctx context.Context) error {
	return c.postWebHook(ctx, "", nil)
}

// postWebHook sends uri as is; an empty one removes the webhook. A nil
// filter is left out of the body.
func (c *Client) postWebHook(ctx context.Context, uri string, filter json.RawMessage) error {
	body, err := reqtext.Marshal(webhookRequest{WebHookURL: uri, Filter: filter}, "personal", ErrInvalidWebHook)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/personal/webhook", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	return c.do(req, new(errcode.Unneeded), http.StatusOK, http.StatusNoContent)
}

// do is [monobank.Client.Do] of this package: an errCode, an errorCode or an
// errorDescription in the answer is an error whatever stands beside it, see
// package errcode.
func (c *Client) do(req *http.Request, v any, statuses ...int) error {
	*req = *req.WithContext(errcode.Strict(req.Context()))

	return c.c.Do(req, v, statuses...)
}
