package installment

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress/inprogresstest"
)

func TestCallbackHandler_Waits(t *testing.T) {
	request := func(sign string) func(*testing.T) *http.Request {
		return func(*testing.T) *http.Request { return cbRequest(context.Background(), cbBody, sign) }
	}
	inprogresstest.Receiver{
		Package: "installment",
		New: func(t *testing.T, hooks inprogresstest.Hooks) inprogresstest.Handler {
			h, err := NewCallbackHandler(CallbackHandlerOptions{
				Client:       cbClient(t),
				OnEvent:      func(ctx context.Context, _ *OrderStateInfo) error { return hooks.OnEvent(ctx) },
				OnError:      hooks.OnError,
				DedupContext: hooks.Store,
			})
			require.NoError(t, err)

			return h
		},
		WithTokens: func(t *testing.T, hooks inprogresstest.Hooks, tokens *inprogresstest.Tokens) inprogresstest.Handler {
			h, err := NewCallbackHandler(CallbackHandlerOptions{
				Client:     cbClient(t),
				OnEvent:    func(ctx context.Context, _ *OrderStateInfo) error { return hooks.OnEvent(ctx) },
				OnError:    hooks.OnError,
				DedupToken: inprogresstest.TokenStore[ClaimState]{Tokens: tokens},
			})
			require.NoError(t, err)

			return h
		},
		Signed: request(cbSignature),
		Forged: map[string]func(*testing.T) *http.Request{
			"missing": request(""),
			"wrong":   request(signedWith(cbSecret, cbBody+" ")),
			"foreign": request(signedWith("another store", cbBody)),
		},
	}.Check(t)
}
