package corporate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The spec answers a registration it did not save (one with this key
// already exists) with HTTP 200 and status FAILED; that is not a
// success.
func TestRegister_failedStatusIsError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"FAILED"}`))
	})

	out, err := c.Register(context.Background(), validRegistration())
	require.ErrorIs(t, err, ErrRegistrationFailed)
	assert.Nil(t, out)
}

// An errCode beside the status does not hide that nothing was saved.
func TestRegister_failedStatusWithAnErrCode(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		failed bool
	}{
		{http.StatusOK, `{"errCode":"X","status":"FAILED"}`, true},
		{http.StatusOK, `{"errCode":"X","status":"New"}`, false},
		{http.StatusOK, `{"errCode":"X"}`, false},
		{http.StatusAccepted, `{"errCode":"X","status":"FAILED"}`, false},
	} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		})
		out, err := c.Register(t.Context(), validRegistration())
		assert.Nil(t, out)
		var answer *monobank.APIError
		require.ErrorAs(t, err, &answer, tc.body)
		assert.Equal(t, "X", answer.ErrorCode)
		assert.Equal(t, tc.failed, errors.Is(err, ErrRegistrationFailed), "%d %s", tc.status, tc.body)
		assert.Equal(t, !tc.failed, strings.Contains(err.Error(), "may have been done"), "%v", err)
		assert.Equal(t, !tc.failed, monobank.MayHaveBeenDone(err), "%v", err)
	}
}

// Every state the spec lists for registration/status decodes, and a
// poller can tell which of them end the application.
func TestRegistrationStatus_states(t *testing.T) {
	cases := []struct {
		wire     string
		want     RegistrationState
		terminal bool
		keyID    string
	}{
		{"Draft", RegistrationDraft, false, ""},
		{"WaitSigner", RegistrationWaitSigner, false, ""},
		{"WaitSignAs", RegistrationWaitSignAs, false, ""},
		{"WaitSign", RegistrationWaitSign, false, ""},
		{"New", RegistrationNew, false, ""},
		{"Approved", RegistrationApproved, true, "k"},
		{"Declined", RegistrationDeclined, true, ""},
		{"SignRejected", RegistrationSignRejected, true, ""},
		{"SignExpired", RegistrationSignExpired, true, ""},
		{"Canceled", RegistrationCanceled, true, ""},
		// A state the bank adds later keeps a poller waiting.
		{"SomethingNew", RegistrationState("SomethingNew"), false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.wire, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"` + tc.wire + `","keyId":"` + tc.keyID + `"}`))
			})

			out, err := c.RegistrationStatus(context.Background(), []byte("PEM"))
			require.NoError(t, err)
			assert.Equal(t, tc.want, out.Status)
			assert.Equal(t, tc.terminal, out.Status.IsTerminal())
		})
	}
}

func TestRegistrationFailed_isNotTerminalState(t *testing.T) {
	// FAILED belongs to the registration answer, not to an application;
	// Register never hands it to a poller.
	assert.False(t, RegistrationFailed.IsTerminal())
}

// The spec takes a logo of up to 200 KB. A larger one is refused before
// the signed request goes out. The sizes are literal, so that the test
// also pins the value of MaxRegistrationLogoBytes.
func TestRegister_logoSizeLimit(t *testing.T) {
	var requests atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"status":"Draft"}`))
	})

	in := validRegistration()
	in.Logo = logoOfSize(200 * 1024)
	out, err := c.Register(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, RegistrationDraft, out.Status)
	assert.EqualValues(t, 1, requests.Load())

	in.Logo = logoOfSize(200*1024 + 1)
	out, err = c.Register(context.Background(), in)
	require.ErrorIs(t, err, ErrLogoTooLarge)
	assert.Nil(t, out)
	assert.EqualValues(t, 1, requests.Load(), "an oversized logo must not be sent")
}

func TestRegistrationCancel(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/personal/auth/registration/cancel", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"pubkey":"UEVNCg=="}`, string(body))
		_, _ = w.Write([]byte(`{"status":"Canceled"}`))
	})
	out, err := c.RegistrationCancel(context.Background(), []byte("PEM\n"))
	require.NoError(t, err)
	assert.Equal(t, RegistrationCanceled, out.Status)
}

func TestRegistrationCancel_unknownKey(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errorDescription":"key not found"}`))
	})
	out, err := c.RegistrationCancel(context.Background(), []byte("PEM"))
	assert.Nil(t, out)
	require.ErrorIs(t, err, monobank.ErrNotFound)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "key not found", apiErr.ErrorDescription)
}

// A 503 can arrive after the bank has canceled the application, so
// RegistrationCancel is sent once, also with WithUnsafeRetries, which
// covers POST.
func TestRegistrationCancel_sentOnce(t *testing.T) {
	for _, unsafe := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsafe=%t", unsafe), func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/personal/auth/registration/cancel", r.URL.Path)
				n.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)
			c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(unsafe))
			require.NoError(t, err)

			out, err := c.RegistrationCancel(context.Background(), []byte("PEM"))
			assert.Nil(t, out)
			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
			assert.Equal(t, int32(1), n.Load())
		})
	}
}
