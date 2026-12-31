package monobanktest

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha1" //nolint:gosec // an id of the key, not a protection
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"testing"
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	secp256k1ecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// PersonalWebhookSigner signs webhooks the way the bank signs those of the
// personal and the corporate API, so a test can drive a receiver without
// the bank: webhook.NewHandler or corporate.NewBankRequestHandler. It has a
// secp256k1 key pair of its own. X-Sign is base64 of the 64-byte signature
// (r, then s) over the SHA-256 of the body, and X-Key-Id the id of the key:
// https://api.monobank.ua/docs/corporate.html, under GET /bank/sync. The
// documentation of the personal API does not describe the signature: see the
// package webhook.
//
// The receiver gets the public key from the signer itself, which is a
// webhook.KeyProvider and a corporate.BankKeyProvider, or from a [Server]
// with [Server.WithPersonalWebhookKey].
//
//	signer := monobanktest.NewPersonalWebhookSigner(t)
//	h, err := webhook.NewHandler(ctx, webhook.Options{Keys: signer, OnEvent: onEvent})
//	...
//	h.ServeHTTP(rec, signer.Request(t, "POST", "/hook", body))
//
// Every signer has another key and another key id. For a change of the
// bank's key make a second signer and serve its key instead. The receivers
// ask for the key again 30 s after they last got it at the earliest, and
// answer 503 until then. A fast test of such a change runs in
// testing/synctest with a small Keys of its own that switches the signers:
// a [Server] is a real one and does not work there.
//
// A request of another signer is answered 503 in those 30 s too, because
// the receiver has to ask for the key first. To test a wrong signature, set
// X-Key-Id of the other signer's request to this signer's
// [PersonalWebhookSigner.KeyID]: the answer is 401.
//
// The requests to a monoKEP callbackUrl are not signed, and need no signer.
type PersonalWebhookSigner struct {
	priv     *secp256k1.PrivateKey
	keyID    string
	keyField string // base64 of the uncompressed point: serverPubKey
}

// NewPersonalWebhookSigner generates a fresh secp256k1 key pair for the
// test. It fails the test (t.Fatalf) when the random source fails.
func NewPersonalWebhookSigner(t testing.TB) *PersonalWebhookSigner {
	t.Helper()
	priv, err := secp256k1.GeneratePrivateKey()
	if err != nil {
		t.Fatalf("monobanktest: generate secp256k1 key: %v", err)
	}

	return signerOf(priv)
}

func signerOf(priv *secp256k1.PrivateKey) *PersonalWebhookSigner {
	point := priv.PubKey().SerializeUncompressed()

	return &PersonalWebhookSigner{
		priv:     priv,
		keyID:    keyIDOf(point),
		keyField: base64.StdEncoding.EncodeToString(point),
	}
}

// keyIDOf is the id of the public key whose uncompressed point is point.
func keyIDOf(point []byte) string {
	id := sha1.Sum(point) //nolint:gosec // see the import

	return hex.EncodeToString(id[:])
}

// KeyID is the id of the signer's key: X-Key-Id of its requests, and
// serverKeyId of GET /bank/sync. It is the SHA-1 of the public key (the
// uncompressed point) in hex, as the corporate spec describes.
func (s *PersonalWebhookSigner) KeyID() string { return s.keyID }

// PubKeyField is the public key as serverPubKey of GET /bank/sync has it:
// base64 of the uncompressed point (65 bytes).
func (s *PersonalWebhookSigner) PubKeyField() string { return s.keyField }

// ServerKey returns the signer's public key as [bank.Client.ServerKey]
// returns the bank's, so a signer can be the Keys of a receiver. ServerTime
// is the current time. The error is always nil.
func (s *PersonalWebhookSigner) ServerKey(context.Context) (*bank.ServerKey, error) {
	pub := s.priv.PubKey()

	return &bank.ServerKey{
		ID: s.keyID,
		PubKey: &ecdsa.PublicKey{
			//nolint:staticcheck // SA1019: as in bank, the only way to get an elliptic.Curve of secp256k1.
			Curve: secp256k1.S256(),
			X:     pub.X(),
			Y:     pub.Y(),
		},
		ServerTime: time.Now(),
	}, nil
}

// LogValue implements [slog.LogValuer]: the private key is shown as "***"
// (or empty when nil). It has a value receiver, as does Format, so a copy
// of the signer is masked too.
func (s PersonalWebhookSigner) LogValue() slog.Value {
	priv := ""
	if s.priv != nil {
		priv = "set"
	}

	return slog.GroupValue(
		slog.String("priv", redact.Secret(priv)),
		slog.String("keyID", s.keyID),
		slog.String("keyField", s.keyField),
	)
}

// Format prints, for every verb, the masked view that
// [PersonalWebhookSigner.LogValue] gives slog.
func (s PersonalWebhookSigner) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

// Sign returns the X-Sign header value for body: base64 of the 64-byte
// ECDSA signature, r and s of 32 bytes each.
func (s *PersonalWebhookSigner) Sign(t testing.TB, body []byte) string {
	t.Helper()
	hash := sha256.Sum256(body)
	// The first byte of the compact form is not part of the signature: it
	// is for recovering the public key.
	sig := secp256k1ecdsa.SignCompact(s.priv, hash[:], false)[1:]

	return base64.StdEncoding.EncodeToString(sig)
}

// MarshalBody JSON-encodes v into the bytes of a webhook body. Sign and send
// these bytes: a body marshalled again can differ, and the signature is over
// the exact bytes.
func (s *PersonalWebhookSigner) MarshalBody(t testing.TB, v any) []byte {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("monobanktest: marshal webhook body: %v", err)
	}

	return body
}

// Request builds a request to target carrying body, with the matching X-Sign
// and X-Key-Id, ready for a handler's ServeHTTP. The bank sends POST.
func (s *PersonalWebhookSigner) Request(t testing.TB, method, target string, body []byte) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, target, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("monobanktest: build request: %v", err)
	}
	req.Header.Set("X-Sign", s.Sign(t, body))
	req.Header.Set("X-Key-Id", s.keyID)
	req.Header.Set("Content-Type", "application/json")

	return req
}

// WithPersonalWebhookKey binds GET /bank/sync to the signer's public key, so
// a receiver whose Keys is a bank.Client of this server accepts what the
// signer signs. Called again with another signer, it changes the bank's key.
// Returns the *Server for chaining.
func (s *Server) WithPersonalWebhookKey(signer *PersonalWebhookSigner) *Server {
	return s.WithServerKey(map[string]any{
		"serverKeyId":    signer.keyID,
		"serverPubKey":   signer.keyField,
		"serverTimeMsec": time.Now().UnixMilli(),
	})
}
