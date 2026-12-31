package monobanktest

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

const statementEvent = `{"type":"StatementItem","data":{"account":"card","statementItem":` +
	`{"id":"%s","time":1789043696,"amount":-1000,"currencyCode":980,"mcc":5411,"hold":false}}}`

// The private key 1, whose public key is the generator of secp256k1 (SEC 2,
// 2.4.1), and the signature that RFC 6979 gives for it with SHA-256 over
// "Satoshi Nakamoto", a vector the Bitcoin libraries share.
func TestPersonalWebhookSigner_KnownVector(t *testing.T) {
	const (
		generator = "0479be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798" +
			"483ada7726a3c4655da4fbfc0e1108a8fd17b448a68554199c47d08ffb10d4b8"
		signature = "934b1ea10a4b3c1757e2b0c017d0b6143ce3c9a7e6a4a49860d7a6ab210ee3d8" +
			"2442ce9d2b916064108014783e923ec36b49743e2ffa1c4496f01a512aafd9e5"
	)
	s := signerOf(secp256k1.PrivKeyFromBytes([]byte{1}))
	pub, err := base64.StdEncoding.DecodeString(s.PubKeyField())
	require.NoError(t, err)
	assert.Equal(t, generator, hex.EncodeToString(pub))
	assert.Equal(t, fmt.Sprintf("%x", sha1.Sum(pub)), s.KeyID())

	sig, err := base64.StdEncoding.DecodeString(s.Sign(t, []byte("Satoshi Nakamoto")))
	require.NoError(t, err)
	assert.Equal(t, signature, hex.EncodeToString(sig))
}

// The example of GET /bank/sync in the personal spec
// (https://api.monobank.ua/docs/index.html): serverPubKey and its serverKeyId.
func TestPersonalWebhookSigner_KeyIDOfTheSpecsExample(t *testing.T) {
	point, err := base64.StdEncoding.DecodeString(
		"BNDZP+AGoRC+ER1plDSUCHOw2/aBNIocmD2gS/v34/b0iQ1HBo+oS3/f402e3OXA5uCxakSjuxGMP6X0XP9VIUk=")
	require.NoError(t, err)
	assert.Equal(t, "2626ff34473bb66260b930af946fa9641a06bcd4", keyIDOf(point))
}

// An r or s that is short in bytes is padded: the length is always 64, the
// only form the corporate spec names.
func TestPersonalWebhookSigner_SignatureIsAlways64Bytes(t *testing.T) {
	s := signerOf(secp256k1.PrivKeyFromBytes([]byte{1})) // the same signatures in every run
	key, err := s.ServerKey(t.Context())
	require.NoError(t, err)
	short := 0
	for i := range 1000 {
		body := []byte(fmt.Sprint(i))
		xSign := s.Sign(t, body)
		sig, err := base64.StdEncoding.DecodeString(xSign)
		require.NoError(t, err)
		require.Len(t, sig, 64)
		if sig[0] != 0 && sig[32] != 0 {
			continue // a check of every one takes seconds under -race
		}
		short++
		require.NoError(t, webhook.Verify(key.PubKey, body, xSign))
		require.NoError(t, corporate.VerifyBankSignature(key, s.KeyID(), body, xSign))
	}
	assert.Positive(t, short, "no signature needed padding")
}

func TestPersonalWebhookSigner_Request(t *testing.T) {
	s := NewPersonalWebhookSigner(t)
	body := s.MarshalBody(t, map[string]string{"type": "StatementItem"})
	assert.Equal(t, `{"type":"StatementItem"}`, string(body))
	req := s.Request(t, http.MethodPost, "https://example.com/hook", body)
	assert.Equal(t, http.MethodPost, req.Method)
	assert.Equal(t, "https://example.com/hook", req.URL.String())
	assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
	assert.Equal(t, s.KeyID(), req.Header.Get("X-Key-Id"))
	sent, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, body, sent)
	key, err := s.ServerKey(t.Context())
	require.NoError(t, err)
	assert.NoError(t, webhook.Verify(key.PubKey, sent, req.Header.Get("X-Sign")))
}

// The key served at /bank/sync is read by the SDK's client, and is the one
// ServerKey gives. Another signer's takes its place.
func TestServer_WithPersonalWebhookKey(t *testing.T) {
	first, second := NewPersonalWebhookSigner(t), NewPersonalWebhookSigner(t)
	assert.NotEqual(t, first.KeyID(), second.KeyID())
	srv := NewServer(t)
	cli := bank.New(srv.Option())
	for _, s := range []*PersonalWebhookSigner{first, second} {
		require.Same(t, srv, srv.WithPersonalWebhookKey(s))
		served, err := cli.ServerKey(t.Context())
		require.NoError(t, err)
		given, err := s.ServerKey(t.Context())
		require.NoError(t, err)
		assert.Equal(t, s.KeyID(), served.ID)
		assert.Equal(t, given.ID, served.ID)
		assert.True(t, given.PubKey.Equal(served.PubKey))
		assert.WithinDuration(t, time.Now(), served.ServerTime, time.Minute)
		assert.WithinDuration(t, time.Now(), given.ServerTime, time.Minute)
	}
}

