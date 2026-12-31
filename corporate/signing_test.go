package corporate

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

type signingMaker struct {
	maker *auth.CorpAuthMaker
	pub   *ecdsa.PublicKey
}

// newSigningMaker returns a real corporate signer for a fresh key and
// that key's public half, taken from the key itself and not from the
// signer, so a test can check the signer.
func newSigningMaker(t *testing.T) signingMaker {
	t.Helper()
	priv, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	d := priv.Key.Bytes()
	der, err := asn1.Marshal(struct {
		Version    int
		PrivateKey []byte
		Curve      asn1.ObjectIdentifier `asn1:"explicit,tag:0"`
	}{1, d[:], asn1.ObjectIdentifier{1, 3, 132, 0, 10}})
	require.NoError(t, err)

	m, err := auth.NewCorpAuthMaker(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	require.NoError(t, err)

	return signingMaker{maker: m, pub: priv.PubKey().ToECDSA()}
}

func newSignedClient(t *testing.T, m auth.CorpAuthMakerAPI, h http.HandlerFunc, opts ...monobank.Option) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(m, append([]monobank.Option{monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client())}, opts...)...)
	require.NoError(t, err)

	return c
}

type seenRequest struct {
	path, requestID, permissions, keyID string
	verified                            bool
}

// verifyingServer checks X-Sign the way the spec describes it: over
// X-Time + X-Request-Id or X-Permissions + the path exactly as it was
// received, without the query.
func verifyingServer(m signingMaker, body func(*http.Request) string) (handler http.HandlerFunc, seen func() []seenRequest) {
	var (
		mu  sync.Mutex
		got []seenRequest
	)
	handler = func(w http.ResponseWriter, r *http.Request) {
		path, _, _ := strings.Cut(r.RequestURI, "?")
		actor := r.Header.Get("X-Request-Id") + r.Header.Get("X-Permissions")
		sig, err := base64.StdEncoding.DecodeString(r.Header.Get("X-Sign"))
		hash := sha256.Sum256([]byte(r.Header.Get("X-Time") + actor + path))
		mu.Lock()
		got = append(got, seenRequest{
			path:        path,
			requestID:   r.Header.Get("X-Request-Id"),
			permissions: r.Header.Get("X-Permissions"),
			keyID:       r.Header.Get("X-Key-Id"),
			verified:    err == nil && ecdsa.VerifyASN1(m.pub, hash[:], sig),
		})
		mu.Unlock()
		_, _ = w.Write([]byte(body(r)))
	}

	seen = func() []seenRequest {
		mu.Lock()
		defer mu.Unlock()

		return append([]seenRequest(nil), got...)
	}

	return handler, seen
}

