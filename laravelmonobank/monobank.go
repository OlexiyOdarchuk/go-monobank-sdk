package laravelmonobank

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/web"
)

// ErrNotConfigured is wrapped by the error of an accessor whose client has
// no credentials, and of a webhook path helper whose route is not mounted.
// The error names the variables to set.
var ErrNotConfigured = errors.New("laravelmonobank: client not configured")

// bankErrorStatus is the status of a request that failed with the bank's
// error: the bank, a gateway for the application, failed.
const bankErrorStatus = http.StatusBadGateway

// Monobank is the package. List it in laravel.Options.Packages; handlers
// and jobs reach it with [From].
//
// A Monobank value belongs to one application: [Monobank.Register] builds
// its clients again each time it runs.
type Monobank struct {
	configure []func(cfg *Config)

	personal    *personal.Client
	acquiring   *acquiring.Client
	business    *business.Client
	installment *installment.Client

	personalWebhook *webhook.Handler
	// The path secrets are behind pointers to strings: fmt prints such a
	// pointer as an address for every verb, also where it does not call
	// Format, as for a Monobank in another struct's unexported field or
	// passed to %w.
	personalWebhookSecret  *string
	acquiringWebhook       *acquiring.WebhookHandler
	acquiringWebhookSecret *string
	installmentCallback    *installment.CallbackHandler
	businessWebhook        *business.WebhookHandler
}

// heldSecret returns the path secret, or "" when none is held.
func heldSecret(secret *string) string {
	if secret == nil {
		return ""
	}

	return *secret
}

// New returns the package. Each configure function runs after the package
// has read [Config] from the environment, and may change any field:
//
//	laravelmonobank.New(func(cfg *laravelmonobank.Config) {
//		cfg.PersonalWebhook.OnEvent = donations.Record
//	})
func New(configure ...func(cfg *Config)) *Monobank {
	return &Monobank{configure: configure}
}

// Register implements laravel.Package. It reads [Config], checks it, builds
// a client for each API whose variables are all set, mounts the webhook
// routes the configuration asks for outside the web and API groups, and
// answers 502 for a request that failed with the bank's error or an answer
// that the SDK could not use.
//
// The application does not start, and the error names the variables and
// never their values, when:
//
//   - a variable is set but blank (only spaces, inside quotes);
//   - one of MONOBANK_INSTALLMENT_STORE_ID and MONOBANK_INSTALLMENT_SECRET
//     is set without the other;
//   - MONOBANK_ACQUIRING_TOKEN and MONOBANK_ACQUIRING_TEST_TOKEN are both
//     set;
//   - MONOBANK_ACQUIRING_TOKEN equals MONOBANK_PERSONAL_TOKEN: the test
//     token in the production slot;
//   - MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET or
//     MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET is shorter than 32 characters
//     or has characters other than letters, digits, "-" and "_";
//   - the personal or acquiring webhook's OnEvent is set without its path
//     secret, or the path secret without OnEvent, or the acquiring route
//     without an acquiring token, or the installment route without the
//     installment client;
//   - Config.BusinessWebhook has OnEvent, SigningSecrets, Tokens or
//     OnUnparsed set, but not all four, or options its handler refuses.
//
// With MONOBANK_ACQUIRING_TEST_TOKEN set and APP_ENV production, the
// application starts and logs a warning. So it does with
// MONOBANK_INSTALLMENT_STORE_ID and MONOBANK_INSTALLMENT_SECRET set to a
// test store the installment spec publishes (the sandbox's or the
// stage's) and APP_ENV production.
//
// Register makes no call to the bank.
func (m *Monobank) Register(app *laravel.Registrar) error {
	cfg := readConfig(app.Env())
	for _, change := range m.configure {
		change(&cfg)
	}
	// Laravel may call Register more than once: start from nothing each
	// time.
	*m = Monobank{configure: m.configure}

	if err := cfg.check(); err != nil {
		return err
	}
	if err := m.buildClients(&cfg); err != nil {
		return err
	}
	if err := m.buildWebhooks(&cfg); err != nil {
		return err
	}

	app.Services(m)
	app.Errors(web.Errors{Respond: respondBankError})
	m.mountWebhooks(app)
	if app.Config() != nil && app.Config().App.Env == config.Production {
		if cfg.AcquiringTestToken != "" {
			app.LogHandler(warnTestToken)
		}
		if cfg.publishedInstallmentStore() {
			app.LogHandler(warnInstallmentTestStore)
		}
	}

	return nil
}

// warnTestToken logs, once while the application builds its logger, that
// the acquiring client of a production application uses the test token.
// A Registrar has no logger of its own; the log handler Laravel passes in
// is the application's, so the warning reaches its log channels. The
// handler itself is passed on unchanged.
func warnTestToken(next slog.Handler) slog.Handler {
	slog.New(next).Warn(envAcquiringTestToken + " is set and APP_ENV is production: " +
		"the acquiring client uses the test token, in acquiring.ModeTest")

	return next
}

// warnInstallmentTestStore logs, as warnTestToken does, that a production
// application uses one of the installment stores the spec publishes for
// testing.
func warnInstallmentTestStore(next slog.Handler) slog.Handler {
	slog.New(next).Warn(envInstallmentStoreID + " and " + envInstallmentSecret +
		" are test credentials published in the installment spec, and APP_ENV is production")

	return next
}

