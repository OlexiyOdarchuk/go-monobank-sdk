package laravelmonobank_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

const mebibyte = 1 << 20

// The size of a body is limited by the handler's MaxBodyBytes alone, 1 MiB
// unless it is set, and one above it is a 413. Laravel's own limit of 2 MiB
// would refuse a body the application allows, with a 408 that asks the bank
// to repeat it.
func TestMaxBodyBytesAloneLimitsTheBodyOfEveryRoute(t *testing.T) {
	personal, acquirer := newPersonalSigner(t), monobanktest.NewAcquiringWebhookSigner(t)
	routes := map[string]struct {
		body    string
		request func(t *testing.T, body string) *http.Request
	}{
		"personal": {personalBody, func(t *testing.T, body string) *http.Request {
			return fromTheBank(http.MethodPost, personalPath, body, personal.header(t, body))
		}},
		"acquiring": {acquiringBody, func(t *testing.T, body string) *http.Request {
			return fromTheBank(http.MethodPost, acquiringPath, body,
				map[string]string{"X-Sign": acquirer.Sign(t, []byte(body))})
		}},
		"business": {businessBody, func(t *testing.T, body string) *http.Request {
			return monobanktest.NewBusinessWebhookSigner(t, businessSigningSecret, businessAccessToken).
				Request(t, businessPath, "payment.incoming", []byte(body))
		}},
		"installment": {installmentBody, func(t *testing.T, body string) *http.Request {
			return fromTheBank(http.MethodPost, installmentPath, body,
				map[string]string{installment.HeaderSignature: installmentSign(body)})
		}},
	}
	for name, limit := range map[string]struct {
		maxBodyBytes int64
		size, want   int
	}{
		"default, at the limit":         {0, mebibyte, http.StatusOK},
		"default, above it":             {0, mebibyte + 1, http.StatusRequestEntityTooLarge},
		"default, above Laravel's":      {0, 3 * mebibyte, http.StatusRequestEntityTooLarge},
		"own of 4 MiB, above Laravel's": {4 * mebibyte, 3 * mebibyte, http.StatusOK},
		"own of 4 MiB, at the limit":    {4 * mebibyte, 4 * mebibyte, http.StatusOK},
		"own of 4 MiB, above it":        {4 * mebibyte, 4*mebibyte + 1, http.StatusRequestEntityTooLarge},
	} {
		for route, r := range routes {
			// Without a Content-Length the size shows only while reading.
			for _, announced := range []bool{true, false} {
				t.Run(route+", "+name, func(t *testing.T) {
					var ran runs
					fake := bank(t, acquirer)
					client := newApp(t, map[string]string{
						"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
						"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET":  webhookSecret,
						"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": acquiringSecret,
						"MONOBANK_INSTALLMENT_STORE_ID":          "test_store_with_confirm",
						"MONOBANK_INSTALLMENT_SECRET":            installmentSecret,
					}, func(cfg *laravelmonobank.Config) {
						cfg.ClientOptions = append(cfg.ClientOptions, fake.Option())
						cfg.PersonalWebhook.Keys = personal
						cfg.PersonalWebhook.MaxBodyBytes = limit.maxBodyBytes
						cfg.PersonalWebhook.OnEvent = func(context.Context, *webhook.Response) error { return ran.run() }
						cfg.AcquiringWebhook.MaxBodyBytes = limit.maxBodyBytes
						cfg.AcquiringWebhook.OnEvent = func(context.Context, *acquiring.InvoiceStatusResponse) error { return ran.run() }
						cfg.BusinessWebhook = businessOptions(t, &ran)
						cfg.BusinessWebhook.MaxBodyBytes = limit.maxBodyBytes
						cfg.InstallmentCallback.MaxBodyBytes = limit.maxBodyBytes
						cfg.InstallmentCallback.OnEvent = func(context.Context, *installment.OrderStateInfo) error { return ran.run() }
					})

					// Spaces after the value keep the JSON valid.
					req := r.request(t, r.body+strings.Repeat(" ", limit.size-len(r.body)))
					if !announced {
						req.ContentLength = -1
						req.Header.Del("Content-Length")
					}
					client.Do(req).AssertStatus(limit.want)
					want := int32(0)
					if limit.want == http.StatusOK {
						want = 1
					}
					if got := ran.count.Load(); got != want {
						t.Errorf("OnEvent ran %d times, want %d", got, want)
					}
				})
			}
		}
	}
}

// readRecorder tells whether anybody read the body.
type readRecorder struct {
	io.Reader
	read bool
}

func (r *readRecorder) Read(p []byte) (int, error) {
	r.read = true

	return r.Reader.Read(p)
}

func (*readRecorder) Close() error { return nil }

// Without Laravel's limit nothing of a body may be read before the path
// secret is checked.
func TestAWrongPathSecretIsRefusedBeforeTheBodyIsRead(t *testing.T) {
	a := newRawRoutes(t)
	for _, path := range []string{personalPath, acquiringPath} {
		for secret, want := range map[string]int{path: http.StatusUnauthorized, path[:len(path)-1] + "x": http.StatusNotFound} {
			body := &readRecorder{Reader: bytes.NewReader(make([]byte, 100))}
			req := fromTheBank(http.MethodPost, secret, "", map[string]string{
				// r = s = 1 in DER, a form of both APIs: another one is refused
				// before the body is read.
				"Content-Type": "application/json", "X-Sign": "MAYCAQECAQE=", "X-Key-Id": personalKeyID,
			})
			req.Body, req.ContentLength = body, 100
			a.client.Do(req).AssertStatus(want)
			// The right secret shows that the recorder sees a read.
			if right := secret == path; body.read != right {
				t.Errorf("status %d: the body was read: %v, want %v", want, body.read, right)
			}
		}
	}
}
