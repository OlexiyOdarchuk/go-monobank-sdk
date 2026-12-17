package laravelmonobank

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
)

// Names of the webhook routes, for urls.Route, for example to build the
// URL for personal.Client.SetWebHook or an invoice's WebHookURL.
const (
	PersonalWebhookRoute  = "monobank.webhooks.personal"
	AcquiringWebhookRoute = "monobank.webhooks.acquiring"
)

const (
	personalWebhookPrefix       = "/webhooks/monobank/personal/"
	defaultAcquiringWebhookPath = "/webhooks/monobank/acquiring"
	// dedupCapacity is the size of the in-memory deduper a handler gets
	// when the application sets none, as in the webhook example.
	dedupCapacity = 1024
)

// buildWebhooks builds the handler of each webhook route that cfg mounts,
// and refuses a route that would answer the bank 200 and lose its events,
// or could not fetch the key.
func (m *Monobank) buildWebhooks(cfg *Config) error {
	return errors.Join(m.buildPersonalWebhook(cfg), m.buildAcquiringWebhook(cfg))
}

func (m *Monobank) buildPersonalWebhook(cfg *Config) error {
	opts := cfg.PersonalWebhook
	if opts.OnEvent == nil && cfg.PersonalWebhookPath == "" && cfg.PersonalWebhookSecret == "" {
		return nil
	}
	if opts.OnEvent == nil {
		return fmt.Errorf("the personal webhook route is mounted (%s or Config.PersonalWebhookPath is set), "+
			"but Config.PersonalWebhook.OnEvent is nil, so the bank's events would be confirmed and lost: "+
			"set OnEvent, or unset %s", envPersonalWebhookSecret, envPersonalWebhookSecret)
	}
	path := cfg.PersonalWebhookPath
	if path == "" {
		if cfg.PersonalWebhookSecret == "" {
			return fmt.Errorf("laravelmonobank.Config.PersonalWebhook.OnEvent is set, but %s is not: set it to a random string "+
				"of at least 32 letters and digits (openssl rand -hex 32), or set Config.PersonalWebhookPath",
				envPersonalWebhookSecret)
		}
		path = personalWebhookPrefix + cfg.PersonalWebhookSecret
	}
	if err := checkPath("PersonalWebhookPath", path); err != nil {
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
	m.personalWebhook, m.personalWebhookPath = handler, path

	return nil
}

func (m *Monobank) buildAcquiringWebhook(cfg *Config) error {
	opts := cfg.AcquiringWebhook
	if opts.OnEvent == nil && cfg.AcquiringWebhookPath == "" {
		return nil
	}
	if opts.OnEvent == nil {
		return errors.New("laravelmonobank.Config.AcquiringWebhookPath is set, but Config.AcquiringWebhook.OnEvent is nil, " +
			"so the bank's events would be confirmed and lost: set OnEvent, or leave the path empty")
	}
	path := cfg.AcquiringWebhookPath
	if path == "" {
		path = defaultAcquiringWebhookPath
	}
	if err := checkPath("AcquiringWebhookPath", path); err != nil {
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
	m.acquiringWebhook, m.acquiringWebhookPath = handler, path

	return nil
}

// checkPath refuses a webhook path that is not a plain path. A route
// parameter ({name}) would match any segment, so a secret segment would no
// longer keep the address unguessable. The message does not quote the path,
// which may hold a secret.
func checkPath(field, path string) error {
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("laravelmonobank.Config.%s must start with /", field)
	}
	if strings.ContainsAny(path, "{} \t\r\n") {
		return fmt.Errorf("laravelmonobank.Config.%s must be a plain path, without route parameters or spaces", field)
	}

	return nil
}

// mountWebhooks adds the webhook routes as bare routes: without the web
// group's session and CSRF check, which would answer the bank's POST 403,
// and without the API group's middleware, such as an application's own
// authentication. Router.Handle passes the body to the SDK's handler
// unread, as the signature check needs it.
func (m *Monobank) mountWebhooks(app *laravel.Registrar) {
	personalHandler, personalPath := m.personalWebhook, m.personalWebhookPath
	acquiringHandler, acquiringPath := m.acquiringWebhook, m.acquiringWebhookPath
	if personalHandler == nil && acquiringHandler == nil {
		return
	}
	app.Bare(func(route *routing.Router, _ *config.Config) {
		if personalHandler != nil {
			// The bank checks the address with a GET and sets the webhook
			// only when it gets 200.
			route.Handle("GET "+personalPath, personalHandler)
			route.Handle("POST "+personalPath, personalHandler).Name(PersonalWebhookRoute)
		}
		if acquiringHandler != nil {
			route.Handle("POST "+acquiringPath, acquiringHandler).Name(AcquiringWebhookRoute)
		}
	})
}
