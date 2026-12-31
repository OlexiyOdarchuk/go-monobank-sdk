package laravelmonobank_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	bankapi "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"go.laravel.com/webtest"
)

// personalSigner signs personal events with a key of the test's own and is
// the source of that key: the published vector has one body only.
type personalSigner struct{ key *ecdsa.PrivateKey }

func newPersonalSigner(t *testing.T) personalSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	return personalSigner{key}
}

func (s personalSigner) ServerKey(context.Context) (*bankapi.ServerKey, error) {
	return &bankapi.ServerKey{ID: personalKeyID, PubKey: &s.key.PublicKey}, nil
}

func (s personalSigner) header(t *testing.T, body string) map[string]string {
	t.Helper()
	sum := sha256.Sum256([]byte(body))
	sign, err := ecdsa.SignASN1(rand.Reader, s.key, sum[:])
	if err != nil {
		t.Fatal(err)
	}

	return map[string]string{"X-Sign": base64.StdEncoding.EncodeToString(sign), "X-Key-Id": personalKeyID}
}

// rawRoutes is an application with the personal, acquiring and installment
// routes, and what their receivers were given.
type rawRoutes struct {
	client    *laraveltest.Client
	personal  personalSigner
	acquiring *monobanktest.AcquiringWebhookSigner

	events, errors int
	unparsed       []string

	personalKeys    *webhook.MemoryDeduper
	acquiringKeys   *acquiring.MemoryDeduper
	installmentKeys *installment.MemoryDeduper
}

func newRawRoutes(t *testing.T) *rawRoutes {
	t.Helper()
	a := &rawRoutes{
		personal: newPersonalSigner(t), acquiring: monobanktest.NewAcquiringWebhookSigner(t),
		personalKeys: webhook.NewMemoryDeduper(8), acquiringKeys: acquiring.NewMemoryDeduper(8),
		installmentKeys: installment.NewMemoryDeduper(8),
	}
	srv := bank(t, a.acquiring)
	onError := func(error) { a.errors++ }
	a.client = newApp(t, map[string]string{
		"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
		"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET":  webhookSecret,
		"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
		"MONOBANK_INSTALLMENT_STORE_ID":          "test_store_with_confirm",
		"MONOBANK_INSTALLMENT_SECRET":            installmentSecret,
	}, func(cfg *laravelmonobank.Config) {
		cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
		cfg.PersonalWebhook = webhook.Options{
			Keys: a.personal, Dedup: a.personalKeys, OnError: onError,
			OnEvent: func(context.Context, *webhook.Response) error { a.events++; return nil },
			OnUnparsed: func(_ context.Context, u *webhook.Unparsed) error {
				a.unparsed = append(a.unparsed, string(u.Body))

				return nil
			},
		}
		cfg.AcquiringWebhook = acquiring.WebhookHandlerOptions{
			Dedup: a.acquiringKeys, OnError: onError,
			OnEvent: func(context.Context, *acquiring.InvoiceStatusResponse) error { a.events++; return nil },
			OnUnparsed: func(_ context.Context, u *acquiring.UnparsedWebhook) error {
				a.unparsed = append(a.unparsed, string(u.Body))

				return nil
			},
		}
		cfg.InstallmentCallback = installment.CallbackHandlerOptions{
			Dedup: a.installmentKeys, OnError: onError,
			OnEvent: func(context.Context, *installment.OrderStateInfo) error { a.events++; return nil },
		}
	})

	return a
}

