package monobank

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
