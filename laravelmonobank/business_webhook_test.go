package laravelmonobank_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	laravel "go.laravel.com"
	"go.laravel.com/urls"
)

const businessPath = "/webhooks/monobank/business"

func businessOptions(r *runs) *business.WebhookHandlerOptions {
	return &business.WebhookHandlerOptions{
		SigningSecrets: []string{"test-signing-secret"},
		Tokens:         func(context.Context) ([]string, error) { return []string{"access-token"}, nil },
		OnEvent: func(_ context.Context, e *business.WebhookEvent) error {
			if e.Payment.ID != "payment_123" {
				return errors.New("unexpected payment")
			}
			return r.run()
		},
		OnUnparsed: func(context.Context, *business.UnparsedWebhook) error {
			return errors.New("unexpected unparsed payment")
		},
	}
}

func paymentRequest(t *testing.T, path, secret, token string) *http.Request {
	t.Helper()
	s := monobanktest.NewBusinessWebhookSigner(t, secret, token)
	req := s.Request(t, path, "payment.incoming", []byte(`{"version":1,"payment":{"id":"payment_123","time":1789043696,"amount":1.00,"currencyCode":"UAH","reverse":false,"status":"DONE"}}`))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	return req
}

func TestBusinessWebhook(t *testing.T) {
	for _, override := range []string{"", "/payments/incoming"} {
		t.Run("path"+override, func(t *testing.T) {
			var r runs
			client := newApp(t, nil, func(cfg *laravelmonobank.Config) {
				cfg.BusinessWebhook = businessOptions(&r)
				cfg.BusinessWebhookPath = override
			})
			path := override
			if path == "" {
				path = businessPath
			}
			ctx := client.Context()
			if got, err := laravelmonobank.From(ctx).BusinessWebhookPath(); err != nil || got != path {
				t.Fatalf("path %q, %v", got, err)
			}
			if got, err := urls.Route(ctx, laravelmonobank.BusinessWebhookRoute); err != nil || !strings.HasSuffix(got, path) {
				t.Fatalf("route %q, %v", got, err)
			}
			client.Do(fromTheBank(http.MethodGet, path, "", nil)).AssertStatus(405)
			client.Do(paymentRequest(t, path, "wrong", "access-token")).AssertStatus(401)
			client.Do(paymentRequest(t, path, "test-signing-secret", "wrong")).AssertStatus(401)
			client.Do(paymentRequest(t, path, "test-signing-secret", "access-token")).AssertStatus(200)
			if r.count.Load() != 1 {
				t.Fatal("expected one verified payment")
			}
		})
	}
}

func TestBusinessStoreFailure(t *testing.T) {
	var logged strings.Builder
	var r runs
	cause := errors.New("private-store-error")
	var reported error
	client := newAppWith(t, laravel.Options{Logger: slog.New(slog.NewTextHandler(&logged, nil))}, nil, func(cfg *laravelmonobank.Config) {
		opts := businessOptions(&r)
		opts.Tokens = func(context.Context) ([]string, error) { return nil, cause }
		opts.OnError = func(err error) { reported = err }
		cfg.BusinessWebhook = opts
	})
	resp := client.Do(paymentRequest(t, businessPath, "test-signing-secret", "access-token"))
	resp.AssertStatus(503)
	if !errors.Is(reported, cause) || r.count.Load() != 0 {
		t.Fatal("expected only OnError to receive the store failure")
	}
	assertNotContains(t, logged.String(), cause.Error())
	assertNotContains(t, resp.Body, cause.Error())
}

func TestBusinessWebhookConfiguration(t *testing.T) {
	client := newApp(t, nil)
	client.Do(fromTheBank(http.MethodPost, businessPath, "", nil)).AssertStatus(404)
	if _, err := laravelmonobank.From(client.Context()).BusinessWebhookPath(); !errors.Is(err, laravelmonobank.ErrNotConfigured) {
		t.Fatalf("disabled route: %v", err)
	}
	for _, path := range []string{"relative", "/x/{id}", "/x//y", installmentPath, personalPath, acquiringPath} {
		got := startError(t, nil, func(cfg *laravelmonobank.Config) {
			cfg.BusinessWebhook = businessOptions(&runs{})
			cfg.BusinessWebhookPath = path
		})
		assertContains(t, got, "BusinessWebhookPath")
		assertNotContains(t, got, path)
	}
	assertContains(t, startError(t, nil, func(cfg *laravelmonobank.Config) { cfg.BusinessWebhookPath = "/payments" }), "requires BusinessWebhook")
	assertContains(t, startError(t, nil, func(cfg *laravelmonobank.Config) { cfg.BusinessWebhook = &business.WebhookHandlerOptions{} }), "business webhook")
}
