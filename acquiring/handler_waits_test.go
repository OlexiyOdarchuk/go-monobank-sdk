package acquiring

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress/inprogresstest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

func TestWebhookHandler_Waits(t *testing.T) {
	signer, stranger := monobanktest.NewAcquiringWebhookSigner(t), monobanktest.NewAcquiringWebhookSigner(t)
	body := []byte(`{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":980}`)
	request := func(sign string) func(*testing.T) *http.Request {
		return func(t *testing.T) *http.Request {
			r := signer.Request(t, http.MethodPost, "/", body)
			r.Header.Set("X-Sign", sign)

			return r
		}
	}
	inprogresstest.Receiver{
		Package: "acquiring",
		New: func(t *testing.T, hooks inprogresstest.Hooks) inprogresstest.Handler {
			h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
				Keys:         funcPubKeyProvider(func(context.Context) (*ServerKey, error) { return keyOf(signer), nil }),
				OnEvent:      func(ctx context.Context, _ *InvoiceStatusResponse) error { return hooks.OnEvent(ctx) },
				OnError:      hooks.OnError,
				DedupContext: hooks.Store,
			})
			require.NoError(t, err)

			return h
		},
		Signed: request(signer.Sign(t, body)),
		Forged: map[string]func(*testing.T) *http.Request{
			"missing": request(""),
			"wrong":   request(signer.Sign(t, []byte("another body"))),
			"foreign": request(stranger.Sign(t, body)),
		},
	}.Check(t)
}
