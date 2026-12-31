package acquiring

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

func TestWebhookHandler_Undocumented(t *testing.T) {
	signer, stranger := monobanktest.NewAcquiringWebhookSigner(t), monobanktest.NewAcquiringWebhookSigner(t)
	request := func(body, sign string) *http.Request {
		r := signer.Request(t, http.MethodPost, "/", []byte(body))
		r.Header.Set("X-Sign", sign)
		if sign == "" {
			r.Header.Del("X-Sign")
		}

		return r
	}
	signed := func(body string) *http.Request { return request(body, signer.Sign(t, []byte(body))) }
	forgeries := map[string]func(string) *http.Request{
		"missing":         func(body string) *http.Request { return request(body, "") },
		"not a signature": func(body string) *http.Request { return request(body, "%%%") },
		"of another body": func(body string) *http.Request { return request(body, signer.Sign(t, []byte(body+" "))) },
		"foreign":         func(body string) *http.Request { return request(body, stranger.Sign(t, []byte(body))) },
	}
	handler := func(onUnparsed func(context.Context, *UnparsedWebhook) error) func() http.Handler {
		return func() http.Handler {
			h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
				Keys: funcPubKeyProvider(func(context.Context) (*ServerKey, error) { return keyOf(signer), nil }),
				OnEvent: func(_ context.Context, inv *InvoiceStatusResponse) error {
					inv.Status = "changed by the application"

					return nil
				},
				OnUnparsed: onUnparsed,
			})
			require.NoError(t, err)

			return h
		}
	}
	const (
		at      = "webhook:acquiring "
		broken  = `{"invoiceId":"SECRET","status":"success","amount":"SECRET","ccy":980}`
		partial = `{"status":"newStatus","amount":4200,"ccy":980}`
	)
	undoctest.Receiver(t, handler(nil), signed, map[string]undoctest.Delivery{
		"new status": undoctest.Signed(`{"invoiceId":"SECRET","status":"newStatus","amount":4200,"ccy":980}`, 200, at+`unknown-value "status" decoded-as-unknown 200`),
		"new field": undoctest.Signed(`{"invoiceId":"SECRET","status":"success","amount":4200,"ccy":980,"SECRET":[{"id":1}]}`, 200,
			at+`new-field "?" decoded-as-unknown 200`),
		"both": undoctest.Signed(`{"invoiceId":"SECRET","status":"newStatus","amount":4200,"ccy":980,"SECRET":1}`, 200,
			at+`unknown-value "status" decoded-as-unknown 200`, at+`new-field "?" decoded-as-unknown 200`),
		"broken":        undoctest.Signed(broken, 400, at+`unparsed "amount" answered-400 400`),
		"no id":         undoctest.Signed(partial, 400),
		"known":         undoctest.Signed(`{"invoiceId":"SECRET","status":"success","amount":4200,"ccy":980}`, 200),
		"blank ccy":     undoctest.Signed(`{"invoiceId":"SECRET","status":"success","amount":4200,"ccy":" "}`, 400),
		"negative ccy":  undoctest.Signed(`{"invoiceId":"SECRET","status":"success","amount":4200,"ccy":-5}`, 400, at+`unparsed "ccy" answered-400 400`),
		"no refund ccy": undoctest.Signed(`{"invoiceId":"SECRET","status":"success","amount":4200,"ccy":980,"cancelList":[{"status":"success","ccy":""}]}`, 200),
	}, forgeries)
	undoctest.Receiver(t, handler(func(_ context.Context, u *UnparsedWebhook) error { clear(u.Body); return nil }), signed,
		map[string]undoctest.Delivery{
			"OnUnparsed": undoctest.Signed(broken, 200, at+`unparsed "amount" answered-200-to-OnUnparsed 200`),
			"no id":      undoctest.Signed(partial, 200),
		}, forgeries)
	undoctest.Receiver(t, handler(func(context.Context, *UnparsedWebhook) error { return assert.AnError }), signed,
		map[string]undoctest.Delivery{"it fails": undoctest.Signed(broken, 500, at+`unparsed "amount" answered-500 500`)}, forgeries)
}

type wrappedKeys struct{ *Client }

func TestWebhookHandler_ReportsVia(t *testing.T) {
	own := New("token")
	custom := New("token", monobank.WithHTTPClient(&http.Client{}))
	moved := New("token", monobank.WithBaseURL("https://example.com"))
	for name, tt := range map[string]struct {
		keys PubKeyProvider
		want undoc.Via
	}{
		"own client":  {own, undoc.Via{KeysFromBank: true}},
		"HTTP client": {custom, undoc.Via{Options: undoc.OptHTTPClient, KeysFromBank: true}},
		"base URL":    {moved, undoc.Via{Options: undoc.OptBaseURL, KeysFromBank: true}},
		"same URL":    {New("token", monobank.WithBaseURL(BaseURL)), undoc.Via{Options: undoc.OptBaseURL, KeysFromBank: true}},
		"wrapped":     {wrappedKeys{own}, undoc.Via{}},
		"application": {funcPubKeyProvider(nil), undoc.Via{}},
	} {
		h := &WebhookHandler{opts: WebhookHandlerOptions{Keys: tt.keys}}
		d := h.delivered(httptest.NewRequest(http.MethodPost, "/", http.NoBody), nil)
		assert.Equal(t, tt.want, d.Via, name)
	}
}
