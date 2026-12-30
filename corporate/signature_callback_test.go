package corporate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignatureCallbackConfirmsKnownID(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/personal/signature/status", r.URL.Path)
		assert.Equal(t, "sig-1", r.URL.Query().Get("requestId"))
		_, _ = w.Write([]byte(`{"requestId":"sig-1","documents":[{"name":"a.pdf","hash":"AB","status":"pending"}]}`))
	})
	var confirmed *SignatureStatusResponse
	h, err := NewSignatureCallbackHandler(SignatureCallbackOptions{OnRequestID: func(ctx context.Context, id string) error {
		if id != "sig-1" {
			return nil
		}
		var err error
		confirmed, err = client.SignatureStatus(ctx, id)
		return err
	}})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	// The callback claims the document is signed. Only the bank's answer counts.
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(callbackBody)))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, confirmed)
	require.Len(t, confirmed.Documents, 1)
	assert.Equal(t, DocPending, confirmed.Documents[0].Status)
}

func TestSignatureCallbackRefusals(t *testing.T) {
	_, err := NewSignatureCallbackHandler(SignatureCallbackOptions{})
	require.Error(t, err)
	calls := 0
	cause := errors.New("private cause")
	var reported []error
	h, err := NewSignatureCallbackHandler(SignatureCallbackOptions{
		OnRequestID: func(_ context.Context, id string) error {
			calls++
			assert.Equal(t, " sig-1 ", id)
			return cause
		},
		OnError: func(err error) { reported = append(reported, err) },
	})
	require.NoError(t, err)
	send := func(method, body string, status int) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/", strings.NewReader(body)))
		assert.Equal(t, status, rec.Code)
		assert.Empty(t, rec.Body.String())
		if status == 405 {
			assert.Equal(t, "POST", rec.Header().Get("Allow"))
		}
	}
	send("GET", callbackBody, 405)
	for _, body := range []string{"", "{", "null", "[]", "{}", callbackBody + "{}", `{"RequestId":"a"}`, `{"requestId":" "}`, `{"requestId":2}`, `{"requestId":"a","request\u0049d":"b"}`} {
		send("POST", body, 400)
	}
	require.Len(t, reported, 10, "each refused body, not the refused method")
	send("POST", strings.Repeat(" ", DefaultBankRequestMaxBodyBytes+1), 413)
	var tooLarge *http.MaxBytesError
	require.Len(t, reported, 11)
	require.ErrorAs(t, reported[10], &tooLarge)
	require.Zero(t, calls)
	send("POST", `{"requestId":" sig-1 ","documents":false}`, 500)
	assert.Equal(t, 1, calls)
	require.Len(t, reported, 12)
	require.ErrorIs(t, reported[11], cause)
}
