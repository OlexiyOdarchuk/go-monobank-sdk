package corporate

import (
	"context"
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
// A nil ExpiresAt means no expiry. A date that is not RFC 3339 is a decode
// error of the whole page.
type GrantInfo struct {
	RequestIDMask string     `json:"requestIdMask"`
	Name          string     `json:"name"`
	Permissions   string     `json:"permissions"`
	SendIDs       []string   `json:"sendIds"` // Only with permission j.
	GrantedAt     time.Time  `json:"grantedAt,omitzero"`
	ExpiresAt     *time.Time `json:"expiresAt"`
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
// The bank counts even invalid requests towards
// the limit of 10 requests per minute per X-Key-Id.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1grants/get
func (c *Client) Grants(ctx context.Context, limit int, cursor string) (*GrantsListResponse, error) {
	if limit < 0 || limit > 100 {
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
	if err := c.do(req, c.authMaker.New(""), &out, http.StatusOK); err != nil {
		return nil, err
	}
	// An empty cursor asks for the first page, so a caller that loops until
	// NextCursor is nil would start over instead of stopping.
	if out.NextCursor != nil && strings.TrimSpace(*out.NextCursor) == "" {
		out.NextCursor = nil
	}
	return &out, nil
}
