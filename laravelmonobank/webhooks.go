package laravelmonobank

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// Names of the webhook routes, for urls.Route with the route's path secret
// as its parameter, for example to build the URL for
// personal.Client.SetWebHook or an invoice's WebHookURL:
//
//	url, err := urls.Route(ctx, laravelmonobank.PersonalWebhookRoute, secret)
//
// [Monobank.PersonalWebhookPath] and [Monobank.AcquiringWebhookPath] return
// the path alone, from the configured secret and with the secret masked in
// logs.
const (
	PersonalWebhookRoute  = "monobank.webhooks.personal"
	AcquiringWebhookRoute = "monobank.webhooks.acquiring"
)

// BusinessWebhookRoute is the name of the route of corp-api payment
// webhooks, for urls.Route without parameters, to build the HookURL of
// business.Client.SaveWebhook:
//
//	url, err := urls.Route(ctx, laravelmonobank.BusinessWebhookRoute)
//
// [Monobank.BusinessWebhookPath] returns the path alone.
const BusinessWebhookRoute = "monobank.webhooks.business"

// InstallmentCallbackRoute is the name of the route of Покупка частинами
// callbacks, for urls.Route without parameters, to build an order's
// result_callback:
//
//	url, err := urls.Route(ctx, laravelmonobank.InstallmentCallbackRoute)
const InstallmentCallbackRoute = "monobank.webhooks.installment"

const (
	personalWebhookPrefix  = "/webhooks/monobank/personal/"
	acquiringWebhookPrefix = "/webhooks/monobank/acquiring/"
	// installmentCallbackPath has no secret segment: a callback is signed
	// with the store's own secret, so one that verifies is this store's.
	installmentCallbackPath = "/webhooks/monobank/installment"
	// defaultBusinessWebhookPath has no secret segment: the handler checks
	// the access token the application issued and the signature with the
	// secret the application gave to the bank.
	defaultBusinessWebhookPath = "/webhooks/monobank/business"
)

// businessPathFormat keeps route parameters, wildcards and what a URL would
// escape or clean out of the route's pattern.
var businessPathFormat = regexp.MustCompile(`^(/[A-Za-z0-9_-]+)+$`)

// buildWebhooks builds the handler of each webhook route that cfg mounts,
// and refuses a route that would answer the bank 200 and lose its events,
// has no secret path, or could not fetch the key or check the signature.
func (m *Monobank) buildWebhooks(cfg *Config) error {
	return errors.Join(m.buildPersonalWebhook(cfg), m.buildAcquiringWebhook(cfg), m.buildInstallmentCallback(cfg),
		m.buildBusinessWebhook(cfg))
}

// webhookSecret returns the route's path secret, or why the route cannot be
// mounted: an OnEvent without the path secret, or the secret without an
// OnEvent. mounted is false when neither is set. The secret's format is
// checked with the other variables, in Config.check.
func webhookSecret(secretVariable, secret string, hasOnEvent bool, onEventField string) (path string, mounted bool, err error) {
	switch {
	case !hasOnEvent && secret == "":
		return "", false, nil
	case !hasOnEvent:
		return "", true, fmt.Errorf("%s is set, but laravelmonobank.Config.%s is nil, so the bank's events would be "+
			"confirmed and lost: set OnEvent, or unset %s", secretVariable, onEventField, secretVariable)
	case secret == "":
		return "", true, fmt.Errorf("laravelmonobank.Config.%s is set, but %s is not: set it to a random string "+
			"of at least 32 letters and digits, for example from: openssl rand -hex 32", onEventField, secretVariable)
	}

	return secret, true, nil
}

func (m *Monobank) buildPersonalWebhook(cfg *Config) error {
	opts := cfg.PersonalWebhook
	secret, mounted, err := webhookSecret(envPersonalWebhookSecret,
		cfg.PersonalWebhookPathSecret, opts.OnEvent != nil, "PersonalWebhook.OnEvent")
	if !mounted || err != nil {
		return err
	}
	if opts.Keys == nil {
		// The key is public (/bank/sync): no token needed.
		opts.Keys = bank.New(cfg.ClientOptions...)
	}
	handler, err := webhook.NewHandler(context.Background(), opts)
	if err != nil {
		return fmt.Errorf("laravelmonobank: personal webhook: %w", err)
	}
	m.personalWebhook, m.personalWebhookSecret = handler, &secret

	return nil
}

func (m *Monobank) buildAcquiringWebhook(cfg *Config) error {
	opts := cfg.AcquiringWebhook
	secret, mounted, err := webhookSecret(envAcquiringWebhookSecret,
		cfg.AcquiringWebhookPathSecret, opts.OnEvent != nil, "AcquiringWebhook.OnEvent")
	if !mounted || err != nil {
		return err
	}
	if opts.Keys == nil {
		if m.acquiring == nil {
			return fmt.Errorf("the acquiring webhook route is mounted, but neither %s nor %s is set, "+
				"and the handler fetches the bank's key with that token", envAcquiringToken, envAcquiringTestToken)
		}
		opts.Keys = m.acquiring
	}
	handler, err := acquiring.NewWebhookHandler(context.Background(), opts)
	if err != nil {
		return fmt.Errorf("laravelmonobank: acquiring webhook: %w", err)
	}
	m.acquiringWebhook, m.acquiringWebhookSecret = handler, &secret

	return nil
}

