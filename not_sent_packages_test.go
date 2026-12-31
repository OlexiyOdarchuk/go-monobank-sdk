package monobank_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
)

// The packages pass the answer on, those with a client of their own too.
func TestNotSent_packages(t *testing.T) {
	ctx := t.Context()
	noConnection := func() *http.Client {
		return &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", IsNotFound: true}}
		}}}
	}
	lost := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer lost.Close()
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer refusing.Close()
	ended, cancel := context.WithCancel(ctx)
	cancel()

	calls := map[string]func(context.Context, string, *http.Client) error{
		"acquiring": func(ctx context.Context, base string, h *http.Client) error {
			return fails(acquiring.New("tok", monobank.WithBaseURL(base), monobank.WithHTTPClient(h), monobank.WithRetry(1, 0, 0)).
				CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: "a"}))
		},
		"openbanking": func(ctx context.Context, base string, h *http.Client) error {
			return openbanking.New(monobank.WithBaseURL(base), monobank.WithHTTPClient(h), monobank.WithRetry(2, time.Millisecond, time.Millisecond)).
				RevokeConsent(ctx, "a")
		},
		"jar by long id": func(ctx context.Context, base string, h *http.Client) error {
			c, err := jar.New(jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base), jar.WithHTTPClient(h), jar.WithRetry(2, time.Millisecond, time.Millisecond))
			require.NoError(t, err)

			return fails(c.ByLongID(ctx, "a"))
		},
		"jar by short id": func(ctx context.Context, base string, h *http.Client) error {
			c, err := jar.New(jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base), jar.WithHTTPClient(h), jar.WithRetry(2, time.Millisecond, time.Millisecond))
			require.NoError(t, err)

			return fails(c.ByShortID(ctx, "abcdefghij"))
		},
		"installment": func(ctx context.Context, base string, h *http.Client) error {
			c, err := installment.New("store", "secret", installment.WithBaseURL(base), installment.WithHTTPClient(h))
			require.NoError(t, err)

			return fails(c.ConfirmOrder(ctx, "a"))
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				why  string
				ctx  context.Context
				base string
				h    *http.Client
				want bool
			}{
				{"no connection", ctx, "http://127.0.0.1:1", noConnection(), true},
				{"context that ended", ended, lost.URL, &http.Client{}, true},
				{"lost answer", ctx, lost.URL, &http.Client{}, false},
				{"refusal", ctx, refusing.URL, &http.Client{}, false},
				{"transport that may not report", ctx, "http://127.0.0.1:1", &http.Client{
					Transport: roundTrip(noConnection().Transport.RoundTrip),
				}, false},
			} {
				err := call(tc.ctx, tc.base, tc.h)
				require.Error(t, err, tc.why)
				assert.Equal(t, tc.want, monobank.NotSent(err), "%s: %v", tc.why, err)
				// The jar lookups only read.
				open := !tc.want && tc.why != "refusal" && !strings.HasPrefix(name, "jar")
				assert.Equal(t, open, monobank.MayHaveBeenDone(err), "%s: %v", tc.why, err)
			}

			// No client of the caller's is asked once the context has ended.
			err := call(ended, "http://127.0.0.1:1", &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				t.Error("the transport was called")

				return nil, http.ErrAbortHandler
			})})
			require.ErrorIs(t, err, context.Canceled)
			assert.True(t, monobank.NotSent(err))
			assert.False(t, monobank.MayHaveBeenDone(err))

			// The context ends while the answer is awaited.
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			waiting := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				cancel()
				<-r.Context().Done()
			}))
			defer waiting.Close()
			err = call(ctx, waiting.URL, &http.Client{})
			require.ErrorIs(t, err, context.Canceled)
			assert.False(t, monobank.NotSent(err))
			assert.Equal(t, !strings.HasPrefix(name, "jar"), monobank.MayHaveBeenDone(err), "%v", err)
		})
	}
}
