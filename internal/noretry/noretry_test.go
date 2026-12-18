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
	if header != "" {
		req.Header.Set(header, "k1")
	}

	return req
}

// A body-less request that net/http would repeat gets a body that is
// empty, is not http.NoBody and cannot be reopened; every other request
// stays as it was, so only the requests that need it change.
func TestDisableReplay(t *testing.T) {
	cases := []struct {
		name         string
		method       string
		header       string
		body         string
		wantSealed   bool // Body replaced by an empty one
		wantGetBody  bool // GetBody still set
		wantBodyKept bool // a given body is still readable
	}{
		{name: "GET", method: http.MethodGet, wantSealed: true},
		{name: "HEAD", method: http.MethodHead, wantSealed: true},
		{name: "OPTIONS", method: http.MethodOptions, wantSealed: true},
		{name: "TRACE", method: http.MethodTrace, wantSealed: true},
		{name: "DELETE with Idempotency-Key", method: http.MethodDelete, header: "Idempotency-Key", wantSealed: true},
		{name: "POST with X-Idempotency-Key", method: http.MethodPost, header: "X-Idempotency-Key", wantSealed: true},
		// The transport does not repeat these, so they are not touched.
		{name: "DELETE", method: http.MethodDelete},
		{name: "POST", method: http.MethodPost},
		// A body stays; only GetBody goes, which is what makes the
		// transport refuse to repeat the request.
		{name: "POST with Idempotency-Key and a body", method: http.MethodPost, header: "Idempotency-Key",
			body: `{"a":1}`, wantBodyKept: true},
		{name: "GET with a body", method: http.MethodGet, body: `{"a":1}`, wantBodyKept: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest(t, tc.method, tc.header, tc.body)

			DisableReplay(req)

			assert.Nil(t, req.GetBody, "a request must not be reopenable after DisableReplay")
			if tc.wantSealed {
				require.NotNil(t, req.Body)
				assert.NotEqual(t, http.NoBody, req.Body, "the transport must not see NoBody")
				got, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				assert.Empty(t, got)
				require.NoError(t, req.Body.Close())
			} else if !tc.wantBodyKept {
				assert.Equal(t, http.NoBody, req.Body, "a request the transport never repeats is left alone")
			}
			if tc.wantBodyKept {
				got, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				assert.Equal(t, tc.body, string(got))
			}
		})
	}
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
