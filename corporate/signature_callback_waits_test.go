package corporate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

// The callback has no signature: it counts while OnRequestID runs.
func TestSignatureCallbackHandler_WaitForHandlers(t *testing.T) {
	ended, end := context.WithCancel(context.Background())
	end()
	request := func(body string) *http.Request {
		return httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	}
	for name, result := range map[string]func() error{
		"done":   func() error { return nil },
		"failed": func() error { return errors.New("x") },
		"panic":  func() error { panic("x") },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				entered, release := make(chan struct{}), make(chan struct{})
				var h *SignatureCallbackHandler
				h, err := NewSignatureCallbackHandler(SignatureCallbackOptions{
					OnRequestID: func(context.Context, string) error {
						entered <- struct{}{}
						<-release

						return result()
					},
				})
				require.NoError(t, err)
				require.NoError(t, h.WaitForHandlers(ended))
				go func() {
					defer func() { _ = recover() }()
					h.ServeHTTP(httptest.NewRecorder(), request(`{"requestId":"r"}`))
				}()
				<-entered
				err = h.WaitForHandlers(ended)
				require.ErrorIs(t, err, context.Canceled)
				require.ErrorContains(t, err, "corporate: ")
				require.ErrorContains(t, err, "1")
				waited := make(chan error, 1)
				go func() { waited <- h.WaitForHandlers(context.Background()) }()
				synctest.Wait()
				require.Empty(t, waited)
				close(release)
				require.NoError(t, <-waited)
			})
		})
	}

	t.Run("refused", func(t *testing.T) {
		var h *SignatureCallbackHandler
		heard := 0
		h, err := NewSignatureCallbackHandler(SignatureCallbackOptions{
			OnRequestID: func(context.Context, string) error { t.Error("it ran"); return nil },
			OnError: func(error) {
				heard++
				require.NoError(t, h.WaitForHandlers(ended))
			},
		})
		require.NoError(t, err)
		h.ServeHTTP(httptest.NewRecorder(), request(`{}`))
		require.Equal(t, 1, heard)
	})
}
