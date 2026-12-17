package corporate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
)

// bankSigner stands in for the bank: a generated secp256k1 key and its
// id.
type bankSigner struct {
	priv *secp256k1.PrivateKey
	key  *bank.ServerKey
}

func newBankSigner(t *testing.T, id string) bankSigner {
	t.Helper()
	priv, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)

	return bankSigner{priv: priv, key: &bank.ServerKey{ID: id, PubKey: priv.PubKey().ToECDSA()}}
}

// sign returns X-Sign as the spec describes it: base64 of r||s over
// the SHA-256 of body.
func (b bankSigner) sign(body []byte) string {
	digest := sha256.Sum256(body)
	sig := ecdsa.Sign(b.priv, digest[:])
	r, s := sig.R(), sig.S()
	rb, sb := r.Bytes(), s.Bytes()

	return base64.StdEncoding.EncodeToString(append(rb[:], sb[:]...))
}

const testBankKeyID = "bank-key-1"

const callbackBody = `{"requestId":"sig-1","documents":[{"name":"a.pdf","hash":"AB","status":"signed"}]}`

func TestVerifyBankSignature(t *testing.T) {
	bankKey := newBankSigner(t, testBankKeyID)
	other := newBankSigner(t, testBankKeyID)
	body := []byte(callbackBody)
	good := bankKey.sign(body)
	raw, err := base64.StdEncoding.DecodeString(good)
	require.NoError(t, err)
	flipped := append([]byte(nil), raw...)
	flipped[10] ^= 0x01
	changed := []byte(strings.Replace(callbackBody, "signed", "pending", 1))
	digest := sha256.Sum256(body)
	der := ecdsa.Sign(bankKey.priv, digest[:]).Serialize()

	require.NoError(t, VerifyBankSignature(bankKey.key, testBankKeyID, body, good))

	for name, tc := range map[string]struct {
		key   *bank.ServerKey
		keyID string
		body  []byte
		sign  string
		want  error
	}{
		"signed by another key": {other.key, testBankKeyID, body, good, ErrBankSignatureInvalid},
		"changed body":          {bankKey.key, testBankKeyID, changed, good, ErrBankSignatureInvalid},
		"body reformatted":      {bankKey.key, testBankKeyID, append(body, '\n'), good, ErrBankSignatureInvalid},
		"flipped bit":           {bankKey.key, testBankKeyID, body, base64.StdEncoding.EncodeToString(flipped), ErrBankSignatureInvalid},
		"zero signature":        {bankKey.key, testBankKeyID, body, base64.StdEncoding.EncodeToString(make([]byte, 64)), ErrBankSignatureInvalid},
		"missing signature":     {bankKey.key, testBankKeyID, body, "", ErrBankSignatureMissing},
		"not base64":            {bankKey.key, testBankKeyID, body, "%%%", ErrBankSignatureEncoding},
		"DER encoding":          {bankKey.key, testBankKeyID, body, base64.StdEncoding.EncodeToString(der), ErrBankSignatureEncoding},
		"truncated signature":   {bankKey.key, testBankKeyID, body, base64.StdEncoding.EncodeToString(raw[:63]), ErrBankSignatureEncoding},
		"other key id":          {bankKey.key, "bank-key-2", body, good, ErrBankKeyIDMismatch},
		"empty key id":          {bankKey.key, "", body, good, ErrBankKeyIDMismatch},
		"nil key":               {nil, testBankKeyID, body, good, ErrBankPubKeyMissing},
		"key without pubkey":    {&bank.ServerKey{ID: testBankKeyID}, testBankKeyID, body, good, ErrBankPubKeyMissing},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, VerifyBankSignature(tc.key, tc.keyID, tc.body, tc.sign), tc.want)
		})
	}
}

// fakeKeys returns keys in turn, the last one again once they run out.
type fakeKeys struct {
	mu    sync.Mutex
	keys  []*bank.ServerKey
	err   error
	calls int
}

func (f *fakeKeys) ServerKey(context.Context) (*bank.ServerKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	i := min(f.calls, len(f.keys)) - 1

	return f.keys[i], nil
}

func (f *fakeKeys) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.calls
}

