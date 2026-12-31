package webhook

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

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
		WithTokens: func(t *testing.T, hooks inprogresstest.Hooks, tokens *inprogresstest.Tokens) inprogresstest.Handler {
			h, err := NewHandler(context.Background(), Options{
				Keys:       &fakeKeyProvider{key: &bank.ServerKey{ID: "1", PubKey: &otherPrivKey().PublicKey}},
				OnEvent:    func(ctx context.Context, _ *Response) error { return hooks.OnEvent(ctx) },
				OnError:    hooks.OnError,
				DedupToken: inprogresstest.TokenStore[ClaimState]{Tokens: tokens},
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
		SlowKey: func(t *testing.T, hooks inprogresstest.Hooks) (inprogresstest.Handler, *http.Request) {
			h, err := NewHandler(context.Background(), Options{
				Keys:    &rotatingKeys{},
				OnEvent: func(ctx context.Context, _ *Response) error { return hooks.OnEvent(ctx) },
				OnError: hooks.OnError,
			})
			require.NoError(t, err)

			return h, signedPOST(body, signWith(t, otherPrivKey(), body), "2")
		},
		// The new key's owner signs, so the old key does not do.
		HangingKey: func(t *testing.T, hooks inprogresstest.Hooks, given int) (inprogresstest.Handler, *http.Request) {
			h, err := NewHandler(context.Background(), Options{
				Keys:         &hangingKeys{given: given},
				OnEvent:      func(ctx context.Context, _ *Response) error { return hooks.OnEvent(ctx) },
				OnError:      hooks.OnError,
				DedupContext: hooks.Store,
			})
			require.NoError(t, err)

			return h, signedPOST(body, signWith(t, strangerKey(), body), "2")
		},
	}.Check(t)
}

// rotatingKeys gives key 1, and then, after 2 s, key 2.
type rotatingKeys struct{ calls int }

func (k *rotatingKeys) ServerKey(context.Context) (*bank.ServerKey, error) {
	k.calls++
	if k.calls > 1 {
		time.Sleep(2 * time.Second)
	}

	return &bank.ServerKey{ID: strconv.Itoa(k.calls), PubKey: &otherPrivKey().PublicKey}, nil
}

// hangingKeys gives key 1 the given number of times, and then hangs.
type hangingKeys struct{ calls, given int }

func (k *hangingKeys) ServerKey(ctx context.Context) (*bank.ServerKey, error) {
	k.calls++
	if err := inprogresstest.Hang(ctx, k.calls, k.given); err != nil {
		return nil, err
	}

	return &bank.ServerKey{ID: "1", PubKey: &otherPrivKey().PublicKey}, nil
}

// OnUnknownType cannot ask for another delivery, so it runs although the
// store did not answer; a claim that may have been taken is released.
func TestHandler_UnknownTypeWithAStoreThatHangs(t *testing.T) {
	const body = `{"type":"NewType","data":{"x":1}}`
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		runs, errs := 0, 0
		tokens := &inprogresstest.Tokens{Token: "t", Err: context.DeadlineExceeded}
		h, err := NewHandler(context.Background(), Options{
			Keys:    &fakeKeyProvider{key: &bank.ServerKey{ID: "1", PubKey: &otherPrivKey().PublicKey}},
			OnEvent: func(context.Context, *Response) error { return nil },
			OnUnknownType: func(ctx context.Context, _ []byte) {
				runs++
				require.NoError(t, ctx.Err())
				require.Equal(t, 2*time.Second, time.Since(start))
			},
			OnError: func(err error) {
				if errors.Is(err, context.DeadlineExceeded) {
					errs++
				}
			},
			DedupToken: inprogresstest.TokenStore[ClaimState]{Tokens: tokens},
		})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signedPOST(body, signWith(t, otherPrivKey(), body), "1"))
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, 1, runs)
		require.Equal(t, 1, errs)
		require.Equal(t, []string{"Claim() 2s", "Release(t) 2s"}, tokens.Calls())
	})
}
