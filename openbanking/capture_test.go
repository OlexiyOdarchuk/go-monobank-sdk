package openbanking

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRequestCapture(t *testing.T) {
	cli, last := newTestClient(t, jsonHandler(http.StatusOK, everyRequiredField))
	before := last()
	_, err := cli.ConsentStatus(t.Context(), "first")
	require.NoError(t, err)
	first := last()
	_, err = cli.ConsentStatus(t.Context(), "second")
	require.NoError(t, err)
	require.Empty(t, before.Method)
	require.Equal(t, "/ext/v2/consents/account-access/first/status", first.Path)
	require.Equal(t, "/ext/v2/consents/account-access/second/status", last().Path)
}

func TestConcurrentRequestCapture(t *testing.T) {
	cli, last := newTestClient(t, jsonHandler(http.StatusOK, everyRequiredField))
	start := make(chan struct{})
	done := make(chan error, 2)
	for _, id := range []string{"a", "b"} {
		go func() {
			<-start
			_, err := cli.ConsentStatus(t.Context(), id)
			done <- err
		}()
	}
	close(start)
	sample := last()
	for range 2 {
		require.NoError(t, <-done)
	}
	if sample.Method == "" {
		require.Empty(t, sample.Path)
	} else {
		require.Equal(t, http.MethodGet, sample.Method)
	}
	final := last()
	require.Equal(t, http.MethodGet, final.Method)
	require.Contains(t, []string{"/ext/v2/consents/account-access/a/status", "/ext/v2/consents/account-access/b/status"}, final.Path)
}
