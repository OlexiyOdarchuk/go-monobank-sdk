package auth

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"testing"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The same key as secKey, rewritten by OpenSSL 4.1.1:
// openssl pkcs8 -topk8 -nocrypt, openssl ec -no_public and
// openssl ec -conv_form compressed.
var (
	secKeyPKCS8 = []byte("-----BEGIN PRIVATE KEY-----\n" +
		"MIGEAgEAMBAGByqGSM49AgEGBSuBBAAKBG0wawIBAQQg/kPKoZbXJQPlhlFLOy+N\n" +
		"Pkj0zW6031piLe5YmAqGy8+hRANCAAQ5f4FR6ljKwGgZHeX1mychc0GbgVgPqbvq\n" +
		"sY+9smdQPXXGb9JCs4AtlgKzRWtZwtM/rRnXF4vD40/4P6tQrkiw\n" +
		"-----END PRIVATE KEY-----\n")
	secKeyNoPublic = []byte("-----BEGIN EC PRIVATE KEY-----\n" +
		"MC4CAQEEIP5DyqGW1yUD5YZRSzsvjT5I9M1utN9aYi3uWJgKhsvPoAcGBSuBBAAK\n" +
		"-----END EC PRIVATE KEY-----\n")
	secKeyCompressed = []byte("-----BEGIN EC PRIVATE KEY-----\n" +
		"MFQCAQEEIP5DyqGW1yUD5YZRSzsvjT5I9M1utN9aYi3uWJgKhsvPoAcGBSuBBAAK\n" +
		"oSQDIgACOX+BUepYysBoGR3l9ZsnIXNBm4FYD6m76rGPvbJnUD0=\n" +
		"-----END EC PRIVATE KEY-----\n")
)

func pemBlock(typ string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
}

// sec1 builds an "EC PRIVATE KEY" block with the given fields, for
// keys that no tool writes on purpose.
func sec1(t *testing.T, d []byte, curve asn1.ObjectIdentifier, pub []byte) []byte {
	t.Helper()
	der, err := asn1.Marshal(ecPrivateKey{
		Version:       ecPrivateKeyVersion,
		PrivateKey:    d,
		NamedCurveOID: curve,
		PublicKey:     asn1.BitString{Bytes: pub, BitLength: 8 * len(pub)},
	})
	require.NoError(t, err)

	return pemBlock(ecPrivateKeyBlockType, der)
}

// C3: every encoding of the same secp256k1 key loads as that key.
func TestNewCorpAuthMaker_acceptedEncodings(t *testing.T) {
	for name, in := range map[string][]byte{
		"SEC1 with parameters block": secKey,
		"PKCS#8":                     secKeyPKCS8,
		"SEC1 without public key":    secKeyNoPublic,
		"SEC1 compressed public key": secKeyCompressed,
	} {
		t.Run(name, func(t *testing.T) {
			m, err := NewCorpAuthMaker(in)
			require.NoError(t, err)
			assert.Equal(t, keyID, m.KeyID)
		})
	}
}

// C3: a key that is not a valid secp256k1 key is refused, and the error
// says why while still matching ErrDecodePrivateKey.
func TestNewCorpAuthMaker_rejectedKeys(t *testing.T) {
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	p256Scalar, err := p256.Bytes()
	require.NoError(t, err)
	p256SEC1, err := x509.MarshalECPrivateKey(p256)
	require.NoError(t, err)
	p256PKCS8, err := x509.MarshalPKCS8PrivateKey(p256)
	require.NoError(t, err)
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	edPKCS8, err := x509.MarshalPKCS8PrivateKey(edKey)
	require.NoError(t, err)

	other, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	mine, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	mineD := mine.Key.Bytes()
	n := secp256k1.Params().N.Bytes()
	tooLong := append([]byte{1}, make([]byte, 32)...)

	for name, tc := range map[string]struct {
		in   []byte
		want error
	}{
		"no key block":    {[]byte("invalid"), ErrNoPrivateKey},
		"public key only": {[]byte("-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n"), ErrNoPrivateKey},
		"P-256 SEC1":      {pemBlock(ecPrivateKeyBlockType, p256SEC1), ErrInvalidEC},
		"P-256 PKCS#8":    {pemBlock(pkcs8PrivateKeyBlockType, p256PKCS8), ErrInvalidEC},
		// Without a stored public key only the curve gives it away.
		"P-256 SEC1 without public key": {
			sec1(t, p256Scalar, asn1.ObjectIdentifier{1, 2, 840, 10045, 3, 1, 7}, nil), ErrInvalidEC,
		},
		"Ed25519 PKCS#8":          {pemBlock(pkcs8PrivateKeyBlockType, edPKCS8), ErrInvalidEC},
		"zero scalar":             {sec1(t, make([]byte, 32), oidSecp256k1, nil), ErrInvalidEC},
		"scalar equal to n":       {sec1(t, n, oidSecp256k1, nil), ErrInvalidEC},
		"scalar longer than 32 B": {sec1(t, tooLong, oidSecp256k1, nil), ErrInvalidPrivateKey},
		"public key of another key": {
			sec1(t, mineD[:], oidSecp256k1, other.PubKey().SerializeUncompressed()), ErrInvalidEC,
		},
		"public key not a point": {sec1(t, mineD[:], oidSecp256k1, []byte{4, 1, 2, 3}), ErrInvalidEC},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := NewCorpAuthMaker(tc.in)
			require.Error(t, err)
			assert.Nil(t, m)
			require.ErrorIs(t, err, ErrDecodePrivateKey)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

// C3: a scalar with leading zero bytes (SEC1 allows them) still loads.
func TestNewCorpAuthMaker_leadingZeros(t *testing.T) {
	d := make([]byte, 32)
	d[31] = 7
	m, err := NewCorpAuthMaker(sec1(t, append([]byte{0, 0}, d...), oidSecp256k1, nil))
	require.NoError(t, err)
	id := sha1.Sum(secp256k1.PrivKeyFromBytes(d).PubKey().SerializeUncompressed())
	assert.Equal(t, hex.EncodeToString(id[:]), m.KeyID)
}
