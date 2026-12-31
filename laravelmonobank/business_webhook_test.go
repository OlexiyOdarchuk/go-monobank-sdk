package laravelmonobank_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/urls"
	"go.laravel.com/web"
)

const (
	businessPath          = "/webhooks/monobank/business"
	businessSigningSecret = "test-signing-secret"
	businessAccessToken   = "test-access-token"
	businessBody          = `{"version":1,"payment":{"id":"payment_123","time":1789043696,"amount":1.00,"currencyCode":"UAH","reverse":false,"status":"DONE"}}`
)

// businessOptions are options of the business route whose OnEvent counts
// in r.
func businessOptions(t *testing.T, r *runs) business.WebhookHandlerOptions {
	t.Helper()

	return business.WebhookHandlerOptions{
		SigningSecrets: []string{businessSigningSecret},
		Tokens:         func(context.Context) ([]string, error) { return []string{businessAccessToken}, nil },
		OnEvent: func(ctx context.Context, e *business.WebhookEvent) error {
			// The ctx carries the application.
			_ = laravelmonobank.From(ctx)
			if e.Payment.ID != "payment_123" {
				t.Errorf("payment id: got %q", e.Payment.ID)
			}

			return r.run()
		},
		OnUnparsed: func(_ context.Context, u *business.UnparsedWebhook) error {
			t.Errorf("unparsed event: %s", u.Reason)

			return nil
		},
	}
}

// businessApp is an application with the business route, whose OnEvent
// counts in r; configure, when given, changes the rest of the settings.
func businessApp(t *testing.T, r *runs, configure ...func(cfg *laravelmonobank.Config)) *laraveltest.Client {
	t.Helper()

	return newApp(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.BusinessWebhook = businessOptions(t, r)
		for _, c := range configure {
			c(cfg)
		}
	})
}

// businessDelivery is a payment event as the bank sends it. Each call makes
// another event id, for the same payment and status.
func businessDelivery(t *testing.T, path, signingSecret, accessToken string) *http.Request {
	t.Helper()
	req := monobanktest.NewBusinessWebhookSigner(t, signingSecret, accessToken).
		Request(t, path, "payment.incoming", []byte(businessBody))
	req.Header.Set("Sec-Fetch-Site", "cross-site")

	return req
}

func TestASignedBusinessEventRunsOnEventOnce(t *testing.T) {
	var r runs
	client := businessApp(t, &r)

	// The second one is a repeat: the in-memory deduper answers it.
	for range 2 {
		client.Do(businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)).AssertStatus(http.StatusOK)
	}
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times, want 1", got)
	}
}

func TestABusinessEventWithAWrongTokenOrSignatureIs401(t *testing.T) {
	var r runs
	client := businessApp(t, &r)

	client.Do(businessDelivery(t, businessPath, businessSigningSecret, "wrong")).AssertStatus(http.StatusUnauthorized)
	client.Do(businessDelivery(t, businessPath, "wrong", businessAccessToken)).AssertStatus(http.StatusUnauthorized)
	client.Do(fromTheBank(http.MethodPost, businessPath, businessBody, nil)).AssertStatus(http.StatusUnauthorized)
	if got := r.count.Load(); got != 0 {
		t.Errorf("OnEvent ran %d times, want 0", got)
	}
}

func TestAFailedBusinessOnEventAnswers500AndTheRepeatRunsItAgain(t *testing.T) {
	r := runs{failFirst: 1}
	client := businessApp(t, &r)

	client.Do(businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)).
		AssertStatus(http.StatusInternalServerError)
	client.Do(businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)).AssertStatus(http.StatusOK)
	if got := r.count.Load(); got != 2 {
		t.Errorf("OnEvent ran %d times, want 2", got)
	}
}

func TestTheBusinessRouteKeepsTheApplicationsLimitAndDeduper(t *testing.T) {
	var r runs
	own := business.NewMemoryDeduper(8)
	client := businessApp(t, &r, func(cfg *laravelmonobank.Config) {
		cfg.BusinessWebhook.Dedup = own
		cfg.BusinessWebhook.MaxBodyBytes = int64(len(businessBody))
	})

	client.Do(businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)).AssertStatus(http.StatusOK)
	if got := own.Len(); got != 1 {
		t.Errorf("the application's deduper has %d keys, want 1", got)
	}

	small := businessApp(t, &r, func(cfg *laravelmonobank.Config) {
		cfg.BusinessWebhook.MaxBodyBytes = int64(len(businessBody)) - 1
	})
	small.Do(businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)).
		AssertStatus(http.StatusRequestEntityTooLarge)
}

