package laravelmonobank

import (
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"go.laravel.com/config"
)

// The variables the package reads, one per credential. None is ever read
// in place of another.
const (
	envPersonalToken          = "MONOBANK_PERSONAL_TOKEN"
	envAcquiringToken         = "MONOBANK_ACQUIRING_TOKEN"
	envAcquiringTestToken     = "MONOBANK_ACQUIRING_TEST_TOKEN"
	envBusinessToken          = "MONOBANK_BUSINESS_TOKEN"
	envInstallmentStoreID     = "MONOBANK_INSTALLMENT_STORE_ID"
	envInstallmentSecret      = "MONOBANK_INSTALLMENT_SECRET"
	envPersonalWebhookSecret  = "MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET"
	envAcquiringWebhookSecret = "MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET"
)

// A path secret becomes the last segment of a route pattern, so it must not
// hold "/" or "{"; the webhook guide asks for at least 32 characters.
var webhookSecretFormat = regexp.MustCompile(`^[A-Za-z0-9_-]{32,}$`)

// Config is the package's settings. [Monobank.Register] fills the
// credentials from the application's environment ([laravel.Registrar.Env],
// so .env too), then runs the functions given to [New], which may change
// any field.
//
// Each client has its own variables, and none is read in place of another:
//
//	| Field                         | Variable                         | Client                          |
//	|-------------------------------|----------------------------------|---------------------------------|
//	| PersonalToken                 | MONOBANK_PERSONAL_TOKEN          | personal.Client                 |
//	| AcquiringToken                | MONOBANK_ACQUIRING_TOKEN         | acquiring.Client                |
//	| AcquiringTestToken            | MONOBANK_ACQUIRING_TEST_TOKEN    | acquiring.Client, ModeTest      |
//	| BusinessToken                 | MONOBANK_BUSINESS_TOKEN          | business.Client                 |
//	| InstallmentStoreID and Secret | MONOBANK_INSTALLMENT_STORE_ID,   | installment.Client              |
//	|                               | MONOBANK_INSTALLMENT_SECRET      |                                 |
//
// The webhook routes have their own variables, the last segment of each
// route's path:
//
//	| Field                      | Variable                               | Route                                    |
//	|----------------------------|----------------------------------------|------------------------------------------|
//	| PersonalWebhookPathSecret  | MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET  | /webhooks/monobank/personal/<secret>     |
//	| AcquiringWebhookPathSecret | MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET | /webhooks/monobank/acquiring/<secret>    |
//
// The installment route, /webhooks/monobank/installment, and the business
// route, /webhooks/monobank/business, have no path secret.
//
// Laravel reads an empty variable, or one set to null or empty, as unset.
//
// Config holds secrets: printing it with fmt or slog shows *** for each
// one that is set.
type Config struct {
	// PersonalToken is the personal API token (X-Token) from
	// https://api.monobank.ua/.
	PersonalToken string
	// AcquiringToken is the merchant token from the business cabinet. Its
	// invoices take real money.
	AcquiringToken string
	// AcquiringTestToken is the test token from https://api.monobank.ua/
	// (the same token as the personal one). The acquiring client is then
	// built in acquiring.ModeTest. Set it or AcquiringToken, not both.
	AcquiringTestToken string
	// BusinessToken is the corp-api token of a legal entity or sole
	// proprietor.
	BusinessToken string
	// InstallmentStoreID and InstallmentSecret are the store id and secret
	// of Покупка частинами. Set both or neither.
	InstallmentStoreID string
	InstallmentSecret  string
	// PersonalWebhookPathSecret and AcquiringWebhookPathSecret are the last
	// segments of the webhook routes' paths: random strings of at least 32
	// letters, digits, "-" or "_" that only the application and the bank
	// know. Generate each once (openssl rand -hex 32). A route needs its
	// secret, and a secret needs its route's OnEvent.
	PersonalWebhookPathSecret  string
	AcquiringWebhookPathSecret string

	// ClientOptions are passed to the personal, acquiring and business
	// clients, and to the client that fetches the bank's key for the
	// personal webhook (bank.New). For example, a base URL of a test
	// server.
	ClientOptions []monobank.Option
	// InstallmentOptions are passed to installment.New. Without
	// installment.WithBaseURL the client talks to production.
	InstallmentOptions []installment.Option

	// BodyTimeout in the options of the webhooks below limits the reading
	// of the whole body by the handler: 0 means 10 s, a negative value no
	// limit of its own. Laravel reads a JSON body before the handler, so
	// only Laravel's limit applies to it: SERVER_BODY_TIMEOUT, how long a
	// body may go without new data.

	// PersonalWebhook configures the personal webhook handler
	// (webhook.NewHandler). Setting OnEvent mounts the route. When Keys
	// is nil, the key comes from the bank's public /bank/sync. When no
	// deduper is set, an in-memory one is used, unless NoDedup is set.
	PersonalWebhook webhook.Options

	// AcquiringWebhook configures the acquiring webhook handler
	// (acquiring.NewWebhookHandler). Setting OnEvent mounts the route.
	// When Keys is nil, the key is fetched with the acquiring client, so
	// MONOBANK_ACQUIRING_TOKEN or MONOBANK_ACQUIRING_TEST_TOKEN must be set.
	// When no deduper is set, an in-memory one is used, unless NoDedup is
	// set.
	AcquiringWebhook acquiring.WebhookHandlerOptions

	// BusinessWebhook configures the receiver of corp-api payment webhooks
	// (business.NewWebhookHandler). Setting OnEvent mounts the route, which
	// has no path secret; SigningSecrets, Tokens and OnUnparsed are then
	// required, and any of them set without OnEvent stops the start. When
	// no deduper is set, an in-memory one is used.
	//
	// The route does not need MONOBANK_BUSINESS_TOKEN. The endpoint where
	// the bank gets its access tokens is the application's own, for example
	// a business.TokenHandler, whose Tokens method goes here.
	BusinessWebhook business.WebhookHandlerOptions

	// BusinessWebhookPath is the path of the business route; empty means
	// /webhooks/monobank/business. It has to begin with "/" and consist of
	// segments of ASCII letters, digits, "-" and "_". Logs and
	// route:list show it as it is, so it is no place for a secret.
	BusinessWebhookPath string

	// InstallmentCallback configures the handler of Покупка частинами
	// callbacks (installment.NewCallbackHandler). Setting OnEvent mounts
	// the route, which has no path secret. When Client is nil, callbacks
	// are checked with the installment client, so
	// MONOBANK_INSTALLMENT_STORE_ID and MONOBANK_INSTALLMENT_SECRET must be
	// set. When no deduper is set, an in-memory one is used, unless NoDedup
	// is set.
	InstallmentCallback installment.CallbackHandlerOptions
}

