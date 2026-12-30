package webhook

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// A signature that no key can verify is refused for what it is: the key is
// not fetched for it, and it is not answered as one to check later.
func TestHandler_malformedSignatureCostsNoFetch(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString
	for name, sign := range map[string]string{
		"not base64":      "not base64!",
		"url-safe base64": "____",
		"empty in base64": " ",
		"63 bytes":        b64(make([]byte, 63)),
		"65 bytes":        b64(make([]byte, 65)),
		"one integer":     b64([]byte{0x30, 0x03, 0x02, 0x01, 0x01}),
		"bytes after DER": b64([]byte{0x30, 0x06, 0x02, 0x01, 0x01, 0x02, 0x01, 0x01, 0x00}),
	} {
		t.Run(name, func(t *testing.T) {
			prov := &fakeKeyProvider{key: &bank.ServerKey{ID: "k1", PubKey: &otherPrivKey().PublicKey}}
			var errs []error
			h, err := NewHandler(context.Background(), Options{
				Keys: prov, OnEvent: nopOnEvent, OnError: func(err error) { errs = append(errs, err) },
			})
			require.NoError(t, err)
			for range 2 {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, signedPOST(testWebhookBody, sign, "another key"))
				assert.Equal(t, http.StatusUnauthorized, w.Code)
			}
			assert.Zero(t, prov.calls.Load())
			require.Len(t, errs, 2)

			// Once a key is there the answer is the same, not 503.
			require.NoError(t, h.Warm(context.Background()))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, signedPOST(testWebhookBody, sign, "another key"))
			assert.Equal(t, http.StatusUnauthorized, w.Code)
			assert.EqualValues(t, 1, prov.calls.Load())
		})
	}
}

// Whatever Verify accepts passes the check of the form: both forms, of many
// signatures (r and s differ in length).
func TestDecodeSignature_acceptsEverySignature(t *testing.T) {
	key := otherPrivKey()
	// In parts, side by side: signing is slow with the race detector.
	const all, parts = 2000, 8
	for part := range parts {
		t.Run(strconv.Itoa(part), func(t *testing.T) {
			t.Parallel()
			for i := part; i < all; i += parts {
				checkSignatureForms(t, key, []byte{byte(i), byte(i >> 8)})
			}
		})
	}
}

func checkSignatureForms(t *testing.T, key *ecdsa.PrivateKey, body []byte) {
	t.Helper()
	sum := sha256.Sum256(body)
	der, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	require.NoError(t, err)
	var v struct{ R, S *big.Int }
	_, err = asn1.Unmarshal(der, &v)
	require.NoError(t, err)
	for _, sig := range [][]byte{der, append(v.R.FillBytes(make([]byte, 32)), v.S.FillBytes(make([]byte, 32))...)} {
		sign := base64.StdEncoding.EncodeToString(sig)
		_, err = decodeSignature(sign)
		require.NoError(t, err)
		require.NoError(t, Verify(&key.PublicKey, body, sign))
	}
}

// OnError hears of a panic of any function of the application, without its
// value, and the panic goes on to net/http.
func TestHandler_panicIsReported(t *testing.T) {
	for name, opts := range map[string]Options{
		"OnEvent":        {OnEvent: func(context.Context, *Response) error { panic("SECRET") }},
		"OnOtherAccount": {Accounts: []string{"x"}, OnOtherAccount: func(context.Context, *Response) { panic("SECRET") }},
		"Dedup":          {DedupClaim: panickingClaims{}},
	} {
		t.Run(name, func(t *testing.T) {
			var errs []error
			opts.OnError = func(err error) { errs = append(errs, err) }
			h := newRelayHandler(t, opts)
			r := freshPOST(t, statementBody(`"account":"acc",`, wholeItem))
			assert.PanicsWithValue(t, "SECRET", func() { h.ServeHTTP(httptest.NewRecorder(), r) })
			require.Len(t, errs, 1)
			assert.Equal(t, "webhook: a function of the application panicked", errs[0].Error())
			assert.Equal(t, 0, h.inflight.Len())
		})
	}
}

type panickingClaims struct{ ClaimDeduper }

func (panickingClaims) Claim(context.Context, string) (ClaimState, error) { panic("SECRET") }
