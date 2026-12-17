package corporate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Settings is the payload of /personal/corp/settings: the profile of
// the company registered with Mono. Permission is the list of
// permissions the service may request in [Client.Auth], one letter
// each: "spf" is [auth.PermSt], [auth.PermPI] and [auth.PermFOP]. See
// [auth.Permission] for the other letters. Webhook is the currently
// configured URL (nil when none is set).
type Settings struct {
	// ID is the id of the company's key, the value of X-Key-Id.
	ID         string  `json:"id,omitempty"`
	Pubkey     string  `json:"pubkey"`
	Name       string  `json:"name"`
	Permission string  `json:"permission"`
	Logo       string  `json:"logo"`
	Webhook    *string `json:"webhook"`
}

// GetSettings returns the profile of the company registered with the
// bank. Useful for diagnostics (which permissions are approved, and
// whether the webhook is configured).
//
// This is a company-level call: it has no X-Request-Id, and X-Sign
// covers X-Time and the path.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1settings/get
func (c *Client) GetSettings(ctx context.Context) (*Settings, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/personal/corp/settings", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out Settings
	if err := c.do(req, c.authMaker.New(""), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// webhookRequest is the body of POST /personal/corp/webhook.
type webhookRequest struct {
	WebHookURL string `json:"webHookUrl"`
}

// SetWebHook subscribes the given URI to StatementItem events for
// EVERY client this service has access to. Unlike a personal webhook
// (one per user), a corporate webhook is one per service, and a new
// URI replaces the previous one. The event carries an AccountID so you
// can map it back to the client. An empty uri deletes the webhook, for
// all of those clients at once.
//
// Per the spec the bank first sends the address a test POST without a
// body, with a timeout of 5 s. The call fails if that request cannot be
// completed (a connection error or a timeout), so the endpoint must
// already be reachable when you call this.
//
// Like [Client.GetSettings], the call has no X-Request-Id.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1webhook/post
func (c *Client) SetWebHook(ctx context.Context, uri string) error {
	body, err := json.Marshal(webhookRequest{WebHookURL: uri})
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/personal/corp/webhook", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.do(req, c.authMaker.New(""), nil, http.StatusOK)
}