func TestTheBusinessRouteHasNoGet(t *testing.T) {
	var r runs
	businessApp(t, &r).Do(fromTheBank(http.MethodGet, businessPath, "", nil)).AssertStatus(http.StatusMethodNotAllowed)
}

// The path helper, the route's name and the route agree, for the default
// path and for the application's own.
func TestTheBusinessWebhookPathIsWhatTheRouteServes(t *testing.T) {
	for own, want := range map[string]string{
		"":                   businessPath,
		"/payments/incoming": "/payments/incoming",
		"/Pay_1/in-2":        "/Pay_1/in-2",
	} {
		t.Run(want, func(t *testing.T) {
			var r runs
			client := businessApp(t, &r, func(cfg *laravelmonobank.Config) { cfg.BusinessWebhookPath = own })
			ctx := client.Context()

			if got, err := laravelmonobank.From(ctx).BusinessWebhookPath(); err != nil || got != want {
				t.Errorf("BusinessWebhookPath: got %q, %v, want %q", got, err, want)
			}
			if got, err := urls.Route(ctx, laravelmonobank.BusinessWebhookRoute); err != nil || !strings.HasSuffix(got, want) {
				t.Errorf("urls.Route: got %q, %v, want one ending with %s", got, err, want)
			}
			client.Do(businessDelivery(t, want, businessSigningSecret, businessAccessToken)).AssertStatus(http.StatusOK)
			if own != "" {
				client.Do(businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)).
					AssertStatus(http.StatusNotFound)
			}
		})
	}
}

// The cause can carry a value of the store, so it goes to OnError alone:
// not to the bank, and not to Laravel's log.
func TestAFailingTokenStoreIs503AndOnlyOnErrorHearsWhy(t *testing.T) {
	cause := errors.New("private-store-error")
	var logged strings.Builder
	var reported []error
	var r runs
	client := newAppWith(t, laravel.Options{
		Logger: slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}, nil, func(cfg *laravelmonobank.Config) {
		cfg.BusinessWebhook = businessOptions(t, &r)
		cfg.BusinessWebhook.Tokens = func(context.Context) ([]string, error) { return nil, cause }
		cfg.BusinessWebhook.OnError = func(err error) { reported = append(reported, err) }
	})

	res := client.Do(businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken))
	res.AssertStatus(http.StatusServiceUnavailable)
	if len(reported) != 1 || !errors.Is(reported[0], cause) {
		t.Errorf("OnError got %v, want the store's error once", reported)
	}
	if got := r.count.Load(); got != 0 {
		t.Errorf("OnEvent ran %d times, want 0", got)
	}
	for _, private := range []string{cause.Error(), businessSigningSecret, businessAccessToken} {
		assertNotContains(t, logged.String(), private)
		assertNotContains(t, res.Body, private)
	}
}

// The business token alone mounts no route: OnEvent does.
func TestTheBusinessClientAloneMountsNoRoute(t *testing.T) {
	client := newApp(t, map[string]string{"MONOBANK_BUSINESS_TOKEN": "business-token"})

	client.Do(businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)).AssertStatus(http.StatusNotFound)
	path, err := laravelmonobank.From(client.Context()).BusinessWebhookPath()
	if !errors.Is(err, laravelmonobank.ErrNotConfigured) || path != "" {
		t.Errorf("BusinessWebhookPath: got %q, %v, want ErrNotConfigured", path, err)
	}
	if err != nil {
		assertContains(t, err.Error(), "Config.BusinessWebhook.OnEvent")
	}
}

// Without its route the bank's event gets a 404, which is final, so options
// that are set in part stop the start: a forgotten OnEvent too.
func TestIncompleteBusinessWebhookOptionsStopTheStart(t *testing.T) {
	for field, change := range map[string]func(o *business.WebhookHandlerOptions){
		"SigningSecrets: ":    func(o *business.WebhookHandlerOptions) { o.SigningSecrets = nil },
		"SigningSecrets[0]: ": func(o *business.WebhookHandlerOptions) { o.SigningSecrets = []string{""} },
		"Tokens: ":            func(o *business.WebhookHandlerOptions) { o.Tokens = nil },
		"OnEvent: ":           func(o *business.WebhookHandlerOptions) { o.OnEvent = nil },
		"OnUnparsed: ":        func(o *business.WebhookHandlerOptions) { o.OnUnparsed = nil },
	} {
		got := startError(t, nil, func(cfg *laravelmonobank.Config) {
			cfg.BusinessWebhook = businessOptions(t, &runs{})
			change(&cfg.BusinessWebhook)
		})
		assertContains(t, got, "business webhook")
		assertContains(t, got, field)
		assertNotContains(t, got, businessSigningSecret)
	}

	full := businessOptions(t, &runs{})
	for name, only := range map[string]business.WebhookHandlerOptions{
		"SigningSecrets": {SigningSecrets: full.SigningSecrets},
		"Tokens":         {Tokens: full.Tokens},
		"OnUnparsed":     {OnUnparsed: full.OnUnparsed},
	} {
		t.Run("only "+name, func(t *testing.T) {
			assertContains(t, startError(t, nil, func(cfg *laravelmonobank.Config) { cfg.BusinessWebhook = only }),
				"business webhook")
		})
	}
}

