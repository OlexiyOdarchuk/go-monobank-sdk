package laravelmonobank_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"go.laravel.com/webtest"
)

// A personal event the bank signed (a jar top-up), the bank's key that
// verifies it, and that key's id: the vector of the webhook package's tests.
const (
	personalBody   = `{"type":"StatementItem","data":{"account":"GdIXP9tJybhRwW4yl457iw","statementItem":{"id":"XfHmJ0KH0p1jVAw58w","time":1778612175,"description":"Поповнення «Донатики🥰»","mcc":4829,"originalMcc":4829,"amount":-20000,"operationAmount":-20000,"currencyCode":980,"commissionRate":0,"cashbackAmount":0,"balance":62360,"hold":true,"receiptId":"ACAB-X504-7TP3-143T"}}}`
	personalSign   = "hqiXbiDWs4lCkg/i9cZaqWBHgvio2PhGNnzkBiU7MBJxnODkMf8RYKsaLke8gbm+1XSvZgmMHPYFw3XswwL7Qw=="
	personalPubKey = "BNDZP+AGoRC+ER1plDSUCHOw2/aBNIocmD2gS/v34/b0iQ1HBo+oS3/f402e3OXA5uCxakSjuxGMP6X0XP9VIUk="
	personalKeyID  = "2626ff34473bb66260b930af946fa9641a06bcd4"

	// acquiringSecret is the acquiring route's path secret, another than the
	// personal one.
	acquiringSecret = "fedcba9876543210fedcba9876543210"
	personalPath    = "/webhooks/monobank/personal/" + webhookSecret
	acquiringPath   = "/webhooks/monobank/acquiring/" + acquiringSecret

	acquiringBody = `{"invoiceId":"p2_9ZgpZVsl3","status":"success","amount":4200,"ccy":980,"modifiedDate":"2026-12-16T10:01:00Z"}`
)

// runs counts how often OnEvent ran, and fails the first failFirst runs.
type runs struct {
	count     atomic.Int32
	failFirst int32
}

func (r *runs) run() error {
	if r.count.Add(1) <= r.failFirst {
		return errors.New("OnEvent failed on purpose")
	}

	return nil
}

// bank is a fake bank that serves the personal key on /bank/sync and the
// signer's acquiring key on /api/merchant/pubkey.
func bank(t *testing.T, signer *monobanktest.AcquiringWebhookSigner) *monobanktest.Server {
	return monobanktest.NewServer(t).
		WithServerKey(map[string]any{
			"serverKeyId":    personalKeyID,
			"serverPubKey":   personalPubKey,
			"serverTimeMsec": 1778612175000,
		}).
		WithAcquiringPubKey(signer)
}

// webhookApp is an application with both webhook routes, whose OnEvent
// counts in r.
func webhookApp(t *testing.T, r *runs, signer *monobanktest.AcquiringWebhookSigner) *laraveltest.Client {
	t.Helper()
	srv := bank(t, signer)

	return newApp(t, map[string]string{
		"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
		"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET":  webhookSecret,
		"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
	}, func(cfg *laravelmonobank.Config) {
		cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
		cfg.PersonalWebhook.OnEvent = func(ctx context.Context, event *webhook.Response) error {
			// The ctx carries the application.
			_ = laravelmonobank.From(ctx)
			if event.Data.Transaction.ID != "XfHmJ0KH0p1jVAw58w" {
				t.Errorf("transaction id: got %q", event.Data.Transaction.ID)
			}

			return r.run()
		}
		cfg.AcquiringWebhook.OnEvent = func(ctx context.Context, invoice *acquiring.InvoiceStatusResponse) error {
			_ = laravelmonobank.From(ctx)
			if invoice.InvoiceID != "p2_9ZgpZVsl3" {
				t.Errorf("invoice id: got %q", invoice.InvoiceID)
			}

			return r.run()
		}
	})
}

// fromTheBank is a request as the bank sends it: from another site, so a
// CSRF check would refuse it without a token. The test client says
// same-origin unless told otherwise.
func fromTheBank(method, path, body string, header map[string]string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range header {
		req.Header.Set(name, value)
	}

	return req
}

func postPersonal(client *laraveltest.Client, xSign, body string) *webtest.Response {
	header := map[string]string{"X-Key-Id": personalKeyID}
	if xSign != "" {
		header["X-Sign"] = xSign
	}

	return client.Do(fromTheBank(http.MethodPost, personalPath, body, header))
}

func TestASignedPersonalEventRunsOnEventOnce(t *testing.T) {
	var r runs
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))

	postPersonal(client, personalSign, personalBody).AssertStatus(http.StatusOK)
	// The bank's redelivery of the same event.
	postPersonal(client, personalSign, personalBody).AssertStatus(http.StatusOK)
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times, want 1", got)
	}
}

func TestAnUnsignedOrForgedPersonalEventIs401(t *testing.T) {
	var r runs
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))

	postPersonal(client, "", personalBody).AssertStatus(http.StatusUnauthorized)
	forged := strings.Replace(personalBody, "-20000", "-10", 2)
	postPersonal(client, personalSign, forged).AssertStatus(http.StatusUnauthorized)
	if got := r.count.Load(); got != 0 {
		t.Errorf("OnEvent ran %d times, want 0", got)
	}
}

