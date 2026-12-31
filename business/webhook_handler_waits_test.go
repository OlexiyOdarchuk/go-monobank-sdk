package business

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
	body := []byte(whStatusBody("pay", "DONE"))
	by := func(secret, token string, change func(http.Header)) func(*testing.T) *http.Request {
		return func(t *testing.T) *http.Request {
			r := monobanktest.NewBusinessWebhookSigner(t, secret, token).Request(t, "/webhook", "payment.incoming", body)
			change(r.Header)

			return r
		}
	}
	same := func(http.Header) {}
	inprogresstest.Receiver{
		Package: "business",
		New: func(t *testing.T, hooks inprogresstest.Hooks) inprogresstest.Handler {
			h, err := NewWebhookHandler(WebhookHandlerOptions{
				SigningSecrets: []string{whhSecret},
				Tokens:         func(context.Context) ([]string, error) { return []string{whhToken}, nil },
				OnEvent:        func(ctx context.Context, _ *WebhookEvent) error { return hooks.OnEvent(ctx) },
				OnUnparsed:     func(context.Context, *UnparsedWebhook) error { return nil },
				OnError:        hooks.OnError,
				DedupContext:   hooks.Store,
			})
			require.NoError(t, err)

			return h
		},
		WithTokens: func(t *testing.T, hooks inprogresstest.Hooks, tokens *inprogresstest.Tokens) inprogresstest.Handler {
			h, err := NewWebhookHandler(WebhookHandlerOptions{
				SigningSecrets: []string{whhSecret},
				Tokens:         func(context.Context) ([]string, error) { return []string{whhToken}, nil },
				OnEvent:        func(ctx context.Context, _ *WebhookEvent) error { return hooks.OnEvent(ctx) },
				OnUnparsed:     func(context.Context, *UnparsedWebhook) error { return nil },
				OnError:        hooks.OnError,
				DedupToken:     inprogresstest.TokenStore[ClaimState]{Tokens: tokens},
			})
			require.NoError(t, err)

			return h
		},
		Signed: by(whhSecret, whhToken, same),
		Forged: map[string]func(*testing.T) *http.Request{
			"missing token":     by(whhSecret, whhToken, func(h http.Header) { h.Del("Authorization") }),
			"foreign token":     by(whhSecret, "another", same),
			"missing signature": by(whhSecret, whhToken, func(h http.Header) { h.Del(headerWebhookSignature) }),
			"foreign signature": by("another", whhToken, same),
			// The signature covers the event's id, too.
			"wrong signature": by(whhSecret, whhToken, func(h http.Header) { h.Set("X-Bank-Event-Id", whEventID) }),
		},
		SlowKey: func(t *testing.T, hooks inprogresstest.Hooks) (inprogresstest.Handler, *http.Request) {
			calls := 0
			h, err := NewWebhookHandler(WebhookHandlerOptions{
				SigningSecrets: []string{whhSecret},
				Tokens: func(context.Context) ([]string, error) {
					calls++
					if calls > 1 {
						time.Sleep(2 * time.Second)
					}

					return []string{whhToken}, nil
				},
				OnEvent:    func(ctx context.Context, _ *WebhookEvent) error { return hooks.OnEvent(ctx) },
				OnUnparsed: func(context.Context, *UnparsedWebhook) error { return nil },
				OnError:    hooks.OnError,
			})
			require.NoError(t, err)

			return h, by(whhSecret, whhToken, same)(t)
		},
	}.Check(t)

	require.NoError(t, new(WebhookHandler).WaitForHandlers(context.Background()))
}
