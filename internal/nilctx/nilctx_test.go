package nilctx_test

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

func TestErr(t *testing.T) {
	_, want := http.NewRequestWithContext(nil, http.MethodGet, "/", http.NoBody) //nolint:staticcheck // the error is what the test needs
	require.Error(t, want)
	assert.EqualError(t, nilctx.Err(nil), "create request: "+want.Error()) //nolint:staticcheck // as above
	require.NoError(t, nilctx.Err(t.Context()))
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Equal(t, context.Canceled, nilctx.Err(ended))
}

// bankClient is the program's client; the relay must not get to its webhook.
type bankClient struct{ t *testing.T }

func (c bankClient) ClientInfo(ctx context.Context) (*bank.ClientInfo, error) {
	return nil, nilctx.Err(ctx)
}

func (c bankClient) SetWebHook(context.Context, string) error {
	c.t.Error("the webhook was set")

	return nil
}

// What is not a method of a client answers a nil context with the same error.
// The methods of the clients are in TestEveryMethod_NilContext of package undoc.
func TestNilContext(t *testing.T) {
	api, err := relay.New(relay.Options{Accounts: []string{"a"}, API: &relay.APIOptions{IngressURL: "https://relay.example/hook"}})
	require.NoError(t, err)
	r, err := relay.New(relay.Options{AnyAccount: true, Targets: []relay.Target{{URL: "https://a.example/"}}})
	require.NoError(t, err)
	limiter, keyed := monobank.NewLimiter(time.Hour, 1), monobank.NewKeyedLimiter(time.Hour, 1, 0)
	delivery := &webhook.RelayDelivery{
		Header: http.Header{"X-Sign": {"s"}}, Arrived: time.Now(),
		Body: []byte(`{"type":"StatementItem","data":{"account":"a","statementItem":{"id":"i"}}}`),
	}
	var running inprogress.Counter
	defer running.Begin()()
	var keys keycache.Cache[int]
	for name, call := range map[string]func(ctx context.Context) error{
		"Limiter.Wait":         limiter.Wait,
		"KeyedLimiter.Wait":    keyed.Wait,
		"KeyedLimiter.WaitKey": func(ctx context.Context) error { return keyed.WaitKey(ctx, "k") },
		"Warm": func(ctx context.Context) error {
			return keys.Warm(ctx, func(context.Context) (*int, error) {
				t.Error("the key was asked for")

				return nil, io.EOF
			})
		},
		"WaitForHandlers": func(ctx context.Context) error { return running.Wait(ctx, "pkg") },
		"Relay.Forward":   func(ctx context.Context) error { return r.Forward(ctx, delivery) },
		"Relay.Shutdown":  r.Shutdown,
		"Relay.IssueKey": func(ctx context.Context) error {
			_, err := api.IssueKey(ctx, relay.KeyRequest{Name: "a"})

			return err
		},
		"Relay.UpdateKey": func(ctx context.Context) error {
			_, err := api.UpdateKey(ctx, "id", relay.KeyUpdate{})

			return err
		},
		"Relay.RevokeKey":     func(ctx context.Context) error { return api.RevokeKey(ctx, "id") },
		"Relay.AdoptExisting": func(ctx context.Context) error { return api.AdoptExisting(ctx, bankClient{t}) },
		"Relay.BankWebhookPointsHere": func(ctx context.Context) error {
			_, err := api.BankWebhookPointsHere(ctx, bankClient{t})

			return err
		},
	} {
		assert.NotPanics(t, func() { assert.ErrorContains(t, call(nil), "nil Context", name) }, name) //nolint:staticcheck // what the test is about
	}
	assert.False(t, r.Stopping())
	require.NoError(t, r.Shutdown(t.Context()))
	require.NoError(t, api.Shutdown(t.Context()))

	// The functions that only put something into a context leave a nil one for
	// the call to refuse.
	assert.Nil(t, monobank.WithLimiterKey(nil, "k"))           //nolint:staticcheck // as above
	assert.Nil(t, openbanking.ContextWithRequestID(nil, "id")) //nolint:staticcheck // as above
}