func TestAWrongBusinessWebhookPathStopsTheStart(t *testing.T) {
	const rule = "Config.BusinessWebhookPath must"
	const taken = "Config.BusinessWebhookPath is the address of another webhook route"
	for path, want := range map[string]string{
		"relative": rule, "/": rule, "/x/": rule, "/x//y": rule, "/x/{id}": rule, "/x/../y": rule,
		"/x y": rule, "/шлях": rule, "/x?y=1": rule, "/x\n": rule, "https://example.com/x": rule,
		installmentPath: taken, personalPath: taken, acquiringPath: taken,
	} {
		got := startError(t, nil, func(cfg *laravelmonobank.Config) {
			cfg.BusinessWebhook = businessOptions(t, &runs{})
			cfg.BusinessWebhookPath = path
		})
		assertContains(t, got, want)
		if len(path) > 1 { // the value could be a secret put here by mistake
			assertNotContains(t, got, path)
		}
	}

	assertContains(t, startError(t, nil, func(cfg *laravelmonobank.Config) { cfg.BusinessWebhookPath = "/payments" }),
		"Config.BusinessWebhookPath is set, but")
}

func TestARouteOfTheApplicationAtTheBusinessPathStopsTheStart(t *testing.T) {
	_, err := laravel.New(laravel.Options{
		Config: laraveltest.Config(),
		Env:    config.NewEnv(env(nil)),
		Packages: []laravel.Package{laravelmonobank.New(func(cfg *laravelmonobank.Config) {
			cfg.BusinessWebhook = businessOptions(t, &runs{})
		})},
		Routes: laravel.Routes{Bare: func(route *routing.Router, _ *config.Config) {
			route.Post(businessPath, func(*web.Request) *web.Response { return web.Text("ok") })
		}},
	})
	if err == nil {
		t.Fatal("the application started with two routes at the business webhook's path")
	}
}

// payments is the package of an application, as the README shows it: it
// serves the token endpoint and adds laravelmonobank with the receiver that
// accepts its tokens.
type payments struct {
	onEvent func(ctx context.Context, e *business.WebhookEvent) error
}

func (p payments) Register(app *laravel.Registrar) error {
	env := app.Env()
	tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
		Credentials: []business.TokenCredentials{{
			Login:       env.String("PAYMENTS_LOGIN"),
			TokenSecret: env.String("PAYMENTS_TOKEN_SECRET"),
		}},
	})
	if err != nil {
		return err
	}
	app.Bare(func(route *routing.Router, _ *config.Config) {
		route.Post("/webhooks/monobank/business/token", web.WrapHandler(tokens))
	})
	app.Packages(laravelmonobank.New(func(cfg *laravelmonobank.Config) {
		cfg.BusinessWebhook = business.WebhookHandlerOptions{
			SigningSecrets: []string{env.String("PAYMENTS_SIGNING_SECRET")},
			Tokens:         tokens.Tokens,
			OnEvent:        p.onEvent,
			OnUnparsed:     func(context.Context, *business.UnparsedWebhook) error { return errors.New("unparsed") },
		}
	}))

	return nil
}

func TestTheTokenEndpointOfTheApplicationWorksWithTheRoute(t *testing.T) {
	const login, tokenSecret = "test-login", "test-token-secret-of-at-least-32-bytes"
	var r runs
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{payments{func(context.Context, *business.WebhookEvent) error { return r.run() }}},
	}, laraveltest.Env(env(map[string]string{
		"PAYMENTS_LOGIN":          login,
		"PAYMENTS_TOKEN_SECRET":   tokenSecret,
		"PAYMENTS_SIGNING_SECRET": businessSigningSecret,
	})))

	req := monobanktest.BusinessTokenRequest(t, "/webhooks/monobank/business/token", login, tokenSecret)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res := client.Do(req)
	res.AssertStatus(http.StatusOK)
	var issued struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal([]byte(res.Body), &issued); err != nil {
		t.Fatal(err)
	}

	client.Do(businessDelivery(t, businessPath, businessSigningSecret, issued.AccessToken)).AssertStatus(http.StatusOK)
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times, want 1", got)
	}
}
