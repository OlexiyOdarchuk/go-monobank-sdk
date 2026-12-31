package business

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
)

// ErrInvalidWebhook indicates missing or malformed credentials, identical secrets or
// an invalid callback address. The error text names the field and the rule that failed
// (for example "TokenURL: the scheme must be https") and never includes a value.
var ErrInvalidWebhook = errors.New("business: invalid webhook settings")

// WebhookRequest configures the company's two HTTPS endpoints.
// The bank sends Login and TokenSecret to TokenURL for an access token
// and signed payment events to HookURL. SigningSecret must be distinct
// from TokenSecret. The bank recommends at least 32 random bytes.
// Encode random bytes as text (for example, base64) and use that
// same text as the secret on both sides. All fields must be UTF-8.
// [TokenHandler] serves TokenURL and takes a TokenSecret of at least
// 32 bytes; [WebhookHandler] serves HookURL.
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

// webhookRefusal builds a local refusal. The field name and the rule are
// fixed text: a value is never put in, because URLs and secrets are masked
// everywhere in this package.
func webhookRefusal(field, rule string) error {
	return fmt.Errorf("%w: %s: %s", ErrInvalidWebhook, field, rule)
}

// checkWebhookURL applies the rules of the bank's webhook addresses. The
// shared check allows an empty address and http on a loopback host;
// corp-api accepts neither, so both are refused here.
func checkWebhookURL(field, raw string) error {
	if raw == "" {
		return webhookRefusal(field, "it is empty")
	}
	// Check appends its rule to the sentinel it wraps, so invalid carries
	// only the field.
	invalid := fmt.Errorf("%w: %s", ErrInvalidWebhook, field)
	insecure := webhookRefusal(field, "the scheme must be https")
	if err := webhookurl.Check(raw, invalid, insecure); err != nil {
		return err
	}
	// Check has parsed raw, so the error cannot happen; it is not
	// reported because it would quote raw.
	if u, err := url.Parse(raw); err != nil || u.Scheme != "https" {
		return insecure
	}
	return nil
}

// SaveWebhook creates or replaces the company's payment webhook.
// The bank calls TokenURL before saving and requires a 2xx response
// with a non-empty access_token. Allow about 20 seconds for the check.
// A timeout can leave the new settings in place. The bank documents
// that submitting the same settings again is safe.
//
// When the token check fails the bank answers 400 and keeps the previous
// settings. The reason is in the ErrorCode of the returned
// [*monobank.APIError]: [ErrCodeWebhookTokenUnauthorized] (the token
// endpoint answered 401 or 403), [ErrCodeWebhookTokenInvalidResponse]
// (2xx without an access_token) or [ErrCodeWebhookTokenUnreachable]
// (unreachable, too slow or another status).
//
// Both addresses are required and must be https (no loopback http
// exception, unlike the personal and corporate SetWebHook), without
// whitespace, userinfo or a fragment, with a port from 1 to 65535, if any,
// and a host that can exist. They are sent as they are written; one that may
// be read as another address is refused: with a backslash; with a % in the
// host, or a character outside ASCII there that is not a letter, a digit or a
// mark, or is invisible or full-width; with a part of the host that mixes
// left-to-right and right-to-left scripts; or with a path segment "." or ".."
// (also written with %2e). A name that is refused, or that has a letter
// clients read differently (ß), can be given in its xn-- form. The
// credentials must not be blank. A refusal matches [ErrInvalidWebhook] and
// names the field and the rule, never the value.
// https://corp-api.monobank.ua/docs/#operation/save-webhook
func (c *Client) SaveWebhook(ctx context.Context, in *WebhookRequest) error {
	if in == nil {
		return ErrNilRequest
	}
	// The first three are the credentials, the last two the addresses.
	fields := []struct{ name, value string }{
		{"Login", in.Login}, {"TokenSecret", in.TokenSecret}, {"SigningSecret", in.SigningSecret},
		{"TokenURL", in.TokenURL}, {"HookURL", in.HookURL},
	}
	// encoding/json silently replaces invalid UTF-8, which could
	// register a different secret or address.
	for _, f := range fields {
		if !utf8.ValidString(f.value) {
			return webhookRefusal(f.name, "it is not valid UTF-8")
		}
	}
	for _, f := range fields[:3] {
		if f.value == "" {
			return webhookRefusal(f.name, "it is empty")
		}
		if blank(f.value) {
			return webhookRefusal(f.name, "it is blank")
		}
	}
	if in.TokenSecret == in.SigningSecret {
		return webhookRefusal("SigningSecret", "it must differ from TokenSecret")
	}
	if err := checkWebhookURL("TokenURL", in.TokenURL); err != nil {
		return err
	}
	if err := checkWebhookURL("HookURL", in.HookURL); err != nil {
		return err
	}
	body, err := reqtext.Marshal(in, "business", ErrInvalidWebhook)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/ext/v1/webhooks", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.do(req, nil, http.StatusOK, http.StatusNoContent)
}
