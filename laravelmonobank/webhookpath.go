package laravelmonobank

import (
	"fmt"
	"log/slog"
)

// WebhookPath is the path of a webhook route with its path secret, from
// [Monobank.PersonalWebhookPath] or [Monobank.AcquiringWebhookPath]. The
// application adds the host and gives the address to the bank, for
// personal.Client.SetWebHook or an invoice's WebHookURL.
//
// The secret is the address's only protection, so the type hides it: String,
// every fmt verb (%v, %+v, %#v, %s and the rest) and slog show the path with
// its last segment as ***. [WebhookPath.Reveal] is the one way to the real
// path: call it where the address is sent to the bank, and never where it
// could be logged.
type WebhookPath struct {
	prefix string
	secret string
}

// Reveal returns the real path, including the secret, exactly as the route
// is mounted. It is empty for the zero value.
func (p WebhookPath) Reveal() string {
	return p.prefix + p.secret
}

// String returns the path with the secret replaced by ***. The zero value
// is empty.
func (p WebhookPath) String() string {
	return p.prefix + masked(p.secret)
}

// LogValue implements [slog.LogValuer]: the same masked path as
// [WebhookPath.String].
func (p WebhookPath) LogValue() slog.Value {
	return slog.StringValue(p.String())
}

// Format implements [fmt.Formatter], so every verb prints the masked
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

	return WebhookPath{prefix: personalWebhookPrefix, secret: m.personalWebhookSecret}, nil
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

	return WebhookPath{prefix: acquiringWebhookPrefix, secret: m.acquiringWebhookSecret}, nil
}

// webhookNotMounted is the error of a path helper whose route is not
// mounted. It names the variable and the field that mount the route, and
// holds no value of either.
func webhookNotMounted(api, variable, field string) error {
	return fmt.Errorf("%w: there is no %s webhook path, because the route is not mounted: set %s and Config.%s.OnEvent",
		ErrNotConfigured, api, variable, field)
}