// currentKey is a bank whose key can change.
type currentKey struct {
	signer atomic.Pointer[PersonalWebhookSigner]
}

func (c *currentKey) ServerKey(ctx context.Context) (*bank.ServerKey, error) {
	return c.signer.Load().ServerKey(ctx)
}

func serve(h http.Handler, req *http.Request) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec.Code
}

// The two receivers of the bank's signed webhooks take what the signer
// signs, and refuse a changed body and another key; when the bank's key
// changes they take the new one.
func TestPersonalWebhookSigner_WithTheReceivers(t *testing.T) {
	for name, receiver := range map[string]func(t *testing.T, keys *currentKey, seen *int) http.Handler{
		"webhook.NewHandler": func(t *testing.T, keys *currentKey, seen *int) http.Handler {
			h, err := webhook.NewHandler(t.Context(), webhook.Options{
				Keys:    keys,
				OnEvent: func(context.Context, *webhook.Response) error { *seen++; return nil },
			})
			require.NoError(t, err)

			return h
		},
		"corporate.NewBankRequestHandler": func(t *testing.T, keys *currentKey, seen *int) http.Handler {
			h, err := corporate.NewBankRequestHandler(corporate.BankRequestOptions{
				Keys:      keys,
				OnRequest: func(context.Context, []byte) error { *seen++; return nil },
			})
			require.NoError(t, err)

			return h
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				signer, other := NewPersonalWebhookSigner(t), NewPersonalWebhookSigner(t)
				keys := &currentKey{}
				keys.signer.Store(signer)
				seen := 0
				h := receiver(t, keys, &seen)
				body := func(id string) []byte { return fmt.Appendf(nil, statementEvent, id) }

				assert.Equal(t, http.StatusOK, serve(h, signer.Request(t, http.MethodPost, "/hook", body("1"))))
				assert.Equal(t, 1, seen)

				changed := signer.Request(t, http.MethodPost, "/hook", body("2"))
				changed.Body = io.NopCloser(bytes.NewReader(body("3")))
				assert.Equal(t, http.StatusUnauthorized, serve(h, changed))

				// Another key under the bank's key id, then under its own.
				foreign := other.Request(t, http.MethodPost, "/hook", body("4"))
				foreign.Header.Set("X-Key-Id", signer.KeyID())
				assert.Equal(t, http.StatusUnauthorized, serve(h, foreign))
				time.Sleep(time.Minute) // the receivers ask for the key again after 30 s
				assert.Equal(t, http.StatusUnauthorized, serve(h, other.Request(t, http.MethodPost, "/hook", body("5"))))
				assert.Equal(t, 1, seen)

				// The bank changes its key to the other one.
				keys.signer.Store(other)
				time.Sleep(time.Minute)
				assert.Equal(t, http.StatusOK, serve(h, other.Request(t, http.MethodPost, "/hook", body("6"))))
				assert.Equal(t, 2, seen)
				time.Sleep(time.Minute)
				assert.Equal(t, http.StatusUnauthorized, serve(h, signer.Request(t, http.MethodPost, "/hook", body("7"))))
				assert.Equal(t, 2, seen)
			})
		})
	}
}

// The private key must not appear in anything printed from the signer, a
// copy of it included.
func TestPersonalWebhookSigner_PrintsNoSecrets(t *testing.T) {
	s := NewPersonalWebhookSigner(t)
	raw := s.priv.Serialize()
	secrets := []string{
		hex.EncodeToString(raw), new(big.Int).SetBytes(raw).String(), new(big.Int).SetBytes(raw).Text(16),
		base64.StdEncoding.EncodeToString(raw), fmt.Sprint(raw), fmt.Sprint(s.priv.Key),
	}
	for _, v := range []any{s, *s} {
		var out []string
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%q", "%x"} {
			out = append(out, fmt.Sprintf(verb, v))
		}
		var text, js bytes.Buffer
		slog.New(slog.NewTextHandler(&text, nil)).Info("signer", "s", v)
		slog.New(slog.NewJSONHandler(&js, nil)).Info("signer", "s", v)
		for _, o := range append(out, text.String(), js.String()) {
			assert.Contains(t, o, "***")
			assert.Contains(t, o, s.KeyID())
			for _, secret := range secrets {
				assert.NotContains(t, o, secret)
			}
		}
	}
	assert.NotContains(t, fmt.Sprintf("%+v", PersonalWebhookSigner{}), "***", "no key")
}
