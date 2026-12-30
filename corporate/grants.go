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

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// ErrInvalidGrantLimit means a nonzero page size is outside 1..100.
var ErrInvalidGrantLimit = errors.New("corporate: grant limit must be 1 to 100 or zero for the default")

// ErrInvalidGrantCursor means the supplied cursor contains only whitespace.
var ErrInvalidGrantCursor = errors.New("corporate: blank grant cursor")

// GrantInfo describes an active grant. RequestIDMask contains only the first
// and last four characters. Keep the original request ID for [Client.RevokeGrant].
// GrantedAt is zero when the bank did not send it or it could not be read;
// check it with IsZero.
//
// ExpiresAt is nil when the bank sends null, which the spec defines as no
// expiry, or leaves the field out; the two are not told apart. When the bank
// sends a value that is not RFC 3339, ExpiresAt points to the zero time, so a
// check against the clock takes the grant as ended and never as one without
// an end; ExpiresAt.IsZero() tells it from a real date.
type GrantInfo struct {
	RequestIDMask string     `json:"requestIdMask"`
	Name          string     `json:"name"`
	Permissions   string     `json:"permissions"`
	SendIDs       []string   `json:"sendIds"` // Only with permission j.
	GrantedAt     time.Time  `json:"grantedAt,omitzero"`
	ExpiresAt     *time.Time `json:"expiresAt"`
	// ExpiresAtText is expiresAt as the bank sent it: the text, or the JSON of
	// a value of another type; empty for null and an absent field. It is not
	// part of the wire format. It says what an unreadable ExpiresAt was.
	ExpiresAtText string `json:"-"`
}

// UnmarshalJSON implements json.Unmarshaler. GrantedAt and ExpiresAt are read
// leniently: a page is decoded as a whole, so an error would cost the caller
// every grant of it.
func (g *GrantInfo) UnmarshalJSON(data []byte) error {
	// encoding/json puts the name of the type into its errors, which are
	// read by the user of the SDK, so the local type takes the public one.
	type GrantInfo struct {
		RequestIDMask string          `json:"requestIdMask"`
		Name          string          `json:"name"`
		Permissions   string          `json:"permissions"`
		SendIDs       []string        `json:"sendIds"`
		GrantedAt     lenientTime     `json:"grantedAt"`
		ExpiresAt     json.RawMessage `json:"expiresAt"`
	}
	r := GrantInfo{g.RequestIDMask, g.Name, g.Permissions, g.SendIDs, lenientTime(g.GrantedAt), nil}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	g.RequestIDMask, g.Name, g.Permissions, g.SendIDs = r.RequestIDMask, r.Name, r.Permissions, r.SendIDs
	g.GrantedAt = time.Time(r.GrantedAt)
	if len(r.ExpiresAt) > 0 { // the field is there
		g.ExpiresAt, g.ExpiresAtText = readExpiry(r.ExpiresAt)
	}

	return nil
}

// readExpiry reads expiresAt: nil for null, the zero time for a value that
// is not a date. text is the value as sent.
func readExpiry(data json.RawMessage) (at *time.Time, text string) {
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

// LogValue omits names, identifiers and grant details.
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
	return c.grantsPage(ctx, limit, cursor, c.grantsPace.note)
}

// grantsPage calls pace before each attempt.
func (c *Client) grantsPage(ctx context.Context, limit int, cursor string, pace func(context.Context) error) (*GrantsListResponse, error) {
	if limit < 0 || limit > maxGrantsLimit {
		return nil, ErrInvalidGrantLimit
	}
	if cursor != "" && strings.TrimSpace(cursor) == "" {
		return nil, ErrInvalidGrantCursor
	}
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
	var out GrantsListResponse
	if err := c.do(req, pacedAuth{c.authMaker.New(""), pace}, &out, http.StatusOK); err != nil {
		return nil, err
	}
	// An empty cursor asks for the first page, so a caller that loops until
	// NextCursor is nil would start over instead of stopping.
	if out.NextCursor != nil && strings.TrimSpace(*out.NextCursor) == "" {
		out.NextCursor = nil
	}
	return &out, nil
}