// C13: every corporate endpoint, through the real client path, sends an
// X-Sign that verifies with the public key over the path the server
// received, and the actor header the endpoint needs.
func TestEveryEndpointSignatureVerifies(t *testing.T) {
	m := newSigningMaker(t)
	h, seen := verifyingServer(m, func(r *http.Request) string {
		if strings.HasPrefix(r.URL.Path, "/personal/statement/") {
			return `[]`
		}
		if r.URL.Path == "/personal/client-info" {
			return `{"fName":"test","permissions":"d"}` // MonoID refuses a response without monoID data.
		}
		if r.URL.Path == "/personal/auth/request" && r.Method == http.MethodGet {
			return `{}`
		}

		// What some answer requires.
		return `{"tokenRequestId":"rq-1","acceptUrl":"https://a","id":"k","grants":[],"status":"New","keyId":"k","requestId":"sig-1","renameRequest":{"status":"canceled"},"deeplink":"https://d"}`
	})
	c := newSignedClient(t, m.maker, h)
	ctx := context.Background()
	from := time.Unix(1_546_304_461, 0)

	calls := []struct {
		name, path, requestID, permissions string
		call                               func() error
	}{
		{"Auth", "/personal/auth/request", "", "sp", func() error {
			_, err := c.Auth(ctx, "https://example.com/cb", auth.PermSt, auth.PermPI)

			return err
		}},
		{"Auth without permissions", "/personal/auth/request", "", "", func() error {
			_, err := c.Auth(ctx, "")

			return err
		}},
		{"CheckAuth", "/personal/auth/request", "rq-1", "", func() error { return c.CheckAuth(ctx, "rq-1") }},
		{"CheckAuthStatus", "/personal/auth/request", "rq-1", "", func() error {
			_, err := c.CheckAuthStatus(ctx, "rq-1")

			return err
		}},
		{"Grants", "/personal/corp/grants", "", "", func() error {
			_, err := c.Grants(ctx, 50, "a+b/=&")
			return err
		}},
		{"RevokeGrant", "/personal/corp/grants/revoke", "", "", func() error {
			_, err := c.RevokeGrant(ctx, "sig-1")

			return err
		}},
		{"MonoID", "/personal/client-info", "rq-1", "", func() error {
			_, err := c.MonoID(ctx, "rq-1")
			return err
		}},
		{"ClientInfo", "/personal/client-info", "rq-1", "", func() error {
			_, err := c.ClientInfo(ctx, "rq-1")

			return err
		}},
		{"Transactions", "/personal/statement/acc-1_x/1546304461/1546306461", "rq-1", "", func() error {
			_, err := c.Transactions(ctx, "rq-1", "acc-1_x", from, from.Add(2000*time.Second))

			return err
		}},
		{"Transactions without to", "/personal/statement/0/1546304461", "rq-1", "", func() error {
			_, err := c.Transactions(ctx, "rq-1", "0", from, time.Time{})

			return err
		}},
		{"GetSettings", "/personal/corp/settings", "", "", func() error {
			_, err := c.GetSettings(ctx)

			return err
		}},
		{"RenameCancel", "/personal/corp/rename/cancel", "", "", func() error {
			_, err := c.RenameCancel(ctx)

			return err
		}},
		{"SetWebHook", "/personal/corp/webhook", "", "", func() error { return c.SetWebHook(ctx, "https://example.com/hook") }},
		{"DeleteWebHook", "/personal/corp/webhook", "", "", func() error { return c.DeleteWebHook(ctx) }},
		{"Register", "/personal/auth/registration", "", "", func() error {
			in := validRegistration()
			in.Pubkey = nil
			_, err := c.Register(ctx, in)

			return err
		}},
		{"RegistrationStatus", "/personal/auth/registration/status", "", "", func() error {
			_, err := c.RegistrationStatus(ctx, nil)

			return err
		}},
		{"RegistrationCancel", "/personal/auth/registration/cancel", "", "", func() error {
			_, err := c.RegistrationCancel(ctx, nil)

			return err
		}},
		{"SignatureCreate", "/personal/signature/create", "", "", func() error {
			_, err := c.SignatureCreate(ctx, &SignatureCreateRequest{Documents: []Document{goodDocument()}})

			return err
		}},
		{"SignatureStatus", "/personal/signature/status", "", "", func() error {
			_, err := c.SignatureStatus(ctx, "sig-1")

			return err
		}},
		{"SignatureCancel", "/personal/signature/cancel", "", "", func() error { return c.SignatureCancel(ctx, "sig-1") }},
	}
	for _, tc := range calls {
		require.NoError(t, tc.call(), tc.name)
	}

	got := seen()
	require.Len(t, got, len(calls))
	for i, tc := range calls {
		assert.Equal(t, tc.path, got[i].path, tc.name)
		assert.Equal(t, tc.requestID, got[i].requestID, tc.name)
		assert.Equal(t, tc.permissions, got[i].permissions, tc.name)
		wantKeyID := m.maker.KeyID
		if strings.HasPrefix(tc.path, "/personal/auth/registration") {
			wantKeyID = "" // the spec: not needed there
		}
		assert.Equal(t, wantKeyID, got[i].keyID, tc.name)
		assert.True(t, got[i].verified, "%s: X-Sign does not verify over %q", tc.name, got[i].path)
	}
}

// C1 with the real signer: both attempts of a retried request carry a
// signature that verifies.
func TestRetriedRequestSignatureVerifies(t *testing.T) {
	m := newSigningMaker(t)
	var (
		mu sync.Mutex
		n  int
	)
	h, seen := verifyingServer(m, func(*http.Request) string { return `{"permissions":"p"}` })
	c := newSignedClient(t, m.maker, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		first := n == 1
		mu.Unlock()
		if first {
			// Record the attempt, then fail it.
			h(httptest.NewRecorder(), r)
			w.WriteHeader(http.StatusBadGateway)

			return
		}
		h(w, r)
	}, monobank.WithRetry(2, time.Millisecond, time.Millisecond))

	_, err := c.ClientInfo(context.Background(), "rq-1")
	require.NoError(t, err)
	got := seen()
	require.Len(t, got, 2)
	for _, s := range got {
		assert.True(t, s.verified)
		assert.Equal(t, "rq-1", s.requestID)
	}
}