type handlerRun struct {
	h      *BankRequestHandler
	keys   *fakeKeys
	mu     sync.Mutex
	bodies []string
	errs   []error
	fail   error
}

func newHandlerRun(t *testing.T, keys ...*bank.ServerKey) *handlerRun {
	t.Helper()
	run := &handlerRun{keys: &fakeKeys{keys: keys}}
	h, err := NewBankRequestHandler(BankRequestOptions{
		Keys: run.keys,
		OnRequest: func(_ context.Context, body []byte) error {
			run.mu.Lock()
			defer run.mu.Unlock()
			run.bodies = append(run.bodies, string(body))

			return run.fail
		},
		OnError: func(err error) {
			run.mu.Lock()
			defer run.mu.Unlock()
			run.errs = append(run.errs, err)
		},
		MaxBodyBytes: 4096,
	})
	require.NoError(t, err)
	run.h = h

	return run
}

func (run *handlerRun) post(body, keyID, sign string) int {
	req := httptest.NewRequest(http.MethodPost, "/mono/corp", strings.NewReader(body))
	if keyID != "" {
		req.Header.Set("X-Key-Id", keyID)
	}
	if sign != "" {
		req.Header.Set("X-Sign", sign)
	}
	rec := httptest.NewRecorder()
	run.h.ServeHTTP(rec, req)

	return rec.Code
}

func (run *handlerRun) delivered() []string {
	run.mu.Lock()
	defer run.mu.Unlock()

	return append([]string(nil), run.bodies...)
}

func (run *handlerRun) lastError() error {
	run.mu.Lock()
	defer run.mu.Unlock()
	if len(run.errs) == 0 {
		return nil
	}

	return run.errs[len(run.errs)-1]
}

func TestBankRequestHandler_delivers(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	run := newHandlerRun(t, b.key)
	require.NoError(t, run.h.Warm(context.Background()))
	assert.Equal(t, testBankKeyID, run.h.KeyID())

	event := `{"type":"StatementItem","data":{"account":"kKGVoZuHWzqVoZuH","statementItem":{"id":"op-1"}}}`
	assert.Equal(t, http.StatusOK, run.post(event, testBankKeyID, b.sign([]byte(event))))
	assert.Equal(t, http.StatusOK, run.post(callbackBody, testBankKeyID, b.sign([]byte(callbackBody))))
	assert.Equal(t, []string{event, callbackBody}, run.delivered(), "the body is passed on as received")
	assert.Equal(t, 1, run.keys.count())
}

// The body is not parsed before the signature check: a signed body that
// is not JSON is delivered, an unsigned one is refused with 401.
func TestBankRequestHandler_verifiesBeforeParsing(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	run := newHandlerRun(t, b.key)

	assert.Equal(t, http.StatusUnauthorized, run.post("{not json", testBankKeyID, b.sign([]byte("{other"))))
	assert.Empty(t, run.delivered())
	assert.Equal(t, http.StatusOK, run.post("{not json", testBankKeyID, b.sign([]byte("{not json"))))
	assert.Equal(t, []string{"{not json"}, run.delivered())
}

func TestBankRequestHandler_refuses(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	stranger := newBankSigner(t, testBankKeyID)
	good := b.sign([]byte(callbackBody))
	for name, tc := range map[string]struct {
		keyID, sign string
		want        error
	}{
		"another key's signature": {testBankKeyID, stranger.sign([]byte(callbackBody)), ErrBankSignatureInvalid},
		"changed signature":       {testBankKeyID, b.sign([]byte(callbackBody + " ")), ErrBankSignatureInvalid},
		"no signature":            {testBankKeyID, "", ErrBankSignatureMissing},
		"no key id":               {"", good, ErrBankKeyIDMismatch},
		"DER signature":           {testBankKeyID, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x30}, 70)), ErrBankSignatureEncoding},
	} {
		t.Run(name, func(t *testing.T) {
			run := newHandlerRun(t, b.key)
			assert.Equal(t, http.StatusUnauthorized, run.post(callbackBody, tc.keyID, tc.sign))
			assert.Empty(t, run.delivered())
			require.ErrorIs(t, run.lastError(), tc.want)
		})
	}
}

