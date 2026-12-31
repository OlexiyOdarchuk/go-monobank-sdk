package monobank

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bodyResponder answers every request with status and the bytes of
// body, without a network: the body can be larger than a test should
// push through a socket.
func bodyResponder(status int, body func() io.Reader) HTTPDoer {
	return doerFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    status,
			Header:        http.Header{},
			Body:          io.NopCloser(body()),
			ContentLength: -1,
			Request:       r,
		}, nil
	})
}

// zeros is n zero bytes without allocating them up front.
func zeros(n int64) io.Reader { return io.LimitReader(zeroReader{}, n) }

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)

	return len(p), nil
}

func getReq(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, err)

	return req
}

// K4: a proxy page in front of the API can be any size; APIError keeps
// only the start of it, and the status still maps to its sentinel.
func TestClient_Do_errorBodyIsCapped(t *testing.T) {
	c := New(WithHTTPDoer(bodyResponder(http.StatusUnauthorized, func() io.Reader {
		return io.MultiReader(strings.NewReader(`<html>captive portal`), zeros(1<<20))
	})))

	err := c.Do(getReq(t), nil)

	require.ErrorIs(t, err, ErrUnauthorized)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Len(t, apiErr.Body, maxErrorBodySize)
	assert.True(t, bytes.HasPrefix(apiErr.Body, []byte("<html>captive portal")))
}

// K4: an error body under the cap is kept whole and still parsed.
func TestClient_Do_errorBodyUnderCapKept(t *testing.T) {
	body := `{"errorDescription":"Unknown account"}`
	c := New(WithHTTPDoer(bodyResponder(http.StatusBadRequest, func() io.Reader {
		return strings.NewReader(body)
	})))

	var apiErr *APIError
	require.ErrorAs(t, c.Do(getReq(t), nil), &apiErr)
	assert.Equal(t, body, string(apiErr.Body))
	assert.Equal(t, "Unknown account", apiErr.ErrorDescription)
}

// K4: without WithMaxResponseSize a raw body over the default limit is
// an error, not 64 MiB-plus in memory.
func TestClient_Do_rawBodyOverDefaultLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("reads one long body")
	}
	c := New(WithHTTPDoer(bodyResponder(http.StatusOK, func() io.Reader {
		return zeros(defaultMaxResponseSize + 1)
	})))

	var out []byte
	err := c.Do(getReq(t), &out)

	require.ErrorIs(t, err, ErrResponseTooLarge)
	assert.Nil(t, out)
}

// K4: a body of exactly the limit is accepted in every mode.
func TestClient_Do_bodyAtLimitAccepted(t *testing.T) {
	const payload = `{"message":"ok"}`
	limit := int64(len(payload))
	c := New(WithMaxResponseSize(limit), WithHTTPDoer(bodyResponder(http.StatusOK, func() io.Reader {
		return strings.NewReader(payload)
	})))

	var raw []byte
	require.NoError(t, c.Do(getReq(t), &raw))
	assert.Equal(t, payload, string(raw))

	var buf bytes.Buffer
	require.NoError(t, c.Do(getReq(t), &buf))
	assert.Equal(t, payload, buf.String())

	var out testPayload
	require.NoError(t, c.Do(getReq(t), &out))
	assert.Equal(t, "ok", out.Message)

	require.NoError(t, c.Do(getReq(t), nil))
}

// K4: WithMaxResponseSize applies to the JSON, raw and io.Writer modes.
func TestClient_Do_bodyOverLimitPerMode(t *testing.T) {
	const payload = `{"message":"` + "0123456789" + `"}`
	c := New(WithMaxResponseSize(int64(len(payload))-1), WithHTTPDoer(bodyResponder(http.StatusOK, func() io.Reader {
		return strings.NewReader(payload)
	})))

	var out testPayload
	require.ErrorIs(t, c.Do(getReq(t), &out), ErrResponseTooLarge, "JSON")

	var raw []byte
	require.ErrorIs(t, c.Do(getReq(t), &raw), ErrResponseTooLarge, "raw")

	var buf bytes.Buffer
	require.ErrorIs(t, c.Do(getReq(t), &buf), ErrResponseTooLarge, "io.Writer")

	// Nothing is decoded with v == nil, so the rest is dropped unread.
	require.NoError(t, c.Do(getReq(t), nil), "nil")
}

// K4: an oversized answer is not a transient failure and is not retried.
func TestClient_Do_tooLargeNotRetried(t *testing.T) {
	calls := 0
	c := New(
		WithMaxResponseSize(4),
		WithRetry(3, 1, 1),
		WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			calls++

			return &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{}, ContentLength: -1,
				Body: io.NopCloser(strings.NewReader(`{"message":"ok"}`)), Request: r,
			}, nil
		})),
	)

	var out testPayload
	require.ErrorIs(t, c.Do(getReq(t), &out), ErrResponseTooLarge)
	assert.Equal(t, 1, calls)
}

func TestWithMaxResponseSize_nonPositiveKeepsDefault(t *testing.T) {
	for _, n := range []int64{0, -1} {
		c := New(WithMaxResponseSize(n))
		assert.Equal(t, int64(defaultMaxResponseSize), c.maxResponseSize(), "n=%d", n)
	}
	assert.Equal(t, int64(10), new(New(WithMaxResponseSize(10))).maxResponseSize())
}

// K9: an expected status with an empty body, where a JSON value is
// expected, is an error; Content-Length: 0 and an empty chunked body
// give the same one.
func TestClient_Do_emptyBodyWhereJSONExpected(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"content-length 0": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusOK)
		},
		"chunked": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
		},
		"201 content-length 0": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusCreated)
		},
		"whitespace only": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("\n"))
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))

			var out testPayload
			err := c.Do(getReq(t), &out, http.StatusOK, http.StatusCreated)
			require.ErrorIs(t, err, ErrEmptyResponse)
			assert.False(t, errors.Is(err, io.EOF))
		})
	}
}

// K9: endpoints that document no body pass v == nil, 204 has no body by
// definition, and raw and io.Writer modes take the body as it is: an
// empty one is fine there.
func TestClient_Do_emptyBodyAcceptedWithoutJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/204" {
			w.WriteHeader(http.StatusNoContent)

			return
		}
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))

	require.NoError(t, c.Do(getReq(t), nil))

	raw := []byte("stale")
	require.NoError(t, c.Do(getReq(t), &raw))
	assert.Empty(t, raw)

	var buf bytes.Buffer
	require.NoError(t, c.Do(getReq(t), &buf))
	assert.Zero(t, buf.Len())

	req, err := http.NewRequest(http.MethodDelete, "/204", http.NoBody)
	require.NoError(t, err)
	var out testPayload
	require.NoError(t, c.Do(req, &out, http.StatusNoContent))

	head, err := http.NewRequest(http.MethodHead, "/x", http.NoBody)
	require.NoError(t, err)
	require.NoError(t, c.Do(head, &out))
}
