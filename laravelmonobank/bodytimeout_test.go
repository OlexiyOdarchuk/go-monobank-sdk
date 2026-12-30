package laravelmonobank_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
)

// deadlines records the read deadlines set for a request, without those
// that remove one.
type deadlines struct {
	*httptest.ResponseRecorder
	set []time.Time
}

func (d *deadlines) SetReadDeadline(at time.Time) error {
	if !at.IsZero() {
		d.set = append(d.set, at)
	}

	return nil
}

// On every route the handler has the SDK's default limit, unless the
// application sets another or none.
func TestTheBodyTimeoutOfTheRoutes(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	routes := []struct {
		path, body string
		header     map[string]string
	}{
		{personalPath, personalBody, map[string]string{"X-Sign": personalSign, "X-Key-Id": personalKeyID}},
		{acquiringPath, acquiringBody, map[string]string{"X-Sign": signer.Sign(t, []byte(acquiringBody))}},
		{installmentPath, installmentBody, map[string]string{installment.HeaderSignature: installmentSignature}},
	}
	payment := paymentRequest(t, businessPath, "test-signing-secret", "access-token")
	paymentBody, err := io.ReadAll(payment.Body)
	if err != nil {
		t.Fatal(err)
	}
	paymentHeader := map[string]string{}
	for name := range payment.Header {
		paymentHeader[name] = payment.Header.Get(name)
	}
	routes = append(routes, struct {
		path, body string
		header     map[string]string
	}{businessPath, string(paymentBody), paymentHeader})
	for name, tt := range map[string]struct{ laravel, route time.Duration }{
		"nothing set":                      {},
		"Laravel's limit":                  {laravel: 30 * time.Second},
		"the application's limit":          {route: 3 * time.Second},
		"the application's and Laravel's":  {laravel: 30 * time.Second, route: 3 * time.Second},
		"none by the application's choice": {route: -1},
	} {
		t.Run(name, func(t *testing.T) {
			srv := bank(t, signer)
			conf := laraveltest.Config()
			conf.Server.BodyTimeout = tt.laravel
			app, err := laravel.New(laravel.Options{
				Config: conf,
				Logger: slog.New(slog.DiscardHandler),
				Env: config.NewEnv(env(map[string]string{
					"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
					"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET":  webhookSecret,
					"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
					"MONOBANK_INSTALLMENT_STORE_ID":          "test_store_with_confirm",
					"MONOBANK_INSTALLMENT_SECRET":            installmentSecret,
				})),
				Packages: []laravel.Package{laravelmonobank.New(func(cfg *laravelmonobank.Config) {
					cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
					cfg.InstallmentOptions = append(cfg.InstallmentOptions, installment.WithBaseURL(srv.URL()))
					cfg.PersonalWebhook.BodyTimeout = tt.route
					cfg.PersonalWebhook.OnEvent = func(context.Context, *webhook.Response) error { return nil }
					cfg.AcquiringWebhook.BodyTimeout = tt.route
					cfg.AcquiringWebhook.OnEvent = func(context.Context, *acquiring.InvoiceStatusResponse) error { return nil }
					cfg.BusinessWebhook = businessOptions(new(runs))
					cfg.BusinessWebhook.BodyTimeout = tt.route
					cfg.InstallmentCallback.BodyTimeout = tt.route
					cfg.InstallmentCallback.OnEvent = func(context.Context, *installment.OrderStateInfo) error { return nil }
				})},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = app.Close() }()
			for _, route := range routes {
				w := &deadlines{ResponseRecorder: httptest.NewRecorder()}
				start := time.Now()
				app.ServeHTTP(w, fromTheBank(http.MethodPost, route.path, route.body, route.header))
				if w.Code != http.StatusOK {
					t.Errorf("%s: got status %d, want 200", route.path, w.Code)
				}
				// Laravel's limit in this test is longer than the SDK's
				// default of 10 s and the application's.
				want := tt.route
				if want == 0 {
					want = 10 * time.Second
				}
				var own time.Duration
				for _, at := range w.set {
					if d := at.Sub(start); d < 20*time.Second {
						own = d
					}
				}
				switch {
				case want < 0 && own != 0:
					t.Errorf("%s: the handler set a deadline %v from the start, want none", route.path, own)
				case want > 0 && (own < want || own > want+5*time.Second):
					t.Errorf("%s: the handler's deadline is %v from the start, want %v", route.path, own, want)
				}
				if tt.laravel > 0 && len(w.set) == 0 {
					t.Errorf("%s: Laravel's limit was not set", route.path)
				}
			}
		})
	}
}
