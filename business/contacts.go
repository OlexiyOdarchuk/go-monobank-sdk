package business

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"unicode/utf8"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// ErrNilRequest is returned from endpoints when a nil body
// is passed.
var ErrNilRequest = errors.New("business: request body is nil")

// ErrIdempotencyKeyRequired is returned by [Client.PreparePayment],
// [Client.CreateSalaryRegistry] and [Client.SubmitSalaryRegistryBatch]
// when the idempotencyKey argument is empty. The spec marks the
// idempotency-key header as required on all three endpoints (a UUID
// for the salary registries, 3–256 characters for payment prepare), so
// the SDK refuses to send a request without one.
var ErrIdempotencyKeyRequired = errors.New("business: Idempotency-Key is required")

// ErrInvalidTimeRange is returned by [Client.Statement] and
// [Client.StatementAll] when the [from, to] window cannot be
// represented in the API URL: from.IsZero(), to is non-zero and not
// at least one whole second after from (Statement only; StatementAll
// reads a window within one second itself), or any time is in the far
// past (Unix < 0). Guards against accidentally querying the wrong window
// with the zero value of time.Time, which encodes to -6795364578.
var ErrInvalidTimeRange = errors.New("business: invalid time range")

// Limits of the contacts endpoints in the spec: limit is 1 to 500 (default
// 100) on both, and query of the search is at least 3 characters.
const (
	maxContactsLimit     = 500
	minSearchQueryLength = 3
)

// checkContactsLimit refuses a limit above the largest page the spec allows.
// A limit of 0 or less is not checked: it is left out of the request, so the
// API default applies.
func checkContactsLimit(limit int) error {
	if limit > maxContactsLimit {
		return fmt.Errorf("%w: limit must be at most %d", ErrInvalidPaymentRequest, maxContactsLimit)
	}

	return nil
}

// checkSearchQuery refuses a query shorter than the spec's minLength, which
// counts characters, as [checkLength] does. An empty query is not checked: the
// spec makes query optional, and it is left out of the request.
func checkSearchQuery(query string) error {
	if query != "" && utf8.RuneCountInString(query) < minSearchQueryLength {
		return fmt.Errorf("%w: query must be at least %d characters", ErrInvalidPaymentRequest, minSearchQueryLength)
	}

	return nil
}

