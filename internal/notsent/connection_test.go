package notsent

import (
	"errors"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Only an attempt that asked for a connection, got none and wrote nothing is
// known not to have been sent, whatever the order of the events.
func TestConnection_Failed(t *testing.T) {
	for events, want := range map[string]bool{
		"":                          false, // nothing was reported
		"ask":                       true,
		"ask ask":                   true, // two dials failed
		"ask got":                   false,
		"ask got wrote":             false,
		"ask got ask":               false, // the second dial failed
		"ask got wrote ask":         false,
		"ask got wrote ask ask":     false,
		"ask ask got":               false,
		"ask ask got wrote ask":     false,
		"ask got wrote ask got":     false,
		"got":                       false,
		"got ask":                   false,
		"wrote":                     false,
		"wrote ask":                 false, // written on a connection not reported
		"ask wrote":                 false,
		"ask got wrote ask wrote":   false,
		"ask got ask got wrote ask": false,
	} {
		t.Run(events, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://bank.example/x", http.NoBody)
			require.NoError(t, err)
			watched, conn := Watch(req)
			trace := httptrace.ContextClientTrace(watched.Context())
			for _, e := range strings.Fields(events) {
				switch e {
				case "ask":
					trace.GetConn("bank.example:443")
				case "got":
					trace.GotConn(httptrace.GotConnInfo{})
				case "wrote":
					trace.WroteHeaders()
				}
			}
			assert.Equal(t, want, conn.Failed())
			plain := &http.Client{Transport: &http.Transport{}}
			assert.Equal(t, want, conn.None(errors.New("down"), plain))
			assert.False(t, conn.None(nil, plain), "an answer")
			assert.False(t, conn.None(errors.New("down"), http.DefaultClient.Transport), "another client")
		})
	}
}

// A trace the caller has set keeps getting every event.
func TestWatch_keepsTheCallersTrace(t *testing.T) {
	var got []string
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		GetConn:      func(string) { got = append(got, "ask") },
		GotConn:      func(httptrace.GotConnInfo) { got = append(got, "got") },
		WroteHeaders: func() { got = append(got, "wrote") },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://bank.example/x", http.NoBody)
	require.NoError(t, err)
	watched, _ := Watch(req)
	trace := httptrace.ContextClientTrace(watched.Context())
	trace.GetConn("x")
	trace.GotConn(httptrace.GotConnInfo{})
	trace.WroteHeaders()
	assert.Equal(t, []string{"ask", "got", "wrote"}, got)
}
