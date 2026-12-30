package monobank

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/answerheader"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errmessage"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
)

// Taking the reader out of the context copies the request, and the mark of a
// read-only POST is for one request.
func TestErrorMessage_readOnlyPostIsStillRetried(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	req, err := http.NewRequestWithContext(errmessage.With(t.Context(), func([]byte) (string, string) {
		return "CODE", "text"
	}), http.MethodPost, "/x", nil)
	require.NoError(t, err)
	readpost.Mark(req)
	err = New(WithBaseURL(srv.URL), WithRetry(3, time.Millisecond, time.Millisecond)).Do(req, nil)
	require.ErrorContains(t, err, "CODE: text")
	assert.Equal(t, 3, calls)
}

// A request a hook makes with the context of the outer one leaves the outer
// caller's headers alone.
func TestAnswerHeader_notForANestedCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/outer" {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	inner := New(WithBaseURL(srv.URL))
	calls := 0
	outer := New(WithBaseURL(srv.URL), WithRequestHook(func(r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "/inner", nil)
		if assert.NoError(t, err) {
			assert.NoError(t, inner.Do(req, nil))
			calls++
		}
	}))
	var got http.Header
	req, err := http.NewRequestWithContext(answerheader.Capture(t.Context(), &got), http.MethodGet, "/outer", nil)
	require.NoError(t, err)
	require.Error(t, outer.Do(req, nil))
	assert.Equal(t, 1, calls)
	assert.Nil(t, got)
}
