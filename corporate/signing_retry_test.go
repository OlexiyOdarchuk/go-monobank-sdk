package corporate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

// countingAuth stands in for the corporate signer: every SetAuth call
// produces a new X-Sign, as a new X-Time does in production.
type countingAuth struct {
	mu *sync.Mutex
	n  *int
}

func (a countingAuth) SetAuth(r *http.Request) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	*a.n++
	r.Header.Set("X-Sign", strconv.Itoa(*a.n))

	return nil
}

type countingMaker struct{ a countingAuth }

func (m countingMaker) New(string) auth.Authorizer                        { return m.a }
func (m countingMaker) NewPermissions(...auth.Permission) auth.Authorizer { return m.a }

// K5 / C1: a retried request is signed again, so it does not go out with
// the timestamp of the first attempt.
func TestRetrySignsEachAttempt(t *testing.T) {
	var (
		mu    sync.Mutex
		signs []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		signs = append(signs, r.Header.Get("X-Sign"))
		first := len(signs) == 1
		mu.Unlock()
		if first {
			w.WriteHeader(http.StatusBadGateway)

			return
		}
		_, _ = w.Write([]byte(`{"id":"key-1"}`))
	}))
	defer srv.Close()

	var (
		amu sync.Mutex
		n   int
	)
	c, err := New(countingMaker{countingAuth{&amu, &n}},
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(2, time.Millisecond, time.Millisecond),
	)
	require.NoError(t, err)

	_, err = c.GetSettings(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2"}, signs)
}