// installmentSign signs body as the bank signs a callback of the test store.
func installmentSign(body string) string {
	mac := hmac.New(sha256.New, []byte(installmentSecret))
	mac.Write([]byte(body))

	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// post sends body to path, signed as signedBody.
func (a *rawRoutes) post(t *testing.T, path, body, signedBody string) *webtest.Response {
	t.Helper()
	var header map[string]string
	switch path {
	case personalPath:
		header = a.personal.header(t, signedBody)
	case acquiringPath:
		header = map[string]string{"X-Sign": a.acquiring.Sign(t, []byte(signedBody))}
	case installmentPath:
		header = map[string]string{installment.HeaderSignature: installmentSign(signedBody)}
	}

	return a.client.Do(fromTheBank(http.MethodPost, path, body, header))
}

func (a *rawRoutes) keys() int {
	return a.personalKeys.Len() + a.acquiringKeys.Len() + a.installmentKeys.Len()
}

// Laravel's parser would answer 400 before the receiver sees the body. The
// receiver decides instead: OnUnparsed gets the body as it was sent, and
// installment, which has no OnUnparsed, answers its own 400 and tells
// OnError.
func TestASignedBodyThatIsNotJSONReachesTheReceiver(t *testing.T) {
	const body = `{"type":"StatementItem",`
	for _, path := range []string{personalPath, acquiringPath, installmentPath} {
		t.Run(path, func(t *testing.T) {
			a := newRawRoutes(t)
			res := a.post(t, path, body, body)
			if path == installmentPath {
				res.AssertStatus(http.StatusBadRequest)
				if a.errors != 1 {
					t.Errorf("OnError ran %d times, want 1", a.errors)
				}
			} else {
				res.AssertStatus(http.StatusOK)
				if len(a.unparsed) != 1 || a.unparsed[0] != body {
					t.Errorf("OnUnparsed got %q, want the signed body once", a.unparsed)
				}
			}
			if a.events != 0 {
				t.Errorf("OnEvent ran %d times, want 0", a.events)
			}
		})
	}
}

// Laravel's parser refuses a repeated key too. The receiver decides on it:
// OnUnparsed gets the body, and installment, which has none, answers its own
// 400 and tells OnError.
func TestASignedBodyWithARepeatedKeyReachesTheReceiver(t *testing.T) {
	for path, body := range map[string]string{
		personalPath:    strings.Replace(personalBody, `{`, `{"type":"StatementItem",`, 1),
		acquiringPath:   strings.Replace(acquiringBody, `{`, `{"status":"success",`, 1),
		installmentPath: strings.Replace(installmentBody, `{`, `{"state":"IN_PROCESS",`, 1),
	} {
		t.Run(path, func(t *testing.T) {
			a := newRawRoutes(t)
			res := a.post(t, path, body, body)
			if path == installmentPath {
				res.AssertStatus(http.StatusBadRequest)
				if a.errors != 1 {
					t.Errorf("OnError ran %d times, want 1", a.errors)
				}
			} else {
				res.AssertStatus(http.StatusOK)
				if len(a.unparsed) != 1 || a.unparsed[0] != body {
					t.Errorf("OnUnparsed got %q, want the signed body once", a.unparsed)
				}
			}
			if a.events != 0 {
				t.Errorf("OnEvent ran %d times, want 0", a.events)
			}
		})
	}
}

// Whatever the body is, one that is not signed is the receiver's 401, and
// nothing of it stays.
func TestABodyWithoutAValidSignatureLeavesNoTrace(t *testing.T) {
	for path, valid := range map[string]string{
		personalPath: personalBody, acquiringPath: acquiringBody, installmentPath: installmentBody,
	} {
		for name, body := range map[string]string{"valid JSON": valid, "not JSON": `{"type":`} {
			t.Run(path+" "+name, func(t *testing.T) {
				a := newRawRoutes(t)
				a.post(t, path, body, body+" ").AssertStatus(http.StatusUnauthorized)
				a.client.Do(fromTheBank(http.MethodPost, path, body, nil)).AssertStatus(http.StatusUnauthorized)
				if a.events != 0 || len(a.unparsed) != 0 || a.keys() != 0 {
					t.Errorf("%d events, %d unparsed, %d keys, want none", a.events, len(a.unparsed), a.keys())
				}
				// The bank's own event is still handled.
				a.post(t, path, valid, valid).AssertStatus(http.StatusOK)
				if a.events != 1 {
					t.Errorf("OnEvent ran %d times, want 1", a.events)
				}
			})
		}
	}
}

// A wrong path secret is Laravel's 404 whatever the body is, and the
// receiver does not run.
func TestAWrongPathSecretIs404ForABodyThatIsNotJSON(t *testing.T) {
	a := newRawRoutes(t)
	const body = `{"type":`
	for _, path := range []string{personalPath, acquiringPath} {
		wrong := path[:len(path)-1] + "x"
		res := a.client.Do(fromTheBank(http.MethodPost, wrong, body, a.personal.header(t, body)))
		res.AssertStatus(http.StatusNotFound)
		unknown := a.client.Do(fromTheBank(http.MethodPost, "/webhooks/monobank/unknown", body, nil))
		if res.Body != unknown.Body {
			t.Errorf("%s: the body differs from an unknown path's", path)
		}
	}
	if a.errors != 0 || len(a.unparsed) != 0 {
		t.Errorf("the receiver ran: %d errors, %d unparsed", a.errors, len(a.unparsed))
	}
}

// The relay's targets verify the bank's signature themselves, so the body
// has to reach them byte for byte.
func TestTheRelayGetsTheBodyAsItWasSent(t *testing.T) {
	signer := newPersonalSigner(t)
	got := make(chan [2]string, 1)
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- [2]string{string(body), r.Header.Get("X-Sign")}
	}))
	defer target.Close()
	events, err := relay.New(relay.Options{Targets: []relay.Target{{URL: target.URL}}, AnyAccount: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := events.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	}()
	client := newApp(t, map[string]string{"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET": webhookSecret},
		func(cfg *laravelmonobank.Config) {
			cfg.PersonalWebhook.Keys = signer
			cfg.PersonalWebhook.Relay = events
			cfg.PersonalWebhook.OnEvent = onPersonal
		})

	// A repeated key, unusual spaces, and the time of an event sent now.
	body := strings.Replace(personalBody, `{`, "{ \"type\" :\t\"StatementItem\",\r\n", 1)
	body = strings.Replace(body, `"time":1778612175`, fmt.Sprintf(`"time":%d`, time.Now().Unix()), 1) + "\n"
	header := signer.header(t, body)
	client.Do(fromTheBank(http.MethodPost, personalPath, body, header)).AssertStatus(http.StatusOK)
	select {
	case sent := <-got:
		if sent[0] != body || sent[1] != header["X-Sign"] {
			t.Errorf("the target got %q, want the body and the signature as sent", sent)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the target got nothing")
	}
}

// A second route of the application at one of the addresses would take the
// bank's events or never run, so Laravel refuses to start.
func TestARouteOfTheApplicationAtAWebhookAddressStopsTheStart(t *testing.T) {
	for _, pattern := range []string{"/webhooks/monobank/personal/{other}", "/webhooks/monobank/acquiring/{other}", installmentPath} {
		_, err := laravel.New(laravel.Options{
			Config: laraveltest.Config(),
			Env: config.NewEnv(env(map[string]string{
				"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
				"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET":  webhookSecret,
				"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
				"MONOBANK_INSTALLMENT_STORE_ID":          "test_store_with_confirm",
				"MONOBANK_INSTALLMENT_SECRET":            installmentSecret,
			})),
			Packages: []laravel.Package{laravelmonobank.New(func(cfg *laravelmonobank.Config) {
				cfg.PersonalWebhook.OnEvent = onPersonal
				cfg.AcquiringWebhook.OnEvent = onAcquiring
				cfg.InstallmentCallback.OnEvent = func(context.Context, *installment.OrderStateInfo) error { return nil }
			})},
			Routes: laravel.Routes{Bare: func(route *routing.Router, _ *config.Config) {
				route.Post(pattern, func(*web.Request) *web.Response { return web.Text("ok") })
			}},
		})
		if err == nil {
			t.Errorf("the application started with two routes at %s", pattern)

			continue
		}
		assertNotContains(t, err.Error(), webhookSecret)
		assertNotContains(t, err.Error(), acquiringSecret)
	}
}
