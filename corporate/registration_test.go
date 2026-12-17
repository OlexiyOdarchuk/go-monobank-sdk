package corporate

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The spec answers a registration it did not save (one with this key
// already exists) with HTTP 200 and status FAILED; that is not a
// success.
func TestRegister_failedStatusIsError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"FAILED"}`))
	})

	out, err := c.Register(context.Background(), &RegistrationRequest{Pubkey: []byte("PEM"), Name: "n"})
	require.ErrorIs(t, err, ErrRegistrationFailed)
	assert.Nil(t, out)
}

// Every state the spec lists for registration/status decodes, and a
// poller can tell which of them end the application.
func TestRegistrationStatus_states(t *testing.T) {
	cases := []struct {
		wire     string
		want     RegistrationState
		terminal bool
	}{
		{"Draft", RegistrationDraft, false},
		{"WaitSigner", RegistrationWaitSigner, false},
		{"WaitSignAs", RegistrationWaitSignAs, false},
		{"WaitSign", RegistrationWaitSign, false},
		{"New", RegistrationNew, false},
		{"Approved", RegistrationApproved, true},
		{"Declined", RegistrationDeclined, true},
		{"SignRejected", RegistrationSignRejected, true},
		{"SignExpired", RegistrationSignExpired, true},
		{"Canceled", RegistrationCanceled, true},
		// A state the bank adds later keeps a poller waiting.
		{"SomethingNew", RegistrationState("SomethingNew"), false},
	}
	for _, tc := range cases {
		t.Run(tc.wire, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"` + tc.wire + `","keyId":""}`))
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

	out, err := c.Register(context.Background(), &RegistrationRequest{Logo: make([]byte, 200*1024)})
	require.NoError(t, err)
	assert.Equal(t, RegistrationDraft, out.Status)
	assert.EqualValues(t, 1, requests.Load())

	out, err = c.Register(context.Background(), &RegistrationRequest{Logo: make([]byte, 200*1024+1)})
	require.ErrorIs(t, err, ErrLogoTooLarge)
	assert.Nil(t, out)
	assert.EqualValues(t, 1, requests.Load(), "an oversized logo must not be sent")
}
