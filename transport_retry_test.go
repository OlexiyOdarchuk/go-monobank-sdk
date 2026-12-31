package monobank

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/h2test"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
)

// A write is repeated only by the client's own retries, and here it has one
// attempt. Reads keep net/http's behavior.
func TestClient_Do_transportFollowsRetryRules(t *testing.T) {
	const body = `{"a":1}`
	cases := []struct {
		name     string
		method   string
		header   string
		body     string
		marked   bool
		read     bool
		opts     []Option
		repeated bool
	}{
		{name: "POST", method: http.MethodPost, body: body},
		{name: "PATCH", method: http.MethodPatch, body: body},
		{name: "POST with WithRetry", method: http.MethodPost, body: body,
			opts: []Option{WithRetry(3, time.Millisecond, time.Millisecond)}},
		{name: "POST without a body", method: http.MethodPost},
		{name: "PATCH without a body", method: http.MethodPatch},
		{name: "marked POST", method: http.MethodPost, body: body, marked: true},
		{name: "marked POST without a body", method: http.MethodPost, marked: true},
		{name: "marked PATCH without a body", method: http.MethodPatch, marked: true},
		{name: "marked POST with Idempotency-Key and no body", method: http.MethodPost,
			header: "Idempotency-Key", marked: true},
		{name: "marked POST with WithUnsafeRetries and no body", method: http.MethodPost, marked: true,
			opts: []Option{WithUnsafeRetries(true)}},
		{name: "POST with Idempotency-Key and no body", method: http.MethodPost, header: "Idempotency-Key"},
		{name: "POST with WithUnsafeRetries and no body", method: http.MethodPost, opts: []Option{WithUnsafeRetries(true)}},
		{name: "POST with Idempotency-Key", method: http.MethodPost, header: "Idempotency-Key", body: body},
		{name: "PATCH with Idempotency-Key", method: http.MethodPatch, header: "Idempotency-Key", body: body},
		{name: "POST with X-Idempotency-Key", method: http.MethodPost, header: "X-Idempotency-Key", body: body},
		{name: "POST with WithUnsafeRetries", method: http.MethodPost, body: body, opts: []Option{WithUnsafeRetries(true)}},
		{name: "POST with a key set by a request hook", method: http.MethodPost, body: body,
			opts: []Option{WithRequestHook(func(r *http.Request) {
				r.Header.Set("Idempotency-Key", "k1")
			})}},
		{name: "DELETE", method: http.MethodDelete},
		{name: "DELETE with a body", method: http.MethodDelete, body: body},
		{name: "DELETE with Idempotency-Key", method: http.MethodDelete, header: "Idempotency-Key"},
		{name: "marked DELETE", method: http.MethodDelete, marked: true},
		{name: "PUT", method: http.MethodPut, body: body},
		{name: "PUT without a body", method: http.MethodPut},
		{name: "PUT with Idempotency-Key", method: http.MethodPut, header: "Idempotency-Key", body: body},
		{name: "marked GET", method: http.MethodGet, marked: true},
		{name: "GET", method: http.MethodGet, repeated: true},
		{name: "read-only POST", method: http.MethodPost, body: body, read: true, repeated: true},
	}
	for faultName, fault := range h2test.Faults {
		faultRepeated := fault != h2test.ResetProtocolError || transportRepeatsProtocolError
		for _, tc := range cases {
			t.Run(faultName+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				srv := h2test.New(t, fault)
				// One attempt of the client, so that a repeat is the transport's.
				c := New(append([]Option{WithBaseURL(srv.URL), WithHTTPClient(srv.Client(t)), WithRetry(1, 0, 0)}, tc.opts...)...)
				var rd io.Reader = http.NoBody
				if tc.body != "" {
					rd = strings.NewReader(tc.body)
				}
				ctx := context.Background()
				if tc.marked {
					ctx = noretry.With(ctx)
				}
				req, err := http.NewRequestWithContext(ctx, tc.method, "/x", rd)
				require.NoError(t, err)
				if tc.header != "" {
					req.Header.Set(tc.header, "k1")
				}
				if tc.read {
					readpost.Mark(req)
				}

				err = c.Do(req, nil)

				if tc.repeated && faultRepeated {
					require.NoError(t, err)
					assert.Equal(t, []string{tc.body, tc.body}, srv.Bodies())

					return
				}
				require.Error(t, err)
				assert.Equal(t, []string{tc.body}, srv.Bodies())
			})
		}
	}
}

// A body the client had to buffer itself follows the rule too: Do sets
// GetBody on such a request.
func TestClient_Do_transportFollowsRetryRules_bufferedBody(t *testing.T) {
	srv := h2test.New(t, h2test.ResetProtocolError)
	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client(t)))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/x",
		io.NopCloser(strings.NewReader(`{"a":1}`)))
	require.NoError(t, err)

	require.Error(t, c.Do(req, nil))
	assert.Equal(t, []string{`{"a":1}`}, srv.Bodies())
}

// http.NewRequest sets GetBody for an empty strings.Reader, though the
// request has no body. The rule holds for such a request too.
func TestClient_Do_transportFollowsRetryRules_emptyReader(t *testing.T) {
	srv := h2test.New(t, h2test.ResetProtocolError)
	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client(t)))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/x", strings.NewReader(""))
	require.NoError(t, err)
	require.NotNil(t, req.GetBody)

	require.Error(t, c.Do(req, nil))
	assert.Equal(t, []string{""}, srv.Bodies())
}