// buildClients builds the client of each API whose variables are set. The
// configuration is checked already, so at most one acquiring token is set.
func (m *Monobank) buildClients(cfg *Config) error {
	if cfg.PersonalToken != "" {
		m.personal = personal.New(cfg.PersonalToken, cfg.ClientOptions...)
	}
	switch {
	case cfg.AcquiringToken != "":
		m.acquiring = acquiring.New(cfg.AcquiringToken, cfg.ClientOptions...)
	case cfg.AcquiringTestToken != "":
		// Last, so an option in ClientOptions cannot declare the test
		// token a production one.
		opts := append(slices.Clone(cfg.ClientOptions), acquiring.WithMode(acquiring.ModeTest))
		m.acquiring = acquiring.New(cfg.AcquiringTestToken, opts...)
	}
	if cfg.BusinessToken != "" {
		m.business = business.New(cfg.BusinessToken, cfg.ClientOptions...)
	}
	if cfg.InstallmentStoreID != "" && cfg.InstallmentSecret != "" {
		client, err := installment.New(cfg.InstallmentStoreID, cfg.InstallmentSecret, cfg.InstallmentOptions...)
		if err != nil {
			return fmt.Errorf("laravelmonobank: installment client: %w", err)
		}
		m.installment = client
	}

	return nil
}

// From returns the Monobank of the application that ctx carries: a
// *web.Request, a job's or a command's ctx, or the ctx of a webhook's
// OnEvent. Like laravel.ServicesOf, it panics when the application does not
// list the package in laravel.Options.Packages, a mistake in the
// application's setup rather than in a request.
func From(ctx context.Context) *Monobank {
	return laravel.ServicesOf[*Monobank](ctx)
}

// Personal returns the personal API client, or an error wrapping
// [ErrNotConfigured] when MONOBANK_PERSONAL_TOKEN is not set.
func (m *Monobank) Personal() (*personal.Client, error) {
	if m.personal == nil {
		return nil, notConfigured("personal", envPersonalToken)
	}

	return m.personal, nil
}

// Acquiring returns the acquiring client, or an error wrapping
// [ErrNotConfigured] when neither MONOBANK_ACQUIRING_TOKEN nor
// MONOBANK_ACQUIRING_TEST_TOKEN is set. Its Mode method tells which: the
// client of the test token is in acquiring.ModeTest.
func (m *Monobank) Acquiring() (*acquiring.Client, error) {
	if m.acquiring == nil {
		return nil, notConfigured("acquiring", envAcquiringToken+" or "+envAcquiringTestToken)
	}

	return m.acquiring, nil
}

// Business returns the corp-api client, or an error wrapping
// [ErrNotConfigured] when MONOBANK_BUSINESS_TOKEN is not set.
func (m *Monobank) Business() (*business.Client, error) {
	if m.business == nil {
		return nil, notConfigured("business", envBusinessToken)
	}

	return m.business, nil
}

// Installment returns the Покупка частинами client, or an error wrapping
// [ErrNotConfigured] when MONOBANK_INSTALLMENT_STORE_ID and
// MONOBANK_INSTALLMENT_SECRET are not set.
func (m *Monobank) Installment() (*installment.Client, error) {
	if m.installment == nil {
		return nil, notConfigured("installment", envInstallmentStoreID+" and "+envInstallmentSecret)
	}

	return m.installment, nil
}

func notConfigured(api, variables string) error {
	return fmt.Errorf("%w: there is no %s client, because %s is not set", ErrNotConfigured, api, variables)
}

// respondBankError turns Laravel's 500 for the bank's error into 502. It
// leaves a status that the application's or an error's own choice set, and
// the application's own Respond runs after it.
func respondBankError(_ *web.Request, res *web.Response, err error) *web.Response {
	if res.Status != http.StatusInternalServerError || !isBankError(err) {
		return nil
	}

	return res.WithStatus(bankErrorStatus)
}

// isBankError reports whether err is an answer of the bank that the SDK did
// not expect or could not use: a refusal, one without what the call was made
// for, one that does not decode. acquiring.APIError usually wraps a
// monobank.APIError, but is checked on its own in case it does not.
func isBankError(err error) bool {
	for _, unusable := range []error{
		monobank.ErrEmptyResponse, monobank.ErrResponseTooLarge,
		bank.ErrStatementOverflow, business.ErrStatementOverflow, business.ErrStatementOrder,
		installment.ErrIncompleteResponse, installment.ErrResponseTooLarge,
	} {
		if errors.Is(err, unusable) {
			return true
		}
	}
	// The errors of reading and decoding have no exported type, only this method. One of
	// encoding/json could be about the application's own JSON.
	if _, ok := errors.AsType[interface {
		error
		UnusableAnswer()
	}](err); ok {
		return true
	}
	if _, ok := errors.AsType[*monobank.APIError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*acquiring.APIError](err); ok {
		return true
	}
	_, ok := errors.AsType[*installment.APIError](err)

	return ok
}

// LogValue implements [slog.LogValuer]: which clients and webhook routes
// the package has. The clients mask their own secrets, and the webhook
// paths are not shown.
func (m *Monobank) LogValue() slog.Value {
	if m == nil {
		return slog.StringValue("<nil>")
	}

	return slog.GroupValue(
		slog.Bool("personal", m.personal != nil),
		slog.Bool("acquiring", m.acquiring != nil),
		slog.Bool("business", m.business != nil),
		slog.Bool("installment", m.installment != nil),
		slog.Bool("personal_webhook", m.personalWebhook != nil),
		slog.Bool("acquiring_webhook", m.acquiringWebhook != nil),
		slog.Bool("business_webhook", m.businessWebhook != nil),
		slog.Bool("installment_callback", m.installmentCallback != nil),
	)
}

// Format implements [fmt.Formatter], so every verb prints
// [Monobank.LogValue].
func (m *Monobank) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprint(f, m.LogValue())
}
