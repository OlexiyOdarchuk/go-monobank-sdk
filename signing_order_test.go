package monobank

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
)

// eventLog records the order in which the limiter and the authorizer
// run.
type eventLog struct {
	mu     sync.Mutex
	events []string
	paths  []string
}

func (l *eventLog) add(e string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

type logLimiter struct{ log *eventLog }

func (l logLimiter) Wait(context.Context) error {
	l.log.add(evWait)

	return nil
}

type logAuth struct{ log *eventLog }

func (a logAuth) SetAuth(r *http.Request) error {
	a.log.mu.Lock()
	a.log.events = append(a.log.events, evAuth)
	a.log.paths = append(a.log.paths, r.URL.Path)
	n := len(a.log.paths)
	a.log.mu.Unlock()
	r.Header.Set("X-Sign", strconv.Itoa(n))

	return nil
}

const (
	clientInfoPath = "/personal/client-info"
	evWait         = "wait"
	evAuth         = "auth"
)

// K5: every attempt is authorized after its limiter wait, so a signature
// with a timestamp is never older than the wait and the backoff before
// it. The base URL prefix is added once per attempt, after SetAuth.
func TestClient_Do_authorizesEachAttemptAfterWait(t *testing.T) {
	var (
		mu    sync.Mutex
		signs []string
		paths []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		signs = append(signs, r.Header.Get("X-Sign"))
		paths = append(paths, r.URL.Path)
		first := len(signs) == 1
		mu.Unlock()
		if first {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	log := &eventLog{}
	c := New(
		WithBaseURL(srv.URL+"/mono"),
		WithHTTPClient(srv.Client()),
		WithAuth(logAuth{log}),
		WithRateLimiter(logLimiter{log}),
		WithRetry(2, time.Millisecond, time.Millisecond),
	)
	req, err := http.NewRequest(http.MethodGet, clientInfoPath, http.NoBody)
	require.NoError(t, err)
	require.NoError(t, c.Do(req, nil))

	assert.Equal(t, []string{evWait, evAuth, evWait, evAuth}, log.events)
	assert.Equal(t, []string{"1", "2"}, signs)
	assert.Equal(t, []string{clientInfoPath, clientInfoPath}, log.paths)
	assert.Equal(t, []string{"/mono" + clientInfoPath, "/mono" + clientInfoPath}, paths)
}
