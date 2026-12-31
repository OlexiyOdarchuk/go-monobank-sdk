package corporate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// ErrInvalidGrantLimit means a nonzero page size is outside 1..100.
var ErrInvalidGrantLimit = errors.New("corporate: grant limit must be 1 to 100 or zero for the default")

// ErrInvalidGrantCursor means the supplied cursor contains only whitespace or
// is not UTF-8.
var ErrInvalidGrantCursor = errors.New("corporate: blank grant cursor")

// ErrGrantsUnreadable is returned by [Client.Grants] beside the page when a
// row of it is not a JSON object, or its nextCursor is not a text. The text
// names the rows. [Client.GrantsIter] ends with it.
var ErrGrantsUnreadable = errors.New("corporate: a part of the page of grants could not be read")

// GrantInfo describes an active grant. RequestIDMask contains only the first
// and last four characters. Keep the original request ID for [Client.RevokeGrant].
// GrantedAt is zero when the bank did not send it or it could not be read;
// check it with IsZero.
//
// ExpiresAt is nil only when the bank sends null, which the spec defines as no
// expiry. When the bank leaves the field out or sends a value that is not
// RFC 3339, the end is not known and ExpiresAt points to the zero time, so a
// check against the clock takes the grant as ended and never as one without
// an end; ExpiresAt.IsZero() tells it from a real date. This is how
// [Client.Grants] and [Client.GrantsIter] read an answer; json.Unmarshal into
// a GrantInfo follows the rules of encoding/json.
type GrantInfo struct {
	RequestIDMask string     `json:"requestIdMask"`
	Name          string     `json:"name"`
	Permissions   string     `json:"permissions"`
	SendIDs       []string   `json:"sendIds"` // Only with permission j.
	GrantedAt     time.Time  `json:"grantedAt,omitzero"`
	ExpiresAt     *time.Time `json:"expiresAt"`
	// ExpiresAtText is expiresAt as the bank sent it: the text, or the JSON of
	// a value of another type; empty for null and an absent field. It is not
	// part of the wire format. With a zero ExpiresAt it says what could not be
	// read; empty, that the field was absent (or an empty text).
	ExpiresAtText string `json:"-"`
}

// grantWire is the JSON of a [GrantInfo]. Its fields are read whatever their
// JSON type: an error would cost the caller the grant.
type grantWire struct {
	RequestIDMask lenient.Text    `json:"requestIdMask"`
	Name          lenient.Text    `json:"name"`
	Permissions   lenient.Text    `json:"permissions"`
	SendIDs       lenientTexts    `json:"sendIds"`
	GrantedAt     lenientTime     `json:"grantedAt"`
	ExpiresAt     json.RawMessage `json:"expiresAt"`
}

func (w grantWire) grant() GrantInfo {
	g := GrantInfo{
		RequestIDMask: string(w.RequestIDMask),
		Name:          string(w.Name),
		Permissions:   string(w.Permissions),
		SendIDs:       w.SendIDs,
		GrantedAt:     time.Time(w.GrantedAt),
	}
	g.ExpiresAt, g.ExpiresAtText = readExpiry(w.ExpiresAt)

	return g
}

func (w grantWire) LogValue() slog.Value { return w.grant().LogValue() }

func (w grantWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// grantsWire is the JSON of a [GrantsListResponse], with the rows still to be
// read one by one.
type grantsWire struct {
	Grants     []json.RawMessage `json:"grants"`
	NextCursor json.RawMessage   `json:"nextCursor"`
}

// page reads w. The error names what could not be read; the page has the rest.
// It has no [monobank.RowError] if the cursor is lost, as the list may go on.
func (w grantsWire) page() (*GrantsListResponse, error) {
	out := GrantsListResponse{Grants: make(GrantList, 0, len(w.Grants))}
	var lost []rowerr.Lost
	for i, row := range w.Grants {
		var g grantWire
		err := rowerr.NotObject(row)
		if err == nil {
			err = jsonfield.Unmarshal(row, &g)
		}
		if err != nil {
			lost = append(lost, rowerr.Lost{Index: i, Field: rowerr.FieldOf(err), Err: err})

			continue
		}
		out.Grants = append(out.Grants, g.grant())
	}
	err := rowerr.New("grants", lost, ErrGrantsUnreadable.Error()+": ", func(l rowerr.Lost) error {
		return fmt.Errorf("%w: row %d of %d: %w", ErrGrantsUnreadable, l.Index+1, len(w.Grants), l.Err)
	})
	if len(w.NextCursor) > 0 && json.Unmarshal(w.NextCursor, &out.NextCursor) != nil {
		out.NextCursor = nil
		err = rowerr.End(err, fmt.Errorf("%w: nextCursor, so the list may go on", ErrGrantsUnreadable))
	}
	// An empty cursor asks for the first page, so a caller that loops until
	// nil would start over.
	if out.NextCursor != nil && strings.TrimSpace(*out.NextCursor) == "" {
		out.NextCursor = nil
	}

	return &out, err
}

func (w grantsWire) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("grants_count", len(w.Grants)))
}

