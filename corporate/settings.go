package corporate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
)

// ErrInvalidWebHook is returned by [Client.SetWebHook] when the address
// is empty or blank, cannot be parsed, is not an absolute http(s) URL
// with a host, or contains whitespace, userinfo, a fragment, or a host or
// port that cannot be, or may be read as another address (see
// [Client.SetWebHook]). The error text does not contain the address.
var ErrInvalidWebHook = errors.New("corporate: invalid webhook address")

// ErrInsecureWebHook is returned by [Client.SetWebHook] when the
// address is http:// on a host that is not loopback: the statement
// events of every client of the service would travel to it in plain
// text. The error text does not contain the address.
// [Client.AllowInsecureCallback] does not lift this check.
var ErrInsecureWebHook = errors.New("corporate: webhook address must be https for non-loopback hosts")

// Settings is the payload of /personal/corp/settings: the profile of
// the company registered with Mono. Permission is the list of
// permissions the service may request in [Client.Auth], one letter
// each: "spf" is [auth.PermSt], [auth.PermPI] and [auth.PermFOP]. See
// [auth.Permission] for the other letters. Webhook is the currently
// configured URL (nil when none is set).
type Settings struct {
	// ID is the id of the company's key, the value of X-Key-Id.
	ID         string `json:"id,omitempty"`
	Pubkey     string `json:"pubkey"`
	Name       string `json:"name"`
	Permission string `json:"permission"`
	// HasPermission reports that the answer had permission, so that a missing or
	// null one is not taken for a company without permissions. [Client.GetSettings]
	// sets it, and it is not part of the JSON.
	HasPermission bool    `json:"-"`
	Logo          string  `json:"logo"`
	Webhook       *string `json:"webhook"`

	// Status is absent for a key with no associated application.
	Status        RegistrationState `json:"status,omitempty"`
	ContactPerson string            `json:"contactPerson,omitempty"`
	Description   string            `json:"description,omitempty"`
	Email         string            `json:"email,omitempty"`
	Phone         string            `json:"phone,omitempty"`
	// PermissionsWhitelist can be granted without operator review.
	PermissionsWhitelist string `json:"permissionsWhitelist,omitempty"`
	// PermissionsPending waits for the operator's decision.
	PermissionsPending string `json:"permissionsPending,omitempty"`
	// PermissionRequest is the latest request to change the
	// permissions; nil when there was none.
	PermissionRequest *PermissionRequestView `json:"permissionRequest,omitempty"`
	// CanRename tells whether a name change can be requested now. It
	// is nil when the bank did not say, which is not the same as false.
	CanRename *bool `json:"canRename,omitempty"`
	// RenameRequest is the latest name change request; nil when there
	// was none.
	RenameRequest *RenameRequestView `json:"renameRequest,omitempty"`
}

// LogValue omits contact details, keys, the webhook URL and free text.
func (s Settings) LogValue() slog.Value {
	return slog.GroupValue(slog.String("status", string(s.Status)), slog.String("permission", s.Permission))
}

// Format uses the same masked view as [Settings.LogValue].
func (s Settings) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, s.LogValue())
}

// settingsAnswer is the answer of [Client.GetSettings]. It logs as [Settings].
type settingsAnswer struct {
	Settings
	Permission *string `json:"permission"` // hides Settings.Permission
}

func (a settingsAnswer) LogValue() slog.Value { return a.Settings.LogValue() }

func (a settingsAnswer) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// GetSettings returns the profile of the company registered with the
// bank. Useful for diagnostics (which permissions are approved, whether
// the webhook is configured, and how the latest request to change the
// permissions or the name stands, see [Settings.PermissionRequest] and
// [Settings.RenameRequest]).
//
// This is a company-level call: it has no X-Request-Id, and X-Sign
// covers X-Time and the path. An answer without id, which the spec
// requires, is an error wrapping monobank.ErrEmptyResponse. Another field of an
// unexpected JSON type reads as absent.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1settings/get
func (c *Client) GetSettings(ctx context.Context) (*Settings, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/personal/corp/settings", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var answer settingsAnswer
	if err := c.do(req, c.authMaker.New(""), lenient.Into(&answer, "id"), http.StatusOK); err != nil {
		return nil, err
	}
	out := answer.Settings
	if answer.Permission != nil {
		out.Permission, out.HasPermission = *answer.Permission, true
	}
	if err := requireField(seen, "id", out.ID); err != nil {
		return nil, err
	}
	return &out, nil
}

// webhookRequest is the body of POST /personal/corp/webhook.
type webhookRequest struct {
	WebHookURL string `json:"webHookUrl"`
}

// SetWebHook subscribes the given URI to StatementItem events for
// every client who granted s, f or j. Unlike a personal webhook (one
// per user), a corporate webhook is one per service, and a new URI
// replaces the previous one. The event carries an AccountID so you can
// map it back to the client.
//
// uri must be https, or http on localhost or a loopback IP, without
// userinfo or a fragment. Otherwise nothing is sent and the error matches
// [ErrInsecureWebHook] (http on another host) or [ErrInvalidWebHook].
// Neither error contains the uri, whose path may hold a secret. An empty
// or blank uri is an [ErrInvalidWebHook] too: to the bank it means "remove
// the webhook", which is [Client.DeleteWebHook].
//
// uri is sent as it is written. One that may be read as another address is
// an [ErrInvalidWebHook]: with a backslash or text that is not UTF-8; with a
// % in the host, or a character outside ASCII there that is not a letter, a
// digit or a mark, or is invisible or full-width; with a part of the host that
// mixes left-to-right and right-to-left scripts; or with a path segment "."
// or ".." (also written with %2e). A name that is refused, or that has a
// letter clients read differently (ß), can be given in its xn-- form.
//
// Per the spec the bank first sends the address a test POST without a
// body, with a timeout of 5 s. The call fails if that request cannot be
// completed (a connection error or a timeout), so the endpoint must
// already be reachable when you call this.
//
// Nothing in the answer is needed: an empty body or any JSON value without an
// error is a success. Another body, such as an HTML page, is an error that says
// that the operation may have been done.
//
// Like [Client.GetSettings], the call has no X-Request-Id.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1webhook/post
func (c *Client) SetWebHook(ctx context.Context, uri string) error {
	// To the bank an empty address means "remove the webhook", so an
	// unset variable must not get that far.
	if strings.TrimSpace(uri) == "" {
		return fmt.Errorf("%w: it is empty (DeleteWebHook removes the webhook)", ErrInvalidWebHook)
	}
	if err := webhookurl.Check(uri, ErrInvalidWebHook, ErrInsecureWebHook); err != nil {
		return err
	}

	return c.postWebHook(ctx, uri)
}

// DeleteWebHook removes the webhook of the service, for every client who
// granted access at once. It sends the same request as
// [Client.SetWebHook] with an empty webHookUrl, which the spec defines as
// removal.
//
// Repeating the call ends in the same state, but it is a POST, so the
// client retries it only with monobank.WithUnsafeRetries; otherwise it is
// sent once.
//
// Like [Client.GetSettings], the call has no X-Request-Id.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1webhook/post
func (c *Client) DeleteWebHook(ctx context.Context) error {
	return c.postWebHook(ctx, "")
}

// postWebHook sends uri as is; an empty one removes the webhook.
func (c *Client) postWebHook(ctx context.Context, uri string) error {
	body, err := reqtext.Marshal(webhookRequest{WebHookURL: uri}, "corporate", ErrInvalidWebHook)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/personal/corp/webhook", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	return c.doneBy(req, c.authMaker.New(""))
}
