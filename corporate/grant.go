package corporate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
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
// After a timeout or a 5xx the grant may already be revoked. So it may after an
// answer without requestId, which is an error wrapping
// monobank.ErrEmptyResponse, and after one about another request, which is an
// error without a result: look for the grant with [Client.Grants]. An
// ExpiresAt of an unexpected JSON type reads as absent.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1grants~1revoke/post
//
// An empty or blank requestID, and one with spaces at its ends or a control
// character, returns [ErrEmptyID] before the request.
func (c *Client) RevokeGrant(ctx context.Context, requestID string) (*GrantRevokeResponse, error) {
	if err := checkRequestID(requestID); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(struct {
		RequestID string `json:"requestId"`
	}{requestID}, "corporate", ErrEmptyID)
	if err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, "/personal/corp/grants/revoke", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out GrantRevokeResponse
	if err := c.do(req, c.authMaker.New(""), lenient.Into(&out, "requestId").Once(), http.StatusOK); err != nil {
		return nil, err
	}
	if err := requireField(seen, "requestId", out.RequestID); err != nil {
		return &out, notsent.Openf("%w; the access may have been revoked, look for it in Grants", err)
	}
	if strings.TrimSpace(out.RequestID) != requestID {
		seen.Drop()

		return nil, notsent.Openf("%w; the operation may have been done, look for the access in Grants",
			jsonfield.Unusable(errors.New("corporate: the response is about another request")))
	}

	return &out, nil
}