// publishedInstallmentStores are the store ids and secrets the installment
// spec publishes for testing, shared by everyone: the sandbox's and the
// stage's.
var publishedInstallmentStores = map[string]string{
	"test_store_with_confirm": "secret_98765432--123-123",
	"COMFY":                   "sign_key",
}

// publishedInstallmentStore reports whether the installment credentials are
// a test store the spec publishes.
func (cfg *Config) publishedInstallmentStore() bool {
	secret, ok := publishedInstallmentStores[cfg.InstallmentStoreID]

	return ok && cfg.InstallmentSecret == secret
}

// readConfig reads the credentials from env.
func readConfig(env *config.Env) Config {
	return Config{
		PersonalToken:              env.String(envPersonalToken),
		AcquiringToken:             env.String(envAcquiringToken),
		AcquiringTestToken:         env.String(envAcquiringTestToken),
		BusinessToken:              env.String(envBusinessToken),
		InstallmentStoreID:         env.String(envInstallmentStoreID),
		InstallmentSecret:          env.String(envInstallmentSecret),
		PersonalWebhookPathSecret:  env.String(envPersonalWebhookSecret),
		AcquiringWebhookPathSecret: env.String(envAcquiringWebhookSecret),
	}
}

// check returns every problem with the credentials, each naming its
// variable and never quoting a value.
func (cfg *Config) check() error {
	var problems []error

	// Laravel already reads an empty value as unset. A quoted one, such as
	// MONOBANK_PERSONAL_TOKEN="  ", passes its check and would fail every
	// call to the bank.
	for _, v := range []struct{ name, value string }{
		{envPersonalToken, cfg.PersonalToken},
		{envAcquiringToken, cfg.AcquiringToken},
		{envAcquiringTestToken, cfg.AcquiringTestToken},
		{envBusinessToken, cfg.BusinessToken},
		{envInstallmentStoreID, cfg.InstallmentStoreID},
		{envInstallmentSecret, cfg.InstallmentSecret},
		{envPersonalWebhookSecret, cfg.PersonalWebhookPathSecret},
		{envAcquiringWebhookSecret, cfg.AcquiringWebhookPathSecret},
	} {
		if v.value != "" && strings.TrimSpace(v.value) == "" {
			problems = append(problems, fmt.Errorf("%s is set but blank: set the value, or remove the variable", v.name))
		}
	}

	if cfg.AcquiringToken != "" && cfg.AcquiringTestToken != "" {
		problems = append(problems, fmt.Errorf(
			"%s and %s are both set: set %s for real payments, or %s for test payments that take no money",
			envAcquiringToken, envAcquiringTestToken, envAcquiringToken, envAcquiringTestToken))
	}
	// A test token in the production slot: the application would treat
	// payments that took no money as paid.
	if cfg.AcquiringToken != "" && cfg.AcquiringToken == cfg.PersonalToken {
		problems = append(problems, fmt.Errorf(
			"%s equals %s: that is a test token in the production slot, and its invoices would take no money. "+
				"Put the merchant token from the business cabinet into %s, or test with %s",
			envAcquiringToken, envPersonalToken, envAcquiringToken, envAcquiringTestToken))
	}

	switch {
	case cfg.InstallmentStoreID != "" && cfg.InstallmentSecret == "":
		problems = append(problems, fmt.Errorf("%s is not set: %s is, and the installment client needs both",
			envInstallmentSecret, envInstallmentStoreID))
	case cfg.InstallmentStoreID == "" && cfg.InstallmentSecret != "":
		problems = append(problems, fmt.Errorf("%s is not set: %s is, and the installment client needs both",
			envInstallmentStoreID, envInstallmentSecret))
	}

	for _, v := range []struct{ name, value string }{
		{envPersonalWebhookSecret, cfg.PersonalWebhookPathSecret},
		{envAcquiringWebhookSecret, cfg.AcquiringWebhookPathSecret},
	} {
		if strings.TrimSpace(v.value) != "" && !webhookSecretFormat.MatchString(v.value) {
			problems = append(problems, fmt.Errorf(
				"%s must be at least 32 letters, digits, - or _, for example from: openssl rand -hex 32", v.name))
		}
	}

	return errors.Join(problems...)
}

// LogValue implements [slog.LogValuer]: each secret is *** when set and
// empty when not. The store id is not a secret and is shown.
func (cfg Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("personal_token", masked(cfg.PersonalToken)),
		slog.String("acquiring_token", masked(cfg.AcquiringToken)),
		slog.String("acquiring_test_token", masked(cfg.AcquiringTestToken)),
		slog.String("business_token", masked(cfg.BusinessToken)),
		slog.String("installment_store_id", cfg.InstallmentStoreID),
		slog.String("installment_secret", masked(cfg.InstallmentSecret)),
		slog.String("personal_webhook_path_secret", masked(cfg.PersonalWebhookPathSecret)),
		slog.String("acquiring_webhook_path_secret", masked(cfg.AcquiringWebhookPathSecret)),
	)
}

// Format implements [fmt.Formatter], so every verb prints the masked
// [Config.LogValue].
func (cfg Config) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprint(f, cfg.LogValue())
}

func masked(secret string) string {
	if secret == "" {
		return ""
	}

	return "***"
}