// Contacts returns a page of the payroll-contacts directory. Pass
// limit=0 / offset=0 to use the API defaults (limit=100). The spec
// allows a limit of at most 500: a larger one is refused with
// [ErrInvalidPaymentRequest] before any request is made, and a limit of 0 or
// less is left out of the request. For free-form search use
// [Client.SearchContacts].
// https://corp-api.monobank.ua/docs/#operation/get-salary-contacts
func (c *Client) Contacts(ctx context.Context, limit, offset int) (*ContactsPage, error) {
	if err := checkContactsLimit(limit); err != nil {
		return nil, err
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	uri := "/ext/v1/salary-contacts"
	if s := q.Encode(); s != "" {
		uri += "?" + s
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out ContactsPage
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchContacts performs a full-text search across the payroll-
// contacts directory. query matches the INN (tax ID), IBAN, document
// number, full name, or card PAN. Pagination is limit/offset (0
// means API defaults).
//
// The spec asks for a query of at least 3 characters and a limit of at
// most 500. A query of 1 or 2 characters (counted as characters, not
// bytes) and a limit above 500 are refused with [ErrInvalidPaymentRequest]
// before any request is made. An empty query is not refused: the spec makes
// it optional, and it is left out of the request, as is a limit of 0 or less.
// https://corp-api.monobank.ua/docs/#operation/search-salary-contacts
func (c *Client) SearchContacts(ctx context.Context, query string, limit, offset int) (*ContactsPage, error) {
	if err := checkSearchQuery(query); err != nil {
		return nil, err
	}
	if err := checkContactsLimit(limit); err != nil {
		return nil, err
	}
	q := url.Values{}
	if query != "" {
		q.Set("query", query)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	uri := "/ext/v1/salary-contacts/search"
	if s := q.Encode(); s != "" {
		uri += "?" + s
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out ContactsPage
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// ContactByID returns a single contact by its UUID.
// https://corp-api.monobank.ua/docs/#operation/get-salary-contact-by-id
func (c *Client) ContactByID(ctx context.Context, id string) (*Contact, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/ext/v1/salary-contacts/"+url.PathEscape(id), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out Contact
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateContact adds a new payroll contact to the directory. Either
// INN or the pair (DocumentType + DocumentNumber) is enough to
// identify the person.
// https://corp-api.monobank.ua/docs/#operation/create-salary-contact
func (c *Client) CreateContact(ctx context.Context, in *CreateContactRequest) error {
	if in == nil {
		return ErrNilRequest
	}
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v1/salary-contacts", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.c.Do(req, nil, http.StatusOK)
}

// DeleteContact removes a contact by its UUID. For batch removal
// see [Client.DeleteContactsBatch].
//
// With retries on ([monobank.WithRetry]), a 5xx can come from a proxy
// after the bank has deleted the contact; the repeated attempt then
// gets 404. DeleteContact returns nil for a 404 on a repeated attempt,
// since the contact is gone either way, and the 404 error only when the
// first attempt got it. After any other error the contact may or may
// not have been deleted; deleting it again is safe.
// https://corp-api.monobank.ua/docs/#operation/delete-salary-contact-by-id
func (c *Client) DeleteContact(ctx context.Context, id string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		"/ext/v1/salary-contacts/"+url.PathEscape(id), http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	return c.doDelete(req, http.StatusOK)
}

// ErrOutcomeUnknown is wrapped, together with the bank's answer, in
// the error of a request that an earlier attempt may have applied: it
// is not known whether the change was made. Read the state back before
// repeating or giving up on it.
var ErrOutcomeUnknown = errors.New("business: an earlier attempt may have applied the request")

// attemptsKey keys the per-call attempt counter in a request's
// context.
type attemptsKey struct{}

// countAttempt is the request hook [New] chains after the caller's
// own. Client.Do calls the hook once per attempt, right before the
// request is sent, so it counts sends; a caller's hook or doer that
// reads the body does not. Every way the count can go wrong leaves it
// too low (a hook-less Client, a context replaced by one not derived
// from it, a resend inside the transport), and a low count only keeps
// a 404 an error.
func countAttempt(r *http.Request) {
	if n, ok := r.Context().Value(attemptsKey{}).(*atomic.Int32); ok {
		n.Add(1)
	}
}

// sendCounted sends req through c.c.Do and reports whether it was sent
// more than once.
func (c *Client) sendCounted(req *http.Request, expected ...int) (repeated bool, err error) {
	var attempts atomic.Int32
	req = req.WithContext(context.WithValue(req.Context(), attemptsKey{}, &attempts))
	err = c.c.Do(req, nil, expected...)

	return attempts.Load() > 1, err
}

// doDelete sends a DELETE of a single target, which is gone once any
// attempt succeeds, so a 404 on a repeated attempt is success.
func (c *Client) doDelete(req *http.Request, expected ...int) error {
	repeated, err := c.sendCounted(req, expected...)
	if repeated && errors.Is(err, monobank.ErrNotFound) {
		return nil
	}

	return err
}

// DeleteContactsBatch removes a batch of contacts by their UUIDs.
// Faster than a sequential loop of [Client.DeleteContact] — one
// HTTP request.
//
// With retries on ([monobank.WithRetry]), a 404 on a repeated attempt
// does not tell whether the earlier attempt deleted the contacts or one
// of the ids does not exist, so it is returned wrapped in
// [ErrOutcomeUnknown] as well as the 404 [monobank.APIError]: look the
// contacts up ([Client.ContactByID]) before acting on it. After any
// other error some or all of the contacts may have been deleted.
// https://corp-api.monobank.ua/docs/#operation/delete-salary-contacts-batch
func (c *Client) DeleteContactsBatch(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return ErrNilRequest
	}
	body, err := json.Marshal(struct {
		IDs []string `json:"ids"`
	}{IDs: ids})
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		"/ext/v1/salary-contacts/batch", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	repeated, err := c.sendCounted(req, http.StatusOK)
	if repeated && errors.Is(err, monobank.ErrNotFound) {
		return fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
	}

	return err
}
