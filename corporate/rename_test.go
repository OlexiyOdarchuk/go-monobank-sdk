package corporate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func TestRename(t *testing.T) {
	m := newSigningMaker(t)
	h, seen := verifyingServer(m, func(r *http.Request) string {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/personal/corp/rename", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Nil(t, r.Header.Values("X-Request-Id"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"name":"ТОВ \"Тест\""}`, string(body))
		return `{"renameRequest":{"name":"ТОВ \"Тест\"","status":"waitSign"}}`
	})
	c := newSignedClient(t, m.maker, h)
	out, err := c.Rename(context.Background(), `ТОВ "Тест"`)
	require.NoError(t, err)
	require.NotNil(t, out.RenameRequest)
	assert.Equal(t, RenameWaitSign, out.RenameRequest.Status)
	assert.Equal(t, `ТОВ "Тест"`, out.RenameRequest.Name)
	require.Len(t, seen(), 1)
	assert.True(t, seen()[0].verified)
	assert.Equal(t, m.maker.KeyID, seen()[0].keyID)
}

func TestRenameRefused(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"rename pending"}`))
	})
	out, err := c.Rename(context.Background(), "Test")
	assert.Nil(t, out)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
}

// A 503 can arrive after the bank has opened the request, and a second
// request would then be refused as "already open", so Rename is sent
// once, also with WithUnsafeRetries, which covers POST.
func TestRename_sentOnce(t *testing.T) {
	for _, unsafe := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsafe=%t", unsafe), func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/personal/corp/rename", r.URL.Path)
				n.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)
			c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(unsafe))
			require.NoError(t, err)

			out, err := c.Rename(context.Background(), "Test")
			assert.Nil(t, out)
			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
			assert.Equal(t, int32(1), n.Load())
		})
	}
}
