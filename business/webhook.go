package business

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// ErrInvalidWebhook indicates missing credentials, identical secrets or
// an invalid callback address. The error never includes the inputs.
var ErrInvalidWebhook = errors.New("business: invalid webhook settings")

// WebhookRequest configures the company's two HTTPS endpoints.
// The bank sends Login and TokenSecret to TokenURL for an access token
// and signed payment events to HookURL. SigningSecret must be distinct
// from TokenSecret. The bank recommends at least 32 random bytes.
type WebhookRequest struct {
	Login         string `json:"login"`
	TokenSecret   string `json:"tokenSecret"`
	SigningSecret string `json:"signingSecret"`
	TokenURL      string `json:"tokenUrl"`
	HookURL       string `json:"hookUrl"`
}

// LogValue hides the credentials and both potentially secret URLs.
func (WebhookRequest) LogValue() slog.Value { return slog.StringValue(redact.Mask) }

// Format uses the same masked view as [WebhookRequest.LogValue].
func (w WebhookRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

func validWebhookURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && !strings.Contains(raw, "#")
}

// SaveWebhook creates or replaces the company's payment webhook.
// The bank calls TokenURL before saving and requires a 2xx response
// with a non-empty access_token. Allow about 20 seconds for the check.
// A timeout can leave the new settings in place. The bank documents
// that submitting the same settings again is safe.
// https://corp-api.monobank.ua/docs/#operation/save-webhook
func (c *Client) SaveWebhook(ctx context.Context, in *WebhookRequest) error {
	if in == nil {
		return ErrNilRequest
	}
	if in.Login == "" || in.TokenSecret == "" || in.SigningSecret == "" || in.TokenSecret == in.SigningSecret ||
		!validWebhookURL(in.TokenURL) || !validWebhookURL(in.HookURL) {
		return ErrInvalidWebhook
	}
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/ext/v1/webhooks", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.c.Do(req, nil, http.StatusOK)
}
