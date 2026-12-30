package noretry

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type otherKey struct{}

func TestIs(t *testing.T) {
	ctx := context.Background()
	assert.False(t, Is(ctx), "unmarked context")

	marked := With(ctx)
	assert.True(t, Is(marked))
	assert.False(t, Is(ctx), "With must not change its argument")

	// A context derived from a marked one, as a caller's middleware or
	// a timeout would make, keeps the mark.
	derived := context.WithValue(marked, otherKey{}, "x")
	assert.True(t, Is(derived))
}

func newRequest(t *testing.T, method, header, body string) *http.Request {
	t.Helper()
	var rd io.Reader = http.NoBody
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, "http://example.test/x", rd)
	require.NoError(t, err)
	req.Method = method // NewRequest turns "" into GET
	if header != "" {
		req.Header.Set(header, "k1")
	}

	return req
}

// A body-less GET, HEAD, OPTIONS, DELETE, POST or PATCH gets a body that
// is empty, is not http.NoBody and cannot be reopened, whatever its headers: a
// RoundTripper of the caller's may add an Idempotency-Key later. A
// request with a body keeps it and loses GetBody. Other body-less
// methods are left as they are.
func TestDisableReplay(t *testing.T) {
	cases := []struct {
		name       string
		method     string
		header     string
		body       string
		wantSealed bool // Body replaced by an empty one
		wantKept   bool // the given body is still readable
	}{
		{name: "GET", method: http.MethodGet, wantSealed: true},
		{name: "empty method, which is GET", method: "", wantSealed: true},
		{name: "HEAD", method: http.MethodHead, wantSealed: true},
		{name: "OPTIONS", method: http.MethodOptions, wantSealed: true},
		{name: "DELETE", method: http.MethodDelete, wantSealed: true},
		{name: "GET with Idempotency-Key", method: http.MethodGet, header: "Idempotency-Key", wantSealed: true},
		{name: "DELETE with Idempotency-Key", method: http.MethodDelete, header: "Idempotency-Key", wantSealed: true},
		{name: "POST", method: http.MethodPost, wantSealed: true},
		{name: "PATCH", method: http.MethodPatch, wantSealed: true},
		{name: "POST with Idempotency-Key", method: http.MethodPost, header: "Idempotency-Key", wantSealed: true},
		// Not sealed: the SDK sends no body-less PUT, and TRACE must
		// not carry a body.
		{name: "PUT", method: http.MethodPut},
		{name: "TRACE", method: http.MethodTrace},
		// A body stays; only GetBody goes, which is what makes the
		// transport refuse to repeat the request.
		{name: "POST with Idempotency-Key and a body", method: http.MethodPost, header: "Idempotency-Key",
			body: `{"a":1}`, wantKept: true},
		{name: "GET with a body", method: http.MethodGet, body: `{"a":1}`, wantKept: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest(t, tc.method, tc.header, tc.body)

			DisableReplay(req)

			assert.Nil(t, req.GetBody, "a request must not be reopenable after DisableReplay")
			switch {
			case tc.wantSealed:
				require.NotNil(t, req.Body)
				assert.NotEqual(t, http.NoBody, req.Body, "the transport must not see NoBody")
				got, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				assert.Empty(t, got)
				require.NoError(t, req.Body.Close())
			case tc.wantKept:
				got, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				assert.Equal(t, tc.body, string(got))
			default:
				assert.Equal(t, http.NoBody, req.Body, "a method that is not sealed is left alone")
			}
		})
	}
}

// A body that cannot be reopened already stops the transport, so
// DisableReplay leaves it as it is.
func TestDisableReplay_bodyWithoutGetBody(t *testing.T) {
	req := newRequest(t, http.MethodPost, "Idempotency-Key", "")
	body := io.NopCloser(strings.NewReader("x"))
	req.Body, req.GetBody = body, nil

	DisableReplay(req)

	assert.Equal(t, body, req.Body)
	assert.Nil(t, req.GetBody)
}

// A second call changes nothing, so a request that passes through
// Client.Do's attempt more than once is not damaged.
func TestDisableReplay_twice(t *testing.T) {
	req := newRequest(t, http.MethodGet, "", "")
	DisableReplay(req)
	first := req.Body

	DisableReplay(req)

	assert.Equal(t, first, req.Body)
	assert.Nil(t, req.GetBody)
}

func TestNilContext(t *testing.T) {
	var none context.Context
	assert.Nil(t, With(none))
	assert.False(t, Is(none))
}
