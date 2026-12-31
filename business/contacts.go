package business

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/repeated"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// ErrNilRequest is returned from endpoints when a nil body
// is passed.
var ErrNilRequest = errors.New("business: request body is nil")

// ErrIdempotencyKeyRequired is returned by [Client.PreparePayment],
// [Client.CreateSalaryRegistry] and [Client.SubmitSalaryRegistryBatch]
// when the idempotencyKey argument is empty. The spec marks the
// idempotency-key header as required on all three endpoints (a UUID
// for the salary registries, 3–256 characters for payment prepare), so
// the SDK refuses to send a request without one. A key that is not
// empty is not this error: [Client.PreparePayment] refuses one outside
// 3–256 characters with [ErrInvalidRequest], and the salary calls refuse
// one that is not a UUID with [ErrInvalidRequest] too.
var ErrIdempotencyKeyRequired = errors.New("business: Idempotency-Key is required")

// ErrInvalidTimeRange is returned by [Client.Statement] and
// [Client.StatementAll] when the [from, to] window cannot be
// represented in the API URL: from.IsZero(), to is non-zero and not
// at least one whole second after from (Statement only; StatementAll
// reads a window within one second itself), or any time is in the far
// past (Unix < 0). StatementAll also returns it, along with
// bank.ErrInvalidTimeRange, for a to before from. Guards against
// accidentally querying the wrong window with the zero value of time.Time,
// which encodes to -62135596800.
var ErrInvalidTimeRange = errors.New("business: invalid time range")

// Limits of the contacts endpoints in the spec: limit is 1 to 500 (default
// 100) and offset at least 0 (default 0) on both, and query of the search is
// at least 3 characters.
const (
	maxContactsLimit     = 500
	minContactsOffset    = 0
	minSearchQueryLength = 3
)

// uuidLength is the length of a UUID in its canonical 8-4-4-4-12 form.
const uuidLength = 36

// checkContactsLimit refuses a limit above the largest page the spec allows.
// A limit of 0 or less is not checked: it is left out of the request, so the
// API default applies.
func checkContactsLimit(limit int) error {
	if limit > maxContactsLimit {
		return fmt.Errorf("%w: limit must be at most %d", ErrInvalidRequest, maxContactsLimit)
	}

	return nil
}

// checkContactsOffset refuses an offset below the spec's minimum. An offset of
// 0 is the default and is left out of the request.
func checkContactsOffset(offset int) error {
	if offset < minContactsOffset {
		return fmt.Errorf("%w: offset must be at least %d", ErrInvalidRequest, minContactsOffset)
	}

	return nil
}

// isUUID reports whether s is a UUID in the canonical form that the spec's
// format uuid names: 36 characters, hex digits in groups of 8, 4, 4, 4 and 12
// with a dash between the groups, in either case. The version and variant bits
// are not looked at, since the spec sets none. It works on bytes: every
// character of a valid UUID is ASCII, so a multi-byte character fails at its
// first byte.
func isUUID(s string) bool {
	if len(s) != uuidLength {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
				return false
			}
		}
	}

	return true
}

// checkUUID refuses a value that is not a UUID. The error names the field and
// never the value.
func checkUUID(field, v string) error {
	if !isUUID(v) {
		return fmt.Errorf("%w: %s must be a UUID", ErrInvalidRequest, field)
	}

	return nil
}

// checkContactIDs refuses the first id of the list that is not a UUID, naming
// it by its position counting from 1, never by its value.
func checkContactIDs(ids []string) error {
	for i, id := range ids {
		if !isUUID(id) {
			return fmt.Errorf("%w: ids: item %d must be a UUID", ErrInvalidRequest, i+1)
		}
	}

	return nil
}

// checkSearchQuery refuses a query shorter than the spec's minLength, which
// counts characters, as [checkLength] does. An empty query is not checked: the
// spec makes query optional, and it is left out of the request.
func checkSearchQuery(query string) error {
	if query != "" && utf8.RuneCountInString(query) < minSearchQueryLength {
		return fmt.Errorf("%w: query must be at least %d characters", ErrInvalidRequest, minSearchQueryLength)
	}

	return nil
}

