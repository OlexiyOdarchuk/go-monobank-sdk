package webhook

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress/inprogresstest"
)

func TestHandler_Waits(t *testing.T) {
	const body = `{"type":"StatementItem","data":{"account":"a","statementItem":{"id":"tx","time":1789043696,"amount":1,"currencyCode":980}}}`
	inprogresstest.Receiver{
		Package: "webhook",
		New: func(t *testing.T, hooks inprogresstest.Hooks) inprogresstest.Handler {
			h, err := NewHandler(context.Background(), Options{
				Keys:         &fakeKeyProvider{key: &bank.ServerKey{ID: "1", PubKey: &otherPrivKey().PublicKey}},
				OnEvent:      func(ctx context.Context, _ *Response) error { return hooks.OnEvent(ctx) },
				OnError:      hooks.OnError,
				DedupContext: hooks.Store,
			})
			require.NoError(t, err)

			return h
		},
		Signed: func(t *testing.T) *http.Request { return signedPOST(body, signWith(t, otherPrivKey(), body), "1") },
		Forged: map[string]func(t *testing.T) *http.Request{
			"missing": func(t *testing.T) *http.Request { return signedPOST(body, "", "1") },
			"wrong":   func(t *testing.T) *http.Request { return signedPOST(body, signWith(t, otherPrivKey(), body+" "), "1") },
			"foreign": func(t *testing.T) *http.Request { return signedPOST(body, signWith(t, strangerKey(), body), "1") },
		},
	}.Check(t)
}
