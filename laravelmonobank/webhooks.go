package laravelmonobank

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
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
const (
	PersonalWebhookRoute  = "monobank.webhooks.personal"
	AcquiringWebhookRoute = "monobank.webhooks.acquiring"
)

const (
	personalWebhookPrefix  = "/webhooks/monobank/personal/"
	acquiringWebhookPrefix = "/webhooks/monobank/acquiring/"
	// dedupCapacity is the size of the in-memory deduper a handler gets
	// when the application sets none, as in the webhook example.
	dedupCapacity = 1024
)

// buildWebhooks builds the handler of each webhook route that cfg mounts,
// and refuses a route that would answer the bank 200 and lose its events,
// has no secret path, or could not fetch the key.
func (m *Monobank) buildWebhooks(cfg *Config) error {
	return errors.Join(m.buildPersonalWebhook(cfg), m.buildAcquiringWebhook(cfg))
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
	if opts.Dedup == nil && opts.DedupContext == nil && opts.DedupClaim == nil {
		opts.Dedup = webhook.NewMemoryDeduper(dedupCapacity)
	}
	handler, err := webhook.NewHandler(context.Background(), opts)
	if err != nil {
		return fmt.Errorf("laravelmonobank: personal webhook: %w", err)
	}
	m.personalWebhook, m.personalWebhookSecret = handler, secret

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
	if opts.Dedup == nil && opts.DedupContext == nil && opts.DedupClaim == nil {
		opts.Dedup = acquiring.NewMemoryDeduper(dedupCapacity)
	}
	handler, err := acquiring.NewWebhookHandler(context.Background(), opts)
	if err != nil {
		return fmt.Errorf("laravelmonobank: acquiring webhook: %w", err)
	}
	m.acquiringWebhook, m.acquiringWebhookSecret = handler, secret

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
	personalHandler, personalSecret := m.personalWebhook, m.personalWebhookSecret
	acquiringHandler, acquiringSecret := m.acquiringWebhook, m.acquiringWebhookSecret
	if personalHandler == nil && acquiringHandler == nil {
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
	})
}

// secretRoute serves handler when the request's {secret} is secret, and
// answers anything else as Laravel answers a path no route has: 404.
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
