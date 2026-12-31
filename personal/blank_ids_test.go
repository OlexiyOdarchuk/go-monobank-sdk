package personal_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathidtest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// paymentIDCalls are the calls that put a payment id into the body.
var paymentIDCalls = []struct {
	name, field string
	arg         string // the name the error gives
	call        func(ctx context.Context, c *personal.Client, id string) error
}{
	{"PaymentStatus", "paymentId", "paymentID", func(ctx context.Context, c *personal.Client, id string) error {
		_, err := c.PaymentStatus(ctx, id)
		return err
	}},
	{"CancelPayment", "paymentId", "paymentID", func(ctx context.Context, c *personal.Client, id string) error {
		_, err := c.CancelPayment(ctx, id)
		return err
	}},
	{"CreatePayment", "externalId", "ExternalID", func(ctx context.Context, c *personal.Client, id string) error {
		req := paymentRequest()
		req.ExternalID = id
		_, err := c.CreatePayment(ctx, req)
		return err
	}},
}

func TestBlankPaymentIDs_refusedBeforeRequest(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	defer srv.Close()
	cli := personal.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))

	for _, tc := range paymentIDCalls {
		for _, id := range pathidtest.Blank() {
			err := tc.call(t.Context(), cli, id)
			require.ErrorIs(t, err, personal.ErrEmptyID, "%s %q", tc.name, id)
			require.EqualError(t, err, "personal: empty identifier: "+tc.arg)
		}
	}
	assert.Equal(t, int32(0), sent.Load(), "requests sent")
}

func TestBlankPaymentIDs_surroundingSpacesAreSent(t *testing.T) {
	const id = " a b "
	for _, tc := range paymentIDCalls {
		t.Run(tc.name, func(t *testing.T) {
			var got []any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				got = append(got, body[tc.field])
				_, _ = w.Write([]byte(`{"paymentId":"a b","status":"awaiting_confirmation"}`))
			}))
			defer srv.Close()
			cli := personal.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))

			require.NoError(t, tc.call(t.Context(), cli, id))

			assert.Equal(t, []any{id}, got)
		})
	}
}

// The length is checked first: an ExternalID that is both blank and too
// long keeps the error it had.
func TestCreatePayment_longBlankExternalID(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	defer srv.Close()
	cli := personal.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	req := paymentRequest()
	req.ExternalID = strings.Repeat(" ", 51)

	_, err := cli.CreatePayment(t.Context(), req)

	require.ErrorIs(t, err, personal.ErrInvalidExternalID)
	assert.Equal(t, int32(0), sent.Load(), "requests sent")
}