// buildInstallmentCallback builds the handler of the installment route when
// cfg.InstallmentCallback.OnEvent is set. It checks callbacks with the
// package's installment client unless the application set its own.
func (m *Monobank) buildInstallmentCallback(cfg *Config) error {
	opts := cfg.InstallmentCallback
	if opts.OnEvent == nil {
		return nil
	}
	if opts.Client == nil {
		if m.installment == nil {
			return fmt.Errorf("laravelmonobank.Config.InstallmentCallback.OnEvent is set, but %s and %s are not, "+
				"and the route checks each callback with that store's secret", envInstallmentStoreID, envInstallmentSecret)
		}
		opts.Client = m.installment
	}
	handler, err := installment.NewCallbackHandler(opts)
	if err != nil {
		return fmt.Errorf("laravelmonobank: installment callback: %w", err)
	}
	m.installmentCallback = handler

	return nil
}

// buildBusinessWebhook builds the handler of the business route when
// cfg.BusinessWebhook.OnEvent is set. Options set without it are refused:
// the bank does not repeat an event that got a 404.
func (m *Monobank) buildBusinessWebhook(cfg *Config) error {
	opts, path := cfg.BusinessWebhook, cfg.BusinessWebhookPath
	if opts.OnEvent == nil && len(opts.SigningSecrets) == 0 && opts.Tokens == nil && opts.OnUnparsed == nil {
		if path != "" {
			return errors.New("laravelmonobank.Config.BusinessWebhookPath is set, but Config.BusinessWebhook.OnEvent is nil, " +
				"so the route is not mounted: set OnEvent, or leave the path empty")
		}

		return nil
	}
	if path == "" {
		path = defaultBusinessWebhookPath
	}
	// The errors do not quote the path: it could hold a secret put here by
	// mistake.
	if !businessPathFormat.MatchString(path) {
		return errors.New("laravelmonobank.Config.BusinessWebhookPath must begin with / and consist of segments of " +
			"letters (ASCII), digits, - or _, for example " + defaultBusinessWebhookPath)
	}
	// Laravel would start with a path below a {secret} route's prefix, as
	// it is the more specific pattern.
	if path == installmentCallbackPath ||
		strings.HasPrefix(path, personalWebhookPrefix) || strings.HasPrefix(path, acquiringWebhookPrefix) {
		return errors.New("laravelmonobank.Config.BusinessWebhookPath is the address of another webhook route of the package")
	}
	handler, err := business.NewWebhookHandler(opts)
	if err != nil {
		return fmt.Errorf("laravelmonobank: business webhook: %w", err)
	}
	m.businessWebhook, m.businessWebhookPath = handler, path

	return nil
}

// mountWebhooks adds the webhook routes as bare routes: without the web
// group's session and CSRF check, which would answer the bank's POST 403,
// and without the API group's middleware, such as an application's own
// authentication.
//
// The secret is a route parameter, compared inside the route, so the
// route's pattern ({secret}) is what route:list, a route conflict at
// startup and the trace's route name show, never the secret itself.
func (m *Monobank) mountWebhooks(app *laravel.Registrar) {
	personalHandler, personalSecret := m.personalWebhook, heldSecret(m.personalWebhookSecret)
	acquiringHandler, acquiringSecret := m.acquiringWebhook, heldSecret(m.acquiringWebhookSecret)
	installmentHandler := m.installmentCallback
	businessHandler, businessPath := m.businessWebhook, m.businessWebhookPath
	if personalHandler == nil && acquiringHandler == nil && installmentHandler == nil && businessHandler == nil {
		return
	}
	app.Bare(func(route *routing.Router, _ *config.Config) {
		if personalHandler != nil {
			serve := secretRoute(personalSecret, personalHandler)
			// The bank checks the address with a GET and sets the webhook
			// only when it gets 200.
			route.Get(personalWebhookPrefix+"{secret}", serve)
			route.Post(personalWebhookPrefix+"{secret}", serve).Name(PersonalWebhookRoute)
		}
		if acquiringHandler != nil {
			route.Post(acquiringWebhookPrefix+"{secret}", secretRoute(acquiringSecret, acquiringHandler)).
				Name(AcquiringWebhookRoute)
		}
		if businessHandler != nil {
			route.Post(businessPath, web.WrapHandler(businessHandler)).Name(BusinessWebhookRoute)
		}
		if installmentHandler != nil {
			route.Post(installmentCallbackPath, web.WrapHandler(installmentHandler)).Name(InstallmentCallbackRoute)
		}
	})
}

// secretRoute serves handler when the request's {secret} is secret, and
// answers anything else with Laravel's own 404, whose body does not depend
// on the guess.
//
// The route is not a standard one (Router.Handle), because only a
// web.Handler can answer with Laravel's own 404. Laravel reads a body only
// when the handler asks for input, and keeps it readable when it does, so
// the SDK's handler still verifies the signature over the body as sent.
func secretRoute(secret string, handler http.Handler) web.Handler {
	serve := web.WrapHandler(handler)
	// Hashed first, so the comparison takes the same time whatever the
	// length of the guess.
	want := sha256.Sum256([]byte(secret))

	return func(r *web.Request) *web.Response {
		got := sha256.Sum256([]byte(r.PathValue("secret")))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			return web.Abort(http.StatusNotFound)
		}

		return serve(r)
	}
}