// Contacts returns a page of the payroll-contacts directory. Pass
// limit=0 / offset=0 to use the API defaults (limit=100, offset=0). The
// spec allows a limit of at most 500 and an offset of at least 0: a larger
// limit and a negative offset are refused with [ErrInvalidRequest] before
// any request is made, and a limit of 0 or less is left out of the
// request. For free-form search use [Client.SearchContacts].
//
// An answer without contacts, or with null for it, is an error wrapping
// [monobank.ErrEmptyResponse], and not an empty list. A contact that cannot be
// read is left out, and a [monobank.RowError] comes beside the page. It counts
// for the offset of the next page.
// https://corp-api.monobank.ua/docs/#operation/get-salary-contacts
func (c *Client) Contacts(ctx context.Context, limit, offset int) (*ContactsPage, error) {
	answer, err := c.contacts(ctx, limit, offset)
	if err != nil {
		return nil, err
	}

	return answer.page(), lostRows("contacts", answer.Contacts.Lost)
}

func (c *Client) contacts(ctx context.Context, limit, offset int) (*contactsAnswer, error) {
	if err := checkContactsLimit(limit); err != nil {
		return nil, err
	}
	if err := checkContactsOffset(offset); err != nil {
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
	return c.readContacts(req)
}

// SearchContacts performs a full-text search across the payroll-
// contacts directory. query matches the INN (tax ID), IBAN, document
// number, full name, or card PAN. Pagination is limit/offset (0
// means API defaults).
//
// The spec asks for a query of at least 3 characters, a limit of at
// most 500 and an offset of at least 0. A query of 1 or 2 characters
// (counted as characters, not bytes), a limit above 500 and a negative
// offset are refused with [ErrInvalidRequest] before any request is made.
// An empty query is not refused: the spec makes it optional, and it is
// left out of the request, as is a limit of 0 or less.
//
// An answer without contacts is an error, and one that cannot be read is left
// out, as in [Client.Contacts].
// https://corp-api.monobank.ua/docs/#operation/search-salary-contacts
func (c *Client) SearchContacts(ctx context.Context, query string, limit, offset int) (*ContactsPage, error) {
	answer, err := c.searchContacts(ctx, query, limit, offset)
	if err != nil {
		return nil, err
	}

	return answer.page(), lostRows("contacts", answer.Contacts.Lost)
}

func (c *Client) searchContacts(ctx context.Context, query string, limit, offset int) (*contactsAnswer, error) {
	if err := checkSearchQuery(query); err != nil {
		return nil, err
	}
	if err := checkContactsLimit(limit); err != nil {
		return nil, err
	}
	if err := checkContactsOffset(offset); err != nil {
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
	return c.readContacts(req)
}

// readContacts sends req and reads the page of its answer.
func (c *Client) readContacts(req *http.Request) (*contactsAnswer, error) {
	ctx, seen := undocopt.Watch(req.Context())
	defer seen.Done()
	var out contactsAnswer
	if err := c.do(req.WithContext(ctx), &out, http.StatusOK); err != nil {
		return nil, err
	}
	if out.Contacts.Rows == nil {
		return nil, seen.Missing("contacts", noFieldError("contacts"))
	}
	_ = seen.Rows(lostRows("contacts", out.Contacts.Lost)) // the caller makes it again

	return &out, nil
}

// ContactByID returns a single contact by its UUID. The spec gives the
// id the format uuid, so an id that is not a UUID in its canonical form
// (36 characters, hex digits in either case, dashes after the 8th, 13th,
// 18th and 23rd) is refused with [ErrInvalidRequest] before any request is
// made. The error does not repeat the id.
//
// An answer without an id, or with a blank one, is an error wrapping
// [monobank.ErrEmptyResponse].
// https://corp-api.monobank.ua/docs/#operation/get-salary-contact-by-id
func (c *Client) ContactByID(ctx context.Context, id string) (*Contact, error) {
	if err := checkUUID("id", id); err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/ext/v1/salary-contacts/"+url.PathEscape(id), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out Contact
	if err := c.do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if blank(out.ID) {
		return nil, seen.Missing("id", noFieldError("id"))
	}

	return &out, nil
}

// CreateContact adds a new payroll contact to the directory. Either
// INN or the pair (DocumentType + DocumentNumber) is enough to
// identify the person. The spec requires neither and does not forbid both, so
// such a request goes to the bank. An INN, DocumentType or DocumentNumber of
// whitespace only, an INN that is not 10 digits, a document without its type or
// number and without an INN, an IBAN that has not the form of one, and a control
// character in any field are refused with [ErrInvalidRequest] before any request
// is made; the error never repeats a value.
// https://corp-api.monobank.ua/docs/#operation/create-salary-contact
func (c *Client) CreateContact(ctx context.Context, in *CreateContactRequest) error {
	if in == nil {
		return ErrNilRequest
	}
	if err := checkPersonValues("", in.INN, in.DocumentType, in.DocumentNumber, in.DocumentSeries, documentInstead); err != nil {
		return err
	}
	for _, f := range []struct{ name, value string }{
		{"firstName", in.FirstName},
		{"lastName", in.LastName},
		{"middleName", in.MiddleName},
		{"pan", in.PAN},
	} {
		if err := checkNoControl(f.name, f.value); err != nil {
			return err
		}
	}
	if in.IBAN != "" {
		if err := checkIBAN("iban", in.IBAN); err != nil {
			return err
		}
	}
	body, err := reqtext.Marshal(in, "business", ErrInvalidRequest)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/ext/v1/salary-contacts", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.do(req, nil, http.StatusOK, http.StatusNoContent)
}

// DeleteContact removes a contact by its UUID. For batch removal
// see [Client.DeleteContactsBatch]. An id that is not a UUID in its
// canonical form is refused with [ErrInvalidRequest] before any request
// is made, as in [Client.ContactByID].
//
// By default the request is repeated after a 5xx but 501 and 505, and after
// an attempt that got no answer ([monobank.WithRetry]). The bank may have deleted the contact
// then; the repeated attempt gets 404. DeleteContact returns nil for a 404 on a
// repeated attempt, since the contact is gone either way, and the 404
// error when the first attempt got it or the earlier ones were refused with
// 429. The 404 has to have an empty body or a JSON object; one with another
// body, or another 4xx on a repeated attempt, is returned wrapped in
// [ErrOutcomeUnknown]. After any other error the
// contact may or may not have been deleted; deleting it again is
// safe.
// https://corp-api.monobank.ua/docs/#operation/delete-salary-contact-by-id
func (c *Client) DeleteContact(ctx context.Context, id string) error {
	if err := checkUUID("id", id); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		"/ext/v1/salary-contacts/"+url.PathEscape(id), http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	return c.doDelete(req, http.StatusOK, http.StatusNoContent)
}

// ErrOutcomeUnknown is wrapped, together with the bank's answer, in
// the error of a request that an earlier attempt may have applied: it
// is not known whether the change was made. [Client.UploadPayslips] and
// [Client.SendPayslipsToMobile] also wrap it when the bank answered 200
// with a body that cannot be read. Read the state back before repeating or
// giving up on it. [monobank.MayHaveBeenDone] is true for it, and for other
// errors that leave the outcome open.
var ErrOutcomeUnknown = notsent.OpenSentinel("business: an earlier attempt may have applied the request")

// doDelete sends a DELETE of a single target, which is gone once any
// attempt succeeds, so a 404 on a repeated attempt is success.
func (c *Client) doDelete(req *http.Request, expected ...int) error {
	switch outcome, err := c.sendDelete(req, expected...); outcome {
	case repeated.Gone:
		return nil
	case repeated.Unknown:
		return fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
	default:
		return err
	}
}

func (c *Client) sendDelete(req *http.Request, expected ...int) (repeated.Outcome, error) {
	return repeated.Send(req, func(req *http.Request) error { return c.do(req, nil, expected...) })
}

// DeleteContactsBatch removes a batch of contacts by their UUIDs.
// Faster than a sequential loop of [Client.DeleteContact] — one
// HTTP request.
//
// The spec asks for at least one id, each with the format uuid. An empty or
// nil list returns [ErrNilRequest] and sends nothing. An id that is not a UUID
// in its canonical form is refused with [ErrInvalidRequest] before any request
// is made; the error names the position of the first such id, counting from 1,
// and does not repeat it.
//
// By default the request is repeated after a 5xx but 501 and 505, and after
// an attempt that got no answer ([monobank.WithRetry]). A 404 or another 4xx on
// a repeated attempt does not tell whether the earlier attempt deleted
// the contacts or one of the ids does not exist, so it is returned
// wrapped in [ErrOutcomeUnknown] as well as the
// [monobank.APIError]: look the contacts up ([Client.ContactByID])
// before acting on it. After any other error some or all of the
// contacts may have been deleted.
// https://corp-api.monobank.ua/docs/#operation/delete-salary-contacts-batch
func (c *Client) DeleteContactsBatch(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return ErrNilRequest
	}
	if err := checkContactIDs(ids); err != nil {
		return err
	}
	body, err := reqtext.Marshal(struct {
		IDs []string `json:"ids"`
	}{IDs: ids}, "business", ErrInvalidRequest)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		"/ext/v1/salary-contacts/batch", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	outcome, err := c.sendDelete(req, http.StatusOK, http.StatusNoContent)
	if outcome != repeated.Plain {
		return fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
	}

	return err
}