// An unsigned request does not cost a key fetch.
func TestBankRequestHandler_unsignedDoesNotFetchKey(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	run := newHandlerRun(t, b.key)

	assert.Equal(t, http.StatusUnauthorized, run.post(callbackBody, testBankKeyID, ""))
	assert.Equal(t, 0, run.keys.count())
}

// The bank sends a POST without a body when the webhook is set.
func TestBankRequestHandler_emptyBodyIsAcknowledged(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	run := newHandlerRun(t, b.key)

	assert.Equal(t, http.StatusOK, run.post("", "", ""))
	assert.Empty(t, run.delivered())
	assert.Equal(t, 0, run.keys.count())
}

func TestBankRequestHandler_rotatedKey(t *testing.T) {
	old := newBankSigner(t, testBankKeyID)
	rotated := newBankSigner(t, "bank-key-2")
	run := newHandlerRun(t, old.key, rotated.key)
	now := time.Now()
	run.h.keys.Now = func() time.Time { return now }
	require.NoError(t, run.h.Warm(context.Background()))

	// Within the refresh interval after Warm the key cannot be fetched
	// again: 503, so the bank retries.
	sign := rotated.sign([]byte(callbackBody))
	assert.Equal(t, http.StatusServiceUnavailable, run.post(callbackBody, "bank-key-2", sign))
	assert.Empty(t, run.delivered())

	now = now.Add(keycache.RefreshInterval)
	assert.Equal(t, http.StatusOK, run.post(callbackBody, "bank-key-2", sign))
	assert.Equal(t, []string{callbackBody}, run.delivered())
	assert.Equal(t, "bank-key-2", run.h.KeyID())
	assert.Equal(t, 2, run.keys.count())

	// A key id the fresh key does not have is refused once the key was
	// fetched after the request arrived.
	now = now.Add(keycache.RefreshInterval)
	assert.Equal(t, http.StatusUnauthorized, run.post(callbackBody, "bank-key-3", sign))
	require.ErrorIs(t, run.lastError(), ErrBankKeyIDMismatch)
}

func TestBankRequestHandler_keyUnavailable(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	run := newHandlerRun(t, b.key)
	run.keys.err = errors.New("bank is down")

	assert.Equal(t, http.StatusServiceUnavailable, run.post(callbackBody, testBankKeyID, b.sign([]byte(callbackBody))))
	assert.Empty(t, run.delivered())
	require.Error(t, run.h.Warm(context.Background()))
}

func TestBankRequestHandler_onRequestError(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	run := newHandlerRun(t, b.key)
	run.fail = errors.New("queue full")

	assert.Equal(t, http.StatusInternalServerError, run.post(callbackBody, testBankKeyID, b.sign([]byte(callbackBody))))
	require.ErrorContains(t, run.lastError(), "queue full")
}

func TestBankRequestHandler_bodyTooLarge(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	run := newHandlerRun(t, b.key)
	big := strings.Repeat("x", 4097)

	assert.Equal(t, http.StatusRequestEntityTooLarge, run.post(big, testBankKeyID, b.sign([]byte(big))))
	assert.Empty(t, run.delivered())
	var mbe *http.MaxBytesError
	require.ErrorAs(t, run.lastError(), &mbe)
}

func TestBankRequestHandler_methodNotAllowed(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	run := newHandlerRun(t, b.key)
	rec := httptest.NewRecorder()
	run.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mono/corp", http.NoBody))

	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestNewBankRequestHandler_options(t *testing.T) {
	_, err := NewBankRequestHandler(BankRequestOptions{OnRequest: func(context.Context, []byte) error { return nil }})
	require.ErrorIs(t, err, ErrNilBankKeyProvider)
	_, err = NewBankRequestHandler(BankRequestOptions{Keys: &fakeKeys{}})
	require.ErrorIs(t, err, ErrNilOnRequest)

	var zero BankRequestHandler
	rec := httptest.NewRecorder()
	zero.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}")))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.ErrorIs(t, zero.Warm(context.Background()), ErrNilBankKeyProvider)
}
