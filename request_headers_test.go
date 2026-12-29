package monobank

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInvalidRequestHeaderNotSent(t *testing.T) {
	for name, header := range map[string]http.Header{
		"user agent":   {"User-Agent": {"MARK\n"}},
		"second value": {"X-Test": {"ok", "MARK\x7f"}},
		"line break":   {"X-Test": {"MARK\r"}},
		"control":      {"X-Test": {"MARK\x00"}},
		"empty name":   {"": {"ok"}},
		"separator":    {"MARK:bad": {"ok"}},
		"space":        {"MARK bad": {"ok"}},
		"non ASCII":    {"MARKї": {"ok"}},
	} {
		t.Run(name, func(t *testing.T) {
			srv, got := userAgentServer(t)
			c := New(WithBaseURL(srv.URL))
			ctx, tr := notsent.Track(t.Context())
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/x", nil)
			require.NoError(t, err)
			req.Header = header
			err = c.Do(req, nil)
			require.Error(t, err)
			if name == "user agent" {
				require.ErrorIs(t, err, ErrInvalidUserAgent)
			}
			_, notSent := tr.NotSent(err)
			assert.True(t, notSent)
			assert.False(t, tr.Unsettled())
			assert.NotContains(t, err.Error(), "MARK")
			assert.Empty(t, *got)
		})
	}
}

func TestHookHeaderNotSent(t *testing.T) {
	srv, got := userAgentServer(t)
	var hookErr error
	c := New(WithBaseURL(srv.URL), WithResponseHook(func(resp *http.Response, e error) { assert.Nil(t, resp); hookErr = e }), WithRequestHook(func(r *http.Request) { r.Header.Set("X-From-Hook", "MARK\n") }))
	tr, err := doTracked(t, c, http.MethodPost)
	require.Error(t, hookErr)
	require.Error(t, err)
	_, notSent := tr.NotSent(err)
	assert.True(t, notSent)
	assert.False(t, tr.Unsettled())
	assert.Empty(t, *got)
}

func TestValidHeaderBytes(t *testing.T) {
	srv, got := userAgentServer(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
	require.NoError(t, err)
	req.Header.Set("X-!#$%&'*+-.^_`|~09", "a\tЇ")
	require.NoError(t, New(WithBaseURL(srv.URL)).Do(req, nil))
	require.Len(t, *got, 1)
}

type trackedRequestBody struct {
	io.Reader
	closed bool
}

func (b *trackedRequestBody) Close() error {
	b.closed = true
	return nil
}

func TestInvalidRequestHeaderClosesBody(t *testing.T) {
	body := &trackedRequestBody{Reader: strings.NewReader("payload")}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/x", body)
	require.NoError(t, err)
	req.Header.Set("User-Agent", "MARK\n")
	require.ErrorIs(t, New().Do(req, nil), ErrInvalidUserAgent)
	assert.True(t, body.closed)
}

func TestInvalidTrailerNotSent(t *testing.T) {
	for _, hook := range []bool{false, true} {
		srv, got := userAgentServer(t)
		ctx, tr := notsent.Track(t.Context())
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/test", strings.NewReader("payload"))
		require.NoError(t, err)
		setTrailer := func(r *http.Request) { r.Trailer = http.Header{"X-Note": {"MARK\n"}} }
		opts := []Option{WithBaseURL(srv.URL)}
		if hook {
			opts = append(opts, WithRequestHook(setTrailer))
		} else {
			setTrailer(req)
		}
		err = New(opts...).Do(req, nil)
		require.Error(t, err)
		_, notSent := tr.NotSent(err)
		assert.True(t, notSent)
		assert.False(t, tr.Unsettled())
		assert.Empty(t, *got)
	}
}
