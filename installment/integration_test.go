//go:build integration

// Package installment integration tests hit a real "Покупка
// частинами" environment. They are excluded from the default
// `go test ./...` run; enable with:
//
//	CHAST_STORE_ID=xxx CHAST_SECRET=yyy \
//	    go test -tags=integration -run Integration ./installment/...
//
// The tests skip when credentials are absent, so the suite is a green
// no-op until someone supplies them. CI runs it weekly — see
// .github/workflows/integration.yaml.
//
// They default to [installment.BaseURLSandbox]. Creating or cancelling
// a cart requires MONO_ALLOW_QR_CART even in the sandbox. Use a dedicated
// test code that no customer can scan.
package installment_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// newUUID builds a v4 UUID for store_order_id, which the docs type as
// a uuid. Local rather than a dependency: this is the only place in
// the module that needs one.
func newUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	_, err := rand.Read(b[:])
	require.NoError(t, err)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func envOrSkip(t *testing.T, key string) string {
	t.Helper()
	v := os.Getenv(key)
	if v == "" {
		t.Skipf("%s is not set", key)
	}
	return v
}

func liveClient(t *testing.T) *installment.Client {
	return liveClientWithOptions(t)
}

func liveClientWithOptions(t *testing.T, opts ...installment.Option) *installment.Client {
	t.Helper()
	base := os.Getenv("CHAST_BASE_URL")
	if base == "" {
		base = installment.BaseURLSandbox
	}
	cli, err := installment.New(
		envOrSkip(t, "CHAST_STORE_ID"),
		envOrSkip(t, "CHAST_SECRET"),
		append(opts, installment.WithBaseURL(base))...,
	)
	require.NoError(t, err, "building the client must not fail")
	return cli
}

func liveContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// ValidateClient is the cheapest call that proves the HMAC signature
// and the store-id header are accepted. A phone nobody registered is
// a perfectly good input: we assert on the call succeeding, not on the
// answer.
func TestIntegration_ValidateClient(t *testing.T) {
	_, err := liveClient(t).ValidateClient(liveContext(t), "+380000000000")
	require.NoError(t, err, "live client validation must succeed")
}

// Cancellation acts on the QR code, even if the cart belongs to a
// different order. Credentials and a QR code alone are not consent.
func liveCartQRID(t *testing.T) string {
	t.Helper()
	if os.Getenv("MONO_ALLOW_QR_CART") != "yes-create-and-cancel-qr-carts" {
		t.Skip("QR cart changes require explicit opt-in (see CONTRIBUTING.md)")
	}
	return envOrSkip(t, "MONO_QR_ID")
}

// The QR cart round trip: create must answer 201 with the cart id
// (documented as QrCartIdentifierResponse), then the cart is
// cancelled so the code is free again.
//
// MONO_QR_ID must be a QR code that belongs to CHAST_STORE_ID.
func TestIntegration_QRCart(t *testing.T) {
	qrID := liveCartQRID(t)
	callback := os.Getenv("MONO_CALLBACK")
	if callback == "" {
		callback = "https://example.com/chast/callback"
	}
	cli, ctx := liveClient(t), liveContext(t)

	out, err := cli.CreateQRCartWithResponse(ctx, &installment.CreateQRCartRequest{
		QRID:         qrID,
		StoreOrderID: newUUID(t),
		Products: []installment.Product{{
			Name:  "SDK integration probe",
			Count: 1,
			Sum:   installment.NewMoney(1, 0),
		}},
		ResultCallback: callback,
	})
	require.NoError(t, err, "creating a QR cart must be accepted (201)")
	assert.NotEmpty(t, out.ID, "the 201 body must carry the cart id")

	// Always clean up: a cart left on the code would greet the next
	// person who scans it.
	err = cli.CancelQRCart(ctx, qrID)
	assert.NoError(t, err, "cancelling the cart must be accepted (200)")
}

// Cancelling a QR code that carries no cart tells us how the bank
// answers the empty case — the docs do not say.
func TestIntegration_CancelQRCart_noCart(t *testing.T) {
	qrID := liveCartQRID(t)

	err := liveClient(t).CancelQRCart(liveContext(t), qrID)
	t.Logf("cancelling an empty QR cart returned: %v", err)
}

// TestIntegration_DailyReport checks the shape returned for a quiet day.
func TestIntegration_DailyReport(t *testing.T) {
	date := os.Getenv("INSTALLMENT_REPORT_DATE")
	if date == "" {
		date = "2020-01-01"
	}
	// Inspect the same response the SDK reads so an absent orders field
	// can be distinguished from null or an incomplete row.
	var body bytes.Buffer
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			resp.Body = struct {
				io.Reader
				io.Closer
			}{io.TeeReader(resp.Body, &body), resp.Body}
		}
		return resp, err
	})
	client := liveClientWithOptions(t, installment.WithHTTPClient(&http.Client{Transport: transport}))
	rows, err := client.DailyReport(liveContext(t), date)
	if err != nil && !errors.Is(err, installment.ErrIncompleteResponse) {
		// The status alone: the bank's text and body stay out of the log.
		var apiErr *installment.APIError
		if errors.As(err, &apiErr) {
			t.Fatalf("DailyReport failed (%T), HTTP status %d", err, apiErr.StatusCode)
		}
		t.Fatalf("DailyReport failed (%T)", err)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body.Bytes(), &fields) != nil {
		t.Fatal("expected a JSON object")
	}
	for key, raw := range fields {
		kind := "number"
		switch raw[0] {
		case '[':
			kind = "array"
		case '{':
			kind = "object"
		case '"':
			kind = "string"
		case 'n':
			kind = "null"
		case 't', 'f':
			kind = "boolean"
		}
		t.Logf("%q: %s", key, kind)
	}
	if _, ok := fields["orders"]; !ok {
		t.Fatal("response has no orders field")
	}
	if err != nil {
		t.Fatal("incomplete report")
	}
	t.Logf("rows: %d", len(rows))
}
