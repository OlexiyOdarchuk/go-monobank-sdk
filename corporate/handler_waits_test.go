package corporate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress/inprogresstest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func TestBankRequestHandler_Waits(t *testing.T) {
	signer, stranger := newBankSigner(t, "1"), newBankSigner(t, "1")
	const body = `{"type":"StatementItem","data":{"account":"a","statementItem":{"id":"tx","time":1789043696,"amount":1}}}`
	request := func(sign string) func(*testing.T) *http.Request {
		return func(*testing.T) *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			r.Header.Set("X-Key-Id", "1")
			r.Header.Set("X-Sign", sign)

			return r
		}
	}
	inprogresstest.Receiver{
		Package: "corporate",
		New: func(t *testing.T, hooks inprogresstest.Hooks) inprogresstest.Handler {
			h, err := NewBankRequestHandler(BankRequestOptions{
				Keys:         &fakeKeys{keys: []*bank.ServerKey{signer.key}},
				OnRequest:    func(ctx context.Context, _ []byte) error { return hooks.OnEvent(ctx) },
				OnError:      hooks.OnError,
				DedupContext: hooks.Store,
			})
			require.NoError(t, err)

			return h
		},
		WithTokens: func(t *testing.T, hooks inprogresstest.Hooks, tokens *inprogresstest.Tokens) inprogresstest.Handler {
			h, err := NewBankRequestHandler(BankRequestOptions{
				Keys:       &fakeKeys{keys: []*bank.ServerKey{signer.key}},
				OnRequest:  func(ctx context.Context, _ []byte) error { return hooks.OnEvent(ctx) },
				OnError:    hooks.OnError,
				DedupToken: inprogresstest.TokenStore[webhook.ClaimState]{Tokens: tokens},
			})
			require.NoError(t, err)

			return h
		},
		Signed: request(signer.sign([]byte(body))),
		Forged: map[string]func(*testing.T) *http.Request{
			"missing": request(""),
			"wrong":   request(signer.sign([]byte("another body"))),
			"foreign": request(stranger.sign([]byte(body))),
		},
		SlowKey: func(t *testing.T, hooks inprogresstest.Hooks) (inprogresstest.Handler, *http.Request) {
			next := newBankSigner(t, "2")
			h, err := NewBankRequestHandler(BankRequestOptions{
				Keys:      &slowKeys{fakeKeys{keys: []*bank.ServerKey{signer.key, next.key}}},
				OnRequest: func(ctx context.Context, _ []byte) error { return hooks.OnEvent(ctx) },
				OnError:   hooks.OnError,
			})
			require.NoError(t, err)
			r := request(next.sign([]byte(body)))(t)
			r.Header.Set("X-Key-Id", "2")

			return h, r
		},
		HangingKey: func(t *testing.T, hooks inprogresstest.Hooks, given int) (inprogresstest.Handler, *http.Request) {
			h, err := NewBankRequestHandler(BankRequestOptions{
				Keys:         &hangingKeys{fakeKeys{keys: []*bank.ServerKey{signer.key}}, given},
				OnRequest:    func(ctx context.Context, _ []byte) error { return hooks.OnEvent(ctx) },
				OnError:      hooks.OnError,
				DedupContext: hooks.Store,
			})
			require.NoError(t, err)
			r := request(stranger.sign([]byte(body)))(t)
			r.Header.Set("X-Key-Id", "2")

			return h, r
		},
	}.Check(t)
}

// hangingKeys gives the key the given number of times, and then hangs.
type hangingKeys struct {
	fakeKeys

	given int
}

func (k *hangingKeys) ServerKey(ctx context.Context) (*bank.ServerKey, error) {
	key, err := k.fakeKeys.ServerKey(ctx)
	if herr := inprogresstest.Hang(ctx, k.count(), k.given); herr != nil {
		return nil, herr
	}

	return key, err
}

// slowKeys gives every key but the first after 2 s.
type slowKeys struct{ fakeKeys }

func (k *slowKeys) ServerKey(ctx context.Context) (*bank.ServerKey, error) {
	key, err := k.fakeKeys.ServerKey(ctx)
	if k.count() > 1 {
		time.Sleep(2 * time.Second)
	}

	return key, err
}
