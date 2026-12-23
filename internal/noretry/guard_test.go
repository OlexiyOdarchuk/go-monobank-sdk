package noretry

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The guard acts on the order in which net/http reports the steps of an
// attempt; each case is one such order.
func TestGuard(t *testing.T) {
	type step func(*httptrace.ClientTrace)
	conn := func(tr *httptrace.ClientTrace) { tr.GotConn(httptrace.GotConnInfo{}) }
	field := func(key string) step {
		return func(tr *httptrace.ClientTrace) { tr.WroteHeaderField(key, []string{"x"}) }
	}
	headers := func(tr *httptrace.ClientTrace) { tr.WroteHeaders() }
	response := func(tr *httptrace.ClientTrace) { tr.GotFirstResponseByte() }
	informational := func(tr *httptrace.ClientTrace) {
		tr.GotFirstResponseByte()
		_ = tr.Got1xxResponse(http.StatusEarlyHints, nil)
	}
	http2, http1 := field(":authority"), field("Host")

	cases := map[string]struct {
		steps   []step
		stopped bool
	}{
		"one attempt":                        {[]step{conn, http2, headers}, false},
		"second attempt after the headers":   {[]step{conn, http2, headers, conn}, true},
		"first attempt wrote nothing":        {[]step{conn, conn, http2, headers}, false},
		"third attempt":                      {[]step{conn, conn, http2, headers, conn}, true},
		"after a response":                   {[]step{conn, http2, headers, response, conn}, false},
		"response reported before headers":   {[]step{conn, http2, response, headers, conn}, false},
		"1xx reported before headers":        {[]step{conn, http2, informational, headers, conn}, true},
		"the attempt after a response":       {[]step{conn, http2, response, headers, conn, http2, headers, conn}, true},
		"after an informational response":    {[]step{conn, http2, headers, informational, conn}, true},
		"HTTP/1.1":                           {[]step{conn, http1, headers, conn}, false},
		"HTTP/1.1, then HTTP/2":              {[]step{conn, http1, headers, conn, http2, headers, conn}, true},
		"HTTP/1.1, informational, then conn": {[]step{conn, http1, headers, informational, conn}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			req := newRequest(t, http.MethodPost, "", "")
			guarded, cancel := Guard(req)
			defer cancel()

			tr := httptrace.ContextClientTrace(guarded.Context())
			for _, s := range tc.steps {
				s(tr)
			}

			assert.Equal(t, http.NoBody, guarded.Body)
			require.NoError(t, req.Context().Err(), "the caller's request is not touched")
			if tc.stopped {
				assert.ErrorIs(t, context.Cause(guarded.Context()), errNotRepeated)

				return
			}
			assert.NoError(t, guarded.Context().Err())
		})
	}
}

// The caller's own trace keeps working under the guard.
func TestGuard_callerTrace(t *testing.T) {
	calls := 0
	req := newRequest(t, http.MethodPost, "", "")
	req = req.WithContext(httptrace.WithClientTrace(req.Context(),
		&httptrace.ClientTrace{WroteHeaders: func() { calls++ }}))
	guarded, cancel := Guard(req)
	defer cancel()

	httptrace.ContextClientTrace(guarded.Context()).WroteHeaders()

	assert.Equal(t, 1, calls)
}

func TestGuardError(t *testing.T) {
	stop := func(req *http.Request) {
		tr := httptrace.ContextClientTrace(req.Context())
		tr.WroteHeaders()
		tr.GotConn(httptrace.GotConnInfo{})
	}
	canceled := &url.Error{Op: "Post", URL: "http://example.test/x", Err: context.Canceled}
	other := errors.New("other")

	guarded, cancel := Guard(newRequest(t, http.MethodPost, "", ""))
	defer cancel()
	assert.NoError(t, GuardError(guarded, nil))
	assert.Equal(t, error(canceled), GuardError(guarded, canceled), "the guard did not act")

	stop(guarded)
	got := GuardError(guarded, canceled)
	require.ErrorIs(t, got, errNotRepeated)
	assert.NotErrorIs(t, got, context.Canceled)
	var ue *url.Error
	require.ErrorAs(t, got, &ue)
	assert.Equal(t, canceled.URL, ue.URL)
	assert.Equal(t, errNotRepeated, GuardError(guarded, context.Canceled))
	assert.Equal(t, other, GuardError(guarded, other))
	assert.NoError(t, GuardError(guarded, nil))

	// The caller canceled first: that is what the error says.
	ctx, cancelCaller := context.WithCancel(context.Background())
	guarded, cancel = Guard(newRequest(t, http.MethodPost, "", "").WithContext(ctx))
	defer cancel()
	cancelCaller()
	stop(guarded)
	assert.ErrorIs(t, GuardError(guarded, canceled), context.Canceled)
}