func TestAFailedOnEventAnswers500AndTheRedeliveryRunsItAgain(t *testing.T) {
	r := runs{failFirst: 1}
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))

	postPersonal(client, personalSign, personalBody).AssertStatus(http.StatusInternalServerError)
	postPersonal(client, personalSign, personalBody).AssertStatus(http.StatusOK)
	postPersonal(client, personalSign, personalBody).AssertStatus(http.StatusOK)
	if got := r.count.Load(); got != 2 {
		t.Errorf("OnEvent ran %d times, want 2", got)
	}
}

func TestTheBanksGetOnThePersonalRouteIs200(t *testing.T) {
	var r runs
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))

	client.Do(fromTheBank(http.MethodGet, personalPath, "", nil)).AssertStatus(http.StatusOK)
}

// A wrong secret is answered as a path no route has, with the bank's own
// signature and body: the route runs nothing for it.
func TestAWrongPathSecretIsAnsweredAsAnUnknownPath(t *testing.T) {
	var r runs
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))
	signed := map[string]string{"X-Key-Id": personalKeyID, "X-Sign": personalSign}
	unknown := client.Do(fromTheBank(http.MethodPost, "/no/such/path", personalBody, signed))
	unknown.AssertStatus(http.StatusNotFound)

	for _, req := range []*http.Request{
		fromTheBank(http.MethodPost, "/webhooks/monobank/personal/"+acquiringSecret, personalBody, signed),
		fromTheBank(http.MethodPost, "/webhooks/monobank/personal/"+webhookSecret+"x", personalBody, signed),
		fromTheBank(http.MethodGet, "/webhooks/monobank/personal/"+webhookSecret[1:], "", nil),
		fromTheBank(http.MethodPost, "/webhooks/monobank/acquiring/"+webhookSecret, acquiringBody, nil),
	} {
		got := client.Do(req)
		got.AssertStatus(http.StatusNotFound)
		if got.Body != unknown.Body {
			t.Errorf("%s %s: body %q, want the unknown path's %q", req.Method, req.URL.Path, got.Body, unknown.Body)
		}
	}
	if got := r.count.Load(); got != 0 {
		t.Errorf("OnEvent ran %d times, want 0", got)
	}
}

func TestASignedAcquiringWebhookRunsOnEventOnce(t *testing.T) {
	var r runs
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	client := webhookApp(t, &r, signer)
	xSign := signer.Sign(t, []byte(acquiringBody))

	for range 2 {
		client.Do(fromTheBank(http.MethodPost, acquiringPath, acquiringBody, map[string]string{"X-Sign": xSign})).
			AssertStatus(http.StatusOK)
	}
	client.Do(fromTheBank(http.MethodPost, acquiringPath, acquiringBody, nil)).AssertStatus(http.StatusUnauthorized)
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times, want 1", got)
	}
}

func TestTheAcquiringRouteHasNoGet(t *testing.T) {
	var r runs
	client := webhookApp(t, &r, monobanktest.NewAcquiringWebhookSigner(t))

	client.Do(fromTheBank(http.MethodGet, acquiringPath, "", nil)).AssertStatus(http.StatusMethodNotAllowed)
}

// An application route with the webhook route's pattern: Laravel refuses to
// start.
func TestARouteOfTheApplicationAtTheWebhookPathStopsTheStart(t *testing.T) {
	_, err := laravel.New(laravel.Options{
		Config: laraveltest.Config(),
		Env: config.NewEnv(env(map[string]string{
			"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
			"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
		})),
		Packages: []laravel.Package{laravelmonobank.New(func(cfg *laravelmonobank.Config) {
			cfg.AcquiringWebhook.OnEvent = onAcquiring
		})},
		Routes: laravel.Routes{Bare: func(route *routing.Router, _ *config.Config) {
			route.Post("/webhooks/monobank/acquiring/{other}", func(*web.Request) *web.Response { return web.Text("ok") })
		}},
	})
	if err == nil {
		t.Fatal("the application started with two routes at the acquiring webhook's path")
	}
	// The error shows the route's pattern, not its secret.
	assertNotContains(t, err.Error(), acquiringSecret)
}

func TestAnAcquiringOnlyApplicationHasNoPersonalRoute(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	srv := bank(t, signer)
	client := newApp(t, map[string]string{
		"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
		"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
	}, func(cfg *laravelmonobank.Config) {
		cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
		cfg.AcquiringWebhook.OnEvent = onAcquiring
	})

	client.Do(fromTheBank(http.MethodGet, personalPath, "", nil)).AssertStatus(http.StatusNotFound)
	xSign := signer.Sign(t, []byte(acquiringBody))
	client.Do(fromTheBank(http.MethodPost, acquiringPath, acquiringBody, map[string]string{"X-Sign": xSign})).
		AssertStatus(http.StatusOK)
}

func TestTheTestTokenFetchesTheAcquiringKey(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	srv := bank(t, signer)
	var r runs
	client := newApp(t, map[string]string{
		"MONOBANK_ACQUIRING_TEST_TOKEN":          "test-token",
		"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
	}, func(cfg *laravelmonobank.Config) {
		cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
		cfg.AcquiringWebhook.OnEvent = func(context.Context, *acquiring.InvoiceStatusResponse) error { return r.run() }
	})

	xSign := signer.Sign(t, []byte(acquiringBody))
	client.Do(fromTheBank(http.MethodPost, acquiringPath, acquiringBody, map[string]string{"X-Sign": xSign})).
		AssertStatus(http.StatusOK)
}
