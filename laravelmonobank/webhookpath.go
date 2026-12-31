package laravelmonobank

import (
	"fmt"
	"log/slog"
)

// webhookPathMask replaces the secret in everything a [WebhookPath] prints.
const webhookPathMask = "***"

// WebhookPath is the path of a webhook route with its path secret, from
// [Monobank.PersonalWebhookPath] or [Monobank.AcquiringWebhookPath]. The
// application adds the host and gives the address to the bank, for
// personal.Client.SetWebHook or an invoice's WebHookURL.
//
// The secret is the address's only protection, so the type hides it. fmt and
// slog's text handler print the path with its last segment as ***, also in an
// exported field of another struct and in the text of an error; slog's JSON
// handler prints an empty object for the path inside a struct, and the mask
// for the path as an attribute of its own. Where fmt cannot call
// methods (a value in an unexported field of another struct, or a verb it
// rejects, such as %p, or %w with a value that is no error) it prints the
// fields instead, and the secret, kept behind a pointer, shows as an
// address. A program that reads fields through reflection can still read the
// secret, so keep the result of the helper out of dumps. [WebhookPath.Reveal]
// returns the real path: call it where the address is sent to the bank, and
// never where it could be logged.
//
// Compare paths by [WebhookPath.Reveal], not with ==, which compares the
// pointer.
type WebhookPath struct {
	// prefix is the route's fixed part, in the source code of this package:
	// no secret, so a plain string.
	prefix string
	// secret is behind a pointer so that fmt, when it prints the fields of a
	// value it cannot call methods on, prints an address and not the secret.
	// It is nil in the zero value.
	secret *string
}

// Reveal returns the real path, including the secret, exactly as the route
// is mounted. It is empty for the zero value.
func (p WebhookPath) Reveal() string {
	if p.secret == nil {
		return ""
	}

	return p.prefix + *p.secret
}

// String returns the path with the secret replaced by ***. The zero value
// prints ***, as every value does.
func (p WebhookPath) String() string {
	return p.prefix + webhookPathMask
}

// LogValue implements [slog.LogValuer]: the same masked path as
// [WebhookPath.String].
func (p WebhookPath) LogValue() slog.Value {
	return slog.StringValue(p.String())
}

// Format implements [fmt.Formatter], so fmt prints the masked
// [WebhookPath.LogValue].
func (p WebhookPath) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprint(f, p.LogValue())
}

// PersonalWebhookPath returns the path of the personal webhook route,
// /webhooks/monobank/personal/ and MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET,
// the one the route is mounted at. It returns an error wrapping
// [ErrNotConfigured] when the route is not mounted: that variable is not
// set, and Config.PersonalWebhook.OnEvent is nil.
func (m *Monobank) PersonalWebhookPath() (WebhookPath, error) {
	if m.personalWebhook == nil {
		return WebhookPath{}, webhookNotMounted("personal", envPersonalWebhookSecret, "PersonalWebhook")
	}
	// A copy, so the path does not point into m.
	secret := heldSecret(m.personalWebhookSecret)

	return WebhookPath{prefix: personalWebhookPrefix, secret: &secret}, nil
}

// AcquiringWebhookPath returns the path of the acquiring webhook route,
// /webhooks/monobank/acquiring/ and MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET,
// the one the route is mounted at. It returns an error wrapping
// [ErrNotConfigured] when the route is not mounted: that variable is not
// set, and Config.AcquiringWebhook.OnEvent is nil.
func (m *Monobank) AcquiringWebhookPath() (WebhookPath, error) {
	if m.acquiringWebhook == nil {
		return WebhookPath{}, webhookNotMounted("acquiring", envAcquiringWebhookSecret, "AcquiringWebhook")
	}
	secret := heldSecret(m.acquiringWebhookSecret)

	return WebhookPath{prefix: acquiringWebhookPrefix, secret: &secret}, nil
}

// BusinessWebhookPath returns the path of the business route,
// Config.BusinessWebhookPath or /webhooks/monobank/business. It has no
// secret, so it is a plain string; the application adds the host and gives
// the address to business.Client.SaveWebhook as HookURL. It returns an
// error wrapping [ErrNotConfigured] when the route is not mounted:
// Config.BusinessWebhook.OnEvent is nil.
func (m *Monobank) BusinessWebhookPath() (string, error) {
	if m.businessWebhook == nil {
		return "", fmt.Errorf("%w: there is no business webhook path, because the route is not mounted: "+
			"set Config.BusinessWebhook.OnEvent", ErrNotConfigured)
	}

	return m.businessWebhookPath, nil
}

// webhookNotMounted is the error of a path helper whose route is not
// mounted. It names the variable and the field that mount the route, and
// holds no value of either.
func webhookNotMounted(api, variable, field string) error {
	return fmt.Errorf("%w: there is no %s webhook path, because the route is not mounted: set %s and Config.%s.OnEvent",
		ErrNotConfigured, api, variable, field)
}