func (w grantsWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// lenientTexts is a list of texts that is left nil when it is not a list.
type lenientTexts []string

// UnmarshalJSON never fails.
func (t *lenientTexts) UnmarshalJSON(data []byte) error {
	var list []lenient.Text
	*t = nil
	if json.Unmarshal(data, &list) != nil || list == nil {
		return nil //nolint:nilerr // lenient on purpose
	}
	*t = make(lenientTexts, len(list))
	for i, v := range list {
		(*t)[i] = string(v)
	}

	return nil
}

// readExpiry reads expiresAt: nil for null, the zero time for a value that
// is not a date and for an absent field, whose data is empty. text is the
// value as sent.
func readExpiry(data json.RawMessage) (at *time.Time, text string) {
	if len(data) == 0 {
		return new(time.Time), ""
	}
	if string(data) == "null" {
		return nil, ""
	}
	if json.Unmarshal(data, &text) != nil {
		text = string(data)
	}
	var t lenientTime
	_ = t.UnmarshalJSON(data)

	return (*time.Time)(&t), text
}

// lenientTime is a time that is left zero when it cannot be read.
type lenientTime time.Time

// UnmarshalJSON never fails.
func (t *lenientTime) UnmarshalJSON(data []byte) error {
	var v time.Time
	if json.Unmarshal(data, &v) != nil {
		v = time.Time{}
	}
	*t = lenientTime(v)

	return nil
}

// LogValue omits names, identifiers and grant details. "expires" is false
// only for a grant without an end; an end that is not known counts as one.
func (g GrantInfo) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("sendIDs_count", len(g.SendIDs)), slog.Bool("expires", g.ExpiresAt != nil))
}

// Format uses the same masked view as [GrantInfo.LogValue].
func (g GrantInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, g.LogValue()) }

// GrantList masks the collection even when logged separately from its page.
type GrantList []GrantInfo

// LogValue reports only the number of grants.
func (l GrantList) LogValue() slog.Value { return slog.GroupValue(slog.Int("count", len(l))) }

// Format uses the same masked view as [GrantList.LogValue].
func (l GrantList) Format(f fmt.State, verb rune) { redact.Format(f, verb, l.LogValue()) }

// GrantsListResponse is one page, newest grants first. NextCursor is nil
// on the last page; [Client.Grants] also turns a blank one into nil. Pass a
// non-nil cursor unchanged to [Client.Grants].
type GrantsListResponse struct {
	Grants     GrantList `json:"grants"`
	NextCursor *string   `json:"nextCursor"`
}

// LogValue omits the cursor and all grant details.
func (p GrantsListResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("grants_count", len(p.Grants)), slog.Bool("has_next", p.NextCursor != nil))
}

// Format uses the same masked view as [GrantsListResponse.LogValue].
func (p GrantsListResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// Grants lists one page of active grants for the company. Pass an empty
// cursor for the first page and a limit of 1 to 100, or zero to use the
// bank default (100). A whitespace-only cursor returns [ErrInvalidGrantCursor].
// [Client.GrantsIter] reads all pages and keeps to the limit below.
//
// A row that is not a JSON object, null included, is not in the page, and the
// error beside the page has a [monobank.RowError] for it, which matches
// [ErrGrantsUnreadable] too; the other rows and the cursor are there, so a caller
// can go on. A nextCursor that cannot be read is an ErrGrantsUnreadable without a
// RowError: there may be more grants, and nothing leads to them. An answer without grants is an
// error wrapping monobank.ErrEmptyResponse, without a page. In the text
// fields of a row a number is kept as text, and a value of another type is
// left empty.
//
// The bank allows 10 requests per minute per X-Key-Id. Every HTTP request
// counts, invalid ones and automatic retries included, and with the default
// retry policy one call makes up to three attempts (see [monobank.WithRetry]).
// A limiter set with [monobank.WithRateLimiter] is waited on before each
// attempt, so it counts attempts rather than calls. A request that net/http's
// transport sends again by itself within an attempt, for example after a
// reused connection breaks, does not pass through the limiter.
//
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1grants/get
func (c *Client) Grants(ctx context.Context, limit int, cursor string) (*GrantsListResponse, error) {
	return c.grantsPage(ctx, limit, cursor, func(context.Context) error {
		c.grantsPace.note(time.Now())

		return nil
	})
}

// grantsPage calls pace before each attempt.
func (c *Client) grantsPage(ctx context.Context, limit int, cursor string, pace func(context.Context) error) (*GrantsListResponse, error) {
	if limit < 0 || limit > maxGrantsLimit {
		return nil, ErrInvalidGrantLimit
	}
	if cursor != "" && strings.TrimSpace(cursor) == "" {
		return nil, ErrInvalidGrantCursor
	}
	if err := reqtext.String(cursor, "cursor", "corporate", ErrInvalidGrantCursor); err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/personal/corp/grants", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	q := req.URL.Query()
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	req.URL.RawQuery = q.Encode()
	var wire grantsWire
	if err := c.do(req, pacedAuth{c.authMaker.New(""), pace}, &wire, http.StatusOK); err != nil {
		return nil, err
	}
	if wire.Grants == nil {
		return nil, seen.Missing("grants", nofield.Error("corporate: the response has no grants"))
	}
	page, err := wire.page()
	if err != nil {
		seen.Drop()
	}

	return page, err
}
