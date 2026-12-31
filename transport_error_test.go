package monobank_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// apis are one call of each client of the SDK that has its own HTTP code.
var apis = map[string]func(t *testing.T, base string, h *http.Client) error{
	"monobank": func(t *testing.T, base string, h *http.Client) error {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/x", http.NoBody)
		require.NoError(t, err)

		return monobank.New(monobank.WithBaseURL(base), monobank.WithHTTPClient(h), monobank.WithRetry(2, 1, 1)).Do(req, nil)
	},
	"jar": func(t *testing.T, base string, h *http.Client) error {
		t.Helper()
		c, err := jar.New(jar.WithAPIBaseURL(base), jar.WithHTTPClient(h), jar.WithRetry(2, 1, 1))
		require.NoError(t, err)
		_, err = c.ByLongID(t.Context(), "id")

		return err
	},
	"jar, short id": func(t *testing.T, base string, h *http.Client) error {
		t.Helper()
		c, err := jar.New(jar.WithSendBaseURL(base), jar.WithHTTPClient(h), jar.WithRetry(2, 1, 1))
		require.NoError(t, err)
		_, err = c.ByShortID(t.Context(), "id")

		return err
	},
	"installment": func(t *testing.T, base string, h *http.Client) error {
		t.Helper()
		c, err := installment.New("store", "secret", installment.WithBaseURL(base), installment.WithHTTPClient(h), installment.WithRetry(2, 1, 1))
		require.NoError(t, err)
		_, err = c.OrderState(t.Context(), "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d")

		return err
	},
}

// A 3xx is an answer, whatever its Location.
func TestRedirect_locationThatCannotBeParsed(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.Header().Set("Location", "http://[::1?token=SECRET")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	for client, h := range map[string]*http.Client{
		"default":   nil,
		"plain":     {},
		"transport": {Transport: &http.Transport{}, Timeout: time.Minute},
		"wrapper":   {Transport: roundTrip(http.DefaultTransport.RoundTrip)},
	} {
		for name, call := range apis {
			t.Run(client+"/"+name, func(t *testing.T) {
				sent.Store(0)
				err := call(t, srv.URL, h)
				require.Error(t, err)
				assert.EqualValues(t, 1, sent.Load())
				assert.NotContains(t, err.Error(), "SECRET")
				var (
					root *monobank.APIError
					jars *jar.APIError
					inst *installment.APIError
				)
				status := 0
				switch {
				case errors.As(err, &root):
					status = root.StatusCode
				case errors.As(err, &jars):
					status = jars.StatusCode
				case errors.As(err, &inst):
					status = inst.StatusCode
				}
				assert.Equal(t, http.StatusFound, status, err.Error())
			})
		}
	}
}

// The text of a failure of the transport is about as long as that of an
// answer, and what it is can still be asked.
func TestTransportError_textIsCut(t *testing.T) {
	late := longTimeout(strings.Repeat("ї", 100_000))
	cert := &tls.CertificateVerificationError{Err: late}
	for name, call := range apis {
		for _, failure := range []error{late, cert} {
			t.Run(fmt.Sprintf("%s/%T", name, failure), func(t *testing.T) {
				err := call(t, "http://127.0.0.1:1", &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
					return nil, failure
				})})
				require.Error(t, err)
				assert.Contains(t, err.Error(), "ї…")
				for e := err; e != nil; e = errors.Unwrap(e) {
					assert.Less(t, len([]rune(e.Error())), 700, "%T", e)
				}
				require.ErrorIs(t, err, failure)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				if failure == error(late) {
					var timeout interface{ Timeout() bool }
					require.ErrorAs(t, err, &timeout)
					assert.True(t, timeout.Timeout())

					return
				}
				var got *tls.CertificateVerificationError
				require.ErrorAs(t, err, &got)
				assert.Same(t, cert, got)
			})
		}
	}
}

// longTimeout is a time-out with a text of its own.
type longTimeout string

func (l longTimeout) Error() string { return string(l) }
func (longTimeout) Timeout() bool   { return true }
func (longTimeout) Unwrap() error   { return context.DeadlineExceeded }

func TestTransportError_logIsCut(t *testing.T) {
	var log bytes.Buffer
	c := monobank.New(monobank.WithBaseURL("http://127.0.0.1:1"), monobank.WithRetry(1, 0, 0),
		monobank.WithLogger(slog.New(slog.NewTextHandler(&log, nil))),
		monobank.WithRoundTripper(roundTrip(func(*http.Request) (*http.Response, error) {
			return nil, errors.New(strings.Repeat("x", 100_000))
		})))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/x", http.NoBody)
	require.NoError(t, err)
	require.Error(t, c.Do(req, nil))
	assert.Less(t, log.Len(), 1000)
}

// So is the error of a body that breaks off.
func TestTransportError_ofTheBodyIsCut(t *testing.T) {
	h := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, ContentLength: -1, Request: r,
			Body: io.NopCloser(io.MultiReader(strings.NewReader("{"), brokenReader(strings.Repeat("x", 100_000))))}, nil
	})}
	for name, call := range apis {
		if name == "monobank" { // a read without a result needs no body
			continue
		}
		t.Run(name, func(t *testing.T) {
			err := call(t, "http://127.0.0.1:1", h)
			require.Error(t, err)
			assert.Less(t, len(err.Error()), 1000)
		})
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/x", http.NoBody)
	require.NoError(t, err)
	var v struct{}
	err = monobank.New(monobank.WithBaseURL("http://127.0.0.1:1"), monobank.WithHTTPClient(h), monobank.WithRetry(1, 0, 0)).Do(req, &v)
	require.Error(t, err)
	assert.Less(t, len(err.Error()), 1000)
}

type brokenReader string

func (b brokenReader) Read([]byte) (int, error) { return 0, errors.New(string(b)) }
