package keyfetch_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

var errNoSlot = errors.New("no free slot")

// fullLimiter has no free slot and counts who asked for one.
type fullLimiter struct{ asked atomic.Int32 }

func (l *fullLimiter) Wait(context.Context) error {
	l.asked.Add(1)

	return errNoSlot
}

// bankWithKeys answers both key requests, the first try of each with 503.
func bankWithKeys(t *testing.T) (url string, tries *atomic.Int32) {
	t.Helper()
	personalKey, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	point := base64.StdEncoding.EncodeToString(personalKey.PubKey().SerializeUncompressed())
	merchantKey := map[string]string{"key": monobanktest.NewAcquiringWebhookSigner(t).PubKeyField()}
	tries = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tries.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}
		var out any
		switch r.URL.Path {
		case "/bank/sync":
			out = map[string]any{"serverPubKey": point, "serverKeyId": "k"}
		case "/api/merchant/pubkey":
			out = merchantKey
		default:
			out = []any{}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)

	return srv.URL, tries
}

type warmer interface {
	http.Handler
	Warm(ctx context.Context) error
}

// A key fetch of a handler neither waits for a slot of the client's limiter
// nor takes one, its retries included; the same call made directly does wait.
func TestHandlers_fetchTheKeyOutsideTheLimiter(t *testing.T) {
	sign := base64.StdEncoding.EncodeToString(make([]byte, 64))
	for name, build := range map[string]func(*testing.T, []monobank.Option) (warmer, func(context.Context) error){
		"webhook": func(t *testing.T, o []monobank.Option) (warmer, func(context.Context) error) {
			c := bank.New(o...)
			h, err := webhook.NewHandler(t.Context(), webhook.Options{
				Keys: c, OnEvent: func(context.Context, *webhook.Response) error { return nil },
			})
			require.NoError(t, err)

			return h, func(ctx context.Context) error { _, err := c.ServerKey(ctx); return err }
		},
		"acquiring": func(t *testing.T, o []monobank.Option) (warmer, func(context.Context) error) {
			c := acquiring.New("token", o...)
			h, err := acquiring.NewWebhookHandler(t.Context(), acquiring.WebhookHandlerOptions{
				Keys: c, OnEvent: func(context.Context, *acquiring.InvoiceStatusResponse) error { return nil },
			})
			require.NoError(t, err)

			return h, func(ctx context.Context) error { _, err := c.PubKey(ctx); return err }
		},
		"corporate": func(t *testing.T, o []monobank.Option) (warmer, func(context.Context) error) {
			c := bank.New(o...)
			h, err := corporate.NewBankRequestHandler(corporate.BankRequestOptions{
				Keys: c, OnRequest: func(context.Context, []byte) error { return nil },
			})
			require.NoError(t, err)

			return h, func(ctx context.Context) error { _, err := c.ServerKey(ctx); return err }
		},
	} {
		start := func(t *testing.T) (warmer, func(context.Context) error, *fullLimiter, *atomic.Int32) {
			url, tries := bankWithKeys(t)
			lim := &fullLimiter{}
			h, direct := build(t, []monobank.Option{
				monobank.WithBaseURL(url), monobank.WithInsecureBaseURL(true),
				monobank.WithRateLimiter(lim), monobank.WithRetry(2, 1, 1),
			})

			return h, direct, lim, tries
		}
		t.Run(name+"/Warm", func(t *testing.T) {
			h, direct, lim, tries := start(t)
			require.NoError(t, h.Warm(t.Context()))
			assert.Equal(t, int32(2), tries.Load(), "the first try and its retry")
			assert.Zero(t, lim.asked.Load())

			require.ErrorIs(t, direct(t.Context()), errNoSlot)
			assert.Equal(t, int32(1), lim.asked.Load())
			assert.Equal(t, int32(2), tries.Load())
		})
		t.Run(name+"/delivery", func(t *testing.T) {
			h, _, lim, tries := start(t)
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
			r.Header.Set("X-Sign", sign)
			r.Header.Set("X-Key-Id", "k")
			r.Header.Set("X-Time", "1")
			if name == "acquiring" {
				r.Header.Set("X-Sign", monobanktest.NewAcquiringWebhookSigner(t).Sign(t, []byte(`{}`)))
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			assert.Equal(t, http.StatusUnauthorized, rec.Code, "the key was there to check with")
			assert.Equal(t, int32(2), tries.Load())
			assert.Zero(t, lim.asked.Load())
		})
	}
}

type ratesFirst struct{ c *bank.Client }

// ServerKey makes another request with the context of the key fetch.
func (p ratesFirst) ServerKey(ctx context.Context) (*bank.ServerKey, error) {
	if _, err := p.c.Rates(ctx); err != nil {
		return nil, err
	}

	return p.c.ServerKey(ctx)
}

// Only the key request is outside the limiter, not whatever a provider of the
// application sends with the same context.
func TestHandler_otherRequestsOfTheProviderWait(t *testing.T) {
	url, _ := bankWithKeys(t)
	lim := &fullLimiter{}
	h, err := webhook.NewHandler(t.Context(), webhook.Options{
		Keys: ratesFirst{bank.New(monobank.WithBaseURL(url), monobank.WithInsecureBaseURL(true),
			monobank.WithRateLimiter(lim))},
		OnEvent: func(context.Context, *webhook.Response) error { return nil },
	})
	require.NoError(t, err)
	require.ErrorIs(t, h.Warm(t.Context()), errNoSlot)
	assert.Equal(t, int32(1), lim.asked.Load())
}
