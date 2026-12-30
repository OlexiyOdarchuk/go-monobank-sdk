package corporate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// GrantRevokeResponse identifies the revoked grant. The spec gives
// no format for expiresAt, so ExpiresAt keeps the original string.
type GrantRevokeResponse struct {
	RequestID string `json:"requestId"`
	ExpiresAt string `json:"expiresAt"`
}

// LogValue hides the client's access identifier.
func (r GrantRevokeResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.String("requestId", redact.Secret(r.RequestID)), slog.String("expiresAt", r.ExpiresAt))
}

// Format uses the same masked view as [GrantRevokeResponse.LogValue].
func (r GrantRevokeResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// RevokeGrant gives up the company's access to a client's data.
// Pass the [TokenRequest.RequestID] of an active grant. The bank
// rejects unknown and inactive grants with HTTP 400.
//
// This is a company-level call. The request ID goes in the JSON
// body only, and X-Sign covers X-Time and the path.
//
// The request is sent once, without the client's automatic retries,
// even with monobank.WithUnsafeRetries: if the bank revoked the grant
// and only the answer was lost, a retry would be refused with 400
// "grant is not active" and report work that was done as a failure.
// After a timeout or a 5xx the grant may already be revoked.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1grants~1revoke/post
//
// An empty or blank requestID, and one with spaces at its ends or a control
// character, returns [ErrEmptyID] before the request.
func (c *Client) RevokeGrant(ctx context.Context, requestID string) (*GrantRevokeResponse, error) {
	if strings.TrimSpace(requestID) == "" {
		return nil, fmt.Errorf("%w: requestID", ErrEmptyID)
	}
	// The id is the one that X-Request-Id carries elsewhere, where the bank
	// trims the spaces around it and a control character is not valid.
	if strings.TrimSpace(requestID) != requestID || strings.ContainsFunc(requestID, unicode.IsControl) {
		return nil, fmt.Errorf("%w: requestID has spaces at its ends or control characters", ErrEmptyID)
	}
	body, err := json.Marshal(map[string]string{"requestId": requestID})
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, "/personal/corp/grants/revoke", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out GrantRevokeResponse
	if err := c.do(req, c.authMaker.New(""), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}
