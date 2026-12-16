package auth

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// C13: known-answer test. With a fixed key and a fixed X-Time the
// signature must verify with the public key over exactly
// X-Time + actor + path, and over nothing else.
func TestCorp_SetAuth_signatureVerifies(t *testing.T) {
	m, err := NewCorpAuthMaker(secKey)
	require.NoError(t, err)
	require.Equal(t, keyID, m.KeyID, "the public key below belongs to the registered key id")
	m.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	pub := &m.privateKey.PublicKey

	for name, tc := range map[string]struct {
		auth   Authorizer
		method string
		url    string
		signed string
		other  []string
	}{
		"request id": {
			auth: m.New("rq-abc"), method: http.MethodGet,
			url:    "https://api.monobank.ua/personal/client-info",
			signed: "1700000000rq-abc/personal/client-info",
			other: []string{
				"1700000000/personal/client-info",
				"1700000000/personal/client-inforq-abc",
				"rq-abc1700000000/personal/client-info",
			},
		},
		"permissions": {
			auth: m.NewPermissions(PermSt, PermPI), method: http.MethodPost,
			url:    "https://api.monobank.ua/personal/auth/request",
			signed: "1700000000sp/personal/auth/request",
			other:  []string{"1700000000/personal/auth/request", "1700000000ps/personal/auth/request"},
		},
		"no actor, query not signed": {
			auth: m.New(""), method: http.MethodGet,
			url:    "https://api.monobank.ua/personal/signature/status?requestId=r1",
			signed: "1700000000/personal/signature/status",
			other:  []string{"1700000000/personal/signature/status?requestId=r1"},
		},
		"statement path": {
			auth: m.New("rq"), method: http.MethodGet,
			url:    "https://api.monobank.ua/personal/statement/0/1546304461/1546306461",
			signed: "1700000000rq/personal/statement/0/1546304461/1546306461",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := http.NewRequest(tc.method, tc.url, http.NoBody)
			require.NoError(t, err)
			require.NoError(t, tc.auth.SetAuth(r))

			assert.Equal(t, "1700000000", r.Header.Get("X-Time"))
			assert.Equal(t, keyID, r.Header.Get("X-Key-Id"))
			sig, err := base64.StdEncoding.DecodeString(r.Header.Get("X-Sign"))
			require.NoError(t, err)

			assert.True(t, verifies(pub, tc.signed, sig), "signature over %q", tc.signed)
			for _, o := range tc.other {
				assert.False(t, verifies(pub, o, sig), "signature must not verify over %q", o)
			}
		})
	}
}

func verifies(pub *ecdsa.PublicKey, msg string, sig []byte) bool {
	h := sha256.Sum256([]byte(msg))

	return ecdsa.VerifyASN1(pub, h[:], sig)
}

// C12: a letter repeated across the arguments is sent once, in the
// place it first appeared; the bank refuses repeats with 400.
func TestCorpAuthMaker_NewPermissions_dedup(t *testing.T) {
	m, err := NewCorpAuthMaker(secKey)
	require.NoError(t, err)

	for want, perms := range map[string][]Permission{
		"s":   {PermSt, PermSt},
		"psf": {Permission("ps"), PermSt, PermFOP, PermPI},
		"":    {Permission("")},
		"Ss":  {Permission("S"), PermSt},
	} {
		r, err := http.NewRequest(http.MethodPost, "https://api.monobank.ua/personal/auth/request", http.NoBody)
		require.NoError(t, err)
		require.NoError(t, m.NewPermissions(perms...).SetAuth(r))
		assert.Equal(t, want, r.Header.Get("X-Permissions"), "%v", perms)
	}
}
