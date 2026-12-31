package acquiring

import (
	"context"
	"net/http"
	"testing"
	"time"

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
		WithTokens: func(t *testing.T, hooks inprogresstest.Hooks, tokens *inprogresstest.Tokens) inprogresstest.Handler {
			h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
				Keys:       funcPubKeyProvider(func(context.Context) (*ServerKey, error) { return keyOf(signer), nil }),
				OnEvent:    func(ctx context.Context, _ *InvoiceStatusResponse) error { return hooks.OnEvent(ctx) },
				OnError:    hooks.OnError,
				DedupToken: inprogresstest.TokenStore[ClaimState]{Tokens: tokens},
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
		// The bank changes its key: the new one is asked for when the old one
		// does not fit.
		SlowKey: func(t *testing.T, hooks inprogresstest.Hooks) (inprogresstest.Handler, *http.Request) {
			calls := 0
			h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
				Keys: funcPubKeyProvider(func(context.Context) (*ServerKey, error) {
					calls++
					if calls == 1 {
						return keyOf(signer), nil
					}
					time.Sleep(2 * time.Second)

					return keyOf(stranger), nil
				}),
				OnEvent: func(ctx context.Context, _ *InvoiceStatusResponse) error { return hooks.OnEvent(ctx) },
				OnError: hooks.OnError,
			})
			require.NoError(t, err)

			return h, request(stranger.Sign(t, body))(t)
		},
		HangingKey: func(t *testing.T, hooks inprogresstest.Hooks, given int) (inprogresstest.Handler, *http.Request) {
			calls := 0
			h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
				Keys: funcPubKeyProvider(func(ctx context.Context) (*ServerKey, error) {
					calls++
					if err := inprogresstest.Hang(ctx, calls, given); err != nil {
						return nil, err
					}

					return keyOf(signer), nil
				}),
				OnEvent:      func(ctx context.Context, _ *InvoiceStatusResponse) error { return hooks.OnEvent(ctx) },
				OnError:      hooks.OnError,
				DedupContext: hooks.Store,
			})
			require.NoError(t, err)

			return h, request(stranger.Sign(t, body))(t)
		},
	}.Check(t)
}
