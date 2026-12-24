package auth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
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

// Keys written with explicit curve parameters by OpenSSL 4.1.1
// (openssl ec -param_enc explicit, with and without -no_public, then
// openssl pkcs8 -topk8 -nocrypt): the secp256k1 key above and a
// throwaway P-256 test key.
var (
	secKeyExplicit = []byte("-----BEGIN EC PRIVATE KEY-----\n" +
		"MIIBUQIBAQQg/kPKoZbXJQPlhlFLOy+NPkj0zW6031piLe5YmAqGy8+ggeMwgeAC\n" +
		"AQEwLAYHKoZIzj0BAQIhAP////////////////////////////////////7///wv\n" +
		"MEQEIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAABCAAAAAAAAAAAAAA\n" +
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAABwRBBHm+Zn753LusVaBilc6HCwcCm/zbLc4o\n" +
		"2VnygVsW+BeYSDradyajxGVdpPv8DhEIqP0XtEimhVQZnEfQj/sQ1LgCIQD/////\n" +
		"///////////////+uq7c5q9IoDu/0l6M0DZBQQIBAaFEA0IABDl/gVHqWMrAaBkd\n" +
		"5fWbJyFzQZuBWA+pu+qxj72yZ1A9dcZv0kKzgC2WArNFa1nC0z+tGdcXi8PjT/g/\n" +
		"q1CuSLA=\n" +
		"-----END EC PRIVATE KEY-----\n")
	secKeyExplicitNoPublic = []byte("-----BEGIN EC PRIVATE KEY-----\n" +
		"MIIBCwIBAQQg/kPKoZbXJQPlhlFLOy+NPkj0zW6031piLe5YmAqGy8+ggeMwgeAC\n" +
		"AQEwLAYHKoZIzj0BAQIhAP////////////////////////////////////7///wv\n" +
		"MEQEIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAABCAAAAAAAAAAAAAA\n" +
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAABwRBBHm+Zn753LusVaBilc6HCwcCm/zbLc4o\n" +
		"2VnygVsW+BeYSDradyajxGVdpPv8DhEIqP0XtEimhVQZnEfQj/sQ1LgCIQD/////\n" +
		"///////////////+uq7c5q9IoDu/0l6M0DZBQQIBAQ==\n" +
		"-----END EC PRIVATE KEY-----\n")
	secKeyExplicitPKCS8 = []byte("-----BEGIN PRIVATE KEY-----\n" +
		"MIIBYQIBADCB7AYHKoZIzj0CATCB4AIBATAsBgcqhkjOPQEBAiEA////////////\n" +
		"/////////////////////////v///C8wRAQgAAAAAAAAAAAAAAAAAAAAAAAAAAAA\n" +
		"AAAAAAAAAAAAAAAEIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAHBEEE\n" +
		"eb5mfvncu6xVoGKVzocLBwKb/NstzijZWfKBWxb4F5hIOtp3JqPEZV2k+/wOEQio\n" +
		"/Re0SKaFVBmcR9CP+xDUuAIhAP////////////////////66rtzmr0igO7/SXozQ\n" +
		"NkFBAgEBBG0wawIBAQQg/kPKoZbXJQPlhlFLOy+NPkj0zW6031piLe5YmAqGy8+h\n" +
		"RANCAAQ5f4FR6ljKwGgZHeX1mychc0GbgVgPqbvqsY+9smdQPXXGb9JCs4AtlgKz\n" +
		"RWtZwtM/rRnXF4vD40/4P6tQrkiw\n" +
		"-----END PRIVATE KEY-----\n")
	p256Explicit = []byte("-----BEGIN EC PRIVATE KEY-----\n" +
		"MIIBaAIBAQQg6yWHmnv+9oCu01pJSEeoGZ9eXUDBC4xjBRN2HMNDdMiggfowgfcC\n" +
		"AQEwLAYHKoZIzj0BAQIhAP////8AAAABAAAAAAAAAAAAAAAA////////////////\n" +
		"MFsEIP////8AAAABAAAAAAAAAAAAAAAA///////////////8BCBaxjXYqjqT57Pr\n" +
		"vVV2mIa8ZR0GsMxTsPY7zjw+J9JgSwMVAMSdNgiG5wSTamZ44ROdJreBn36QBEEE\n" +
		"axfR8uEsQkf4vOblY6RA8ncDfYEt6zOg9KE5RdiYwpZP40Li/hp/m47n60p8D54W\n" +
		"K84zV2sxXs7LtkBoN79R9QIhAP////8AAAAA//////////+85vqtpxeehPO5ysL8\n" +
		"YyVRAgEBoUQDQgAEz97appdrOlb3mVjQMNP1skPFz3v0yiCNGoAPGputYmlz38sb\n" +
		"e5nSOHx3mh2t6ONjtcDsO1wq0STyvh6eWq2KKA==\n" +
		"-----END EC PRIVATE KEY-----\n")
	p256ExplicitNoPublic = []byte("-----BEGIN EC PRIVATE KEY-----\n" +
		"MIIBIgIBAQQg6yWHmnv+9oCu01pJSEeoGZ9eXUDBC4xjBRN2HMNDdMiggfowgfcC\n" +
		"AQEwLAYHKoZIzj0BAQIhAP////8AAAABAAAAAAAAAAAAAAAA////////////////\n" +
		"MFsEIP////8AAAABAAAAAAAAAAAAAAAA///////////////8BCBaxjXYqjqT57Pr\n" +
		"vVV2mIa8ZR0GsMxTsPY7zjw+J9JgSwMVAMSdNgiG5wSTamZ44ROdJreBn36QBEEE\n" +
		"axfR8uEsQkf4vOblY6RA8ncDfYEt6zOg9KE5RdiYwpZP40Li/hp/m47n60p8D54W\n" +
		"K84zV2sxXs7LtkBoN79R9QIhAP////8AAAAA//////////+85vqtpxeehPO5ysL8\n" +
		"YyVRAgEB\n" +
		"-----END EC PRIVATE KEY-----\n")
	p256ExplicitPKCS8 = []byte("-----BEGIN PRIVATE KEY-----\n" +
		"MIIBMwIBADCCAQMGByqGSM49AgEwgfcCAQEwLAYHKoZIzj0BAQIhAP////8AAAAB\n" +
		"AAAAAAAAAAAAAAAA////////////////MFsEIP////8AAAABAAAAAAAAAAAAAAAA\n" +
		"///////////////8BCBaxjXYqjqT57PrvVV2mIa8ZR0GsMxTsPY7zjw+J9JgSwMV\n" +
		"AMSdNgiG5wSTamZ44ROdJreBn36QBEEEaxfR8uEsQkf4vOblY6RA8ncDfYEt6zOg\n" +
		"9KE5RdiYwpZP40Li/hp/m47n60p8D54WK84zV2sxXs7LtkBoN79R9QIhAP////8A\n" +
		"AAAA//////////+85vqtpxeehPO5ysL8YyVRAgEBBCcwJQIBAQQg6yWHmnv+9oCu\n" +
		"01pJSEeoGZ9eXUDBC4xjBRN2HMNDdMg=\n" +
		"-----END PRIVATE KEY-----\n")
)

func pemBlock(typ string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
}

// sec1 builds an "EC PRIVATE KEY" block with the given fields, for
// keys that no tool writes on purpose.
func sec1(t *testing.T, d []byte, curve asn1.ObjectIdentifier, pub []byte) []byte {
	t.Helper()
	der, err := asn1.Marshal(struct {
		Version       int
		PrivateKey    []byte
		NamedCurveOID asn1.ObjectIdentifier `asn1:"optional,explicit,tag:0"`
		PublicKey     asn1.BitString        `asn1:"optional,explicit,tag:1"`
	}{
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
		// Explicit parameters equal to secp256k1 load as before.
		"SEC1 explicit parameters":                    secKeyExplicit,
		"SEC1 explicit parameters without public key": secKeyExplicitNoPublic,
		"PKCS#8 explicit parameters":                  secKeyExplicitPKCS8,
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
		"Ed25519 PKCS#8": {pemBlock(pkcs8PrivateKeyBlockType, edPKCS8), ErrInvalidEC},
		// Explicit parameters of another curve: without a check they
		// decode to no curve and no public key, and the P-256 scalar
		// loads as a different secp256k1 key.
		"P-256 explicit parameters":                    {p256Explicit, ErrInvalidEC},
		"P-256 explicit parameters without public key": {p256ExplicitNoPublic, ErrInvalidEC},
		"P-256 explicit parameters PKCS#8":             {p256ExplicitPKCS8, ErrInvalidEC},
		"secp256k1 explicit, generator changed":        {explicitWith(t, "G"), ErrInvalidEC},
		"secp256k1 explicit, b changed":                {explicitWith(t, "b"), ErrInvalidEC},
		"secp256k1 explicit, order changed":            {explicitWith(t, "n"), ErrInvalidEC},
		"secp256k1 explicit, prime changed":            {explicitWith(t, "p"), ErrInvalidEC},
		"implicitCA parameters": {
			pemBlock(ecPrivateKeyBlockType, mustMarshal(t, rawSEC1{1, mineD[:], asn1.RawValue{
				Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: []byte{0x05, 0x00}, // [0] { NULL }
			}})), ErrInvalidEC,
		},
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

// rawSEC1 builds an "EC PRIVATE KEY" with any curve parameters.
type rawSEC1 struct {
	Version    int
	PrivateKey []byte
	Params     asn1.RawValue
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	der, err := asn1.Marshal(v)
	require.NoError(t, err)

	return der
}

// explicitWith returns the secp256k1 test key with explicit parameters,
// one of which is changed, so each comparison is exercised on its own.
func explicitWith(t *testing.T, field string) []byte {
	t.Helper()
	block, _ := pem.Decode(secKeyExplicitNoPublic)
	require.NotNil(t, block)
	var k struct {
		Version    int
		PrivateKey []byte
		Params     specifiedECDomain `asn1:"explicit,tag:0"`
	}
	_, err := asn1.Unmarshal(block.Bytes, &k)
	require.NoError(t, err)
	switch field {
	case "G":
		k.Params.Base = secp256k1.NewPrivateKey(new(secp256k1.ModNScalar).SetInt(2)).PubKey().SerializeUncompressed()
	case "b":
		k.Params.Curve.B = []byte{5}
	case "p":
		k.Params.FieldID.Prime = new(big.Int).Sub(k.Params.FieldID.Prime, big.NewInt(2))
	case "n":
		k.Params.Order = new(big.Int).Sub(k.Params.Order, big.NewInt(2))
	}

	return pemBlock(ecPrivateKeyBlockType, mustMarshal(t, k))
}

// sec1Fields returns the elements of a SEC1 key made for the test, in
// their order: version, scalar, [0] with the curve, [1] with the public
// key. With explicit, the curve is given by its parameters.
func sec1Fields(t *testing.T, explicit bool) (fields [4][]byte, keyID string) {
	t.Helper()
	k, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	d := k.Key.Bytes()
	point := k.PubKey().SerializeUncompressed()
	curve := mustMarshal(t, oidSecp256k1)
	if explicit {
		params := secp256k1.Params()
		curve = mustMarshal(t, specifiedECDomain{
			Version:  1,
			FieldID:  ecFieldID{FieldType: oidPrimeField, Prime: params.P},
			Curve:    ecCurve{A: make([]byte, 32), B: append(make([]byte, 31), 7)},
			Base:     secp256k1.NewPrivateKey(new(secp256k1.ModNScalar).SetInt(1)).PubKey().SerializeUncompressed(),
			Order:    params.N,
			Cofactor: big.NewInt(1),
		})
	}
	id := sha1.Sum(point)

	return [4][]byte{
		mustMarshal(t, ecPrivateKeyVersion),
		mustMarshal(t, d[:]),
		tagged(t, 0, curve),
		tagged(t, 1, mustMarshal(t, asn1.BitString{Bytes: point, BitLength: 8 * len(point)})),
	}, hex.EncodeToString(id[:])
}

// tagged wraps DER in a constructed context-specific tag.
func tagged(t *testing.T, tag int, der []byte) []byte {
	t.Helper()

	return mustMarshal(t, asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: tag, IsCompound: true, Bytes: der})
}

func sequence(t *testing.T, elements ...[]byte) []byte {
	t.Helper()

	return mustMarshal(t, asn1.RawValue{
		Class: asn1.ClassUniversal, Tag: asn1.TagSequence, IsCompound: true, Bytes: bytes.Join(elements, nil),
	})
}

// pkcs8Block wraps a SEC1 key in PKCS#8, with after following the
// private key.
func pkcs8Block(t *testing.T, sec1 []byte, after ...[]byte) []byte {
	t.Helper()
	elements := [][]byte{
		mustMarshal(t, 0),
		sequence(t, mustMarshal(t, oidPublicKeyECDSA), mustMarshal(t, oidSecp256k1)),
		mustMarshal(t, sec1),
	}

	return pemBlock(pkcs8PrivateKeyBlockType, sequence(t, append(elements, after...)...))
}

// Every combination of the optional SEC1 fields loads, on its own and in
// PKCS#8.
func TestNewCorpAuthMaker_optionalFields(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		f, id := sec1Fields(t, explicit)
		for name, der := range map[string][]byte{
			"curve and public key": sequence(t, f[:]...),
			"curve":                sequence(t, f[:3]...),
			"public key":           sequence(t, f[0], f[1], f[3]),
			"neither":              sequence(t, f[:2]...),
		} {
			for format, in := range map[string][]byte{
				"SEC1":   pemBlock(ecPrivateKeyBlockType, der),
				"PKCS#8": pkcs8Block(t, der),
				"PKCS#8 with attributes": pkcs8Block(t, der, tagged(t, 0, sequence(t,
					mustMarshal(t, asn1.ObjectIdentifier{1, 2, 3})))),
			} {
				t.Run(fmt.Sprintf("%s, %s, explicit=%t", format, name, explicit), func(t *testing.T) {
					m, err := NewCorpAuthMaker(in)
					require.NoError(t, err)
					assert.Equal(t, id, m.KeyID)
				})
			}
		}
	}
}

// A SEC1 key with an element that is not one of its fields, or is out of
// its place, is refused, on its own and in PKCS#8.
func TestNewCorpAuthMaker_leftoverElements(t *testing.T) {
	unknown := mustMarshal(t, []byte{1})
	for _, explicit := range []bool{false, true} {
		f, _ := sec1Fields(t, explicit)
		version, scalar, curve, pub := f[0], f[1], f[2], f[3]
		for name, der := range map[string][]byte{
			"second [0]":                          sequence(t, version, scalar, curve, curve, pub),
			"second [0], no public key":           sequence(t, version, scalar, curve, curve),
			"second [1]":                          sequence(t, version, scalar, curve, pub, pub),
			"unknown before [0]":                  sequence(t, version, scalar, unknown, curve, pub),
			"unknown before [1]":                  sequence(t, version, scalar, curve, unknown, pub),
			"unknown before [1], no curve":        sequence(t, version, scalar, unknown, pub),
			"unknown after [1]":                   sequence(t, version, scalar, curve, pub, unknown),
			"unknown after [1], no curve":         sequence(t, version, scalar, pub, unknown),
			"unknown after [0], no public key":    sequence(t, version, scalar, curve, unknown),
			"unknown after the scalar":            sequence(t, version, scalar, unknown),
			"unknown tag [2] after [1]":           sequence(t, version, scalar, curve, pub, tagged(t, 2, unknown)),
			"two unknown after [1]":               sequence(t, version, scalar, curve, pub, unknown, unknown),
			"[1] before [0]":                      sequence(t, version, scalar, pub, curve),
			"a byte that is no element after [1]": sequence(t, version, scalar, curve, pub, []byte{0}),
		} {
			for format, in := range map[string][]byte{
				"SEC1":   pemBlock(ecPrivateKeyBlockType, der),
				"PKCS#8": pkcs8Block(t, der),
			} {
				t.Run(fmt.Sprintf("%s, %s, explicit=%t", format, name, explicit), func(t *testing.T) {
					m, err := NewCorpAuthMaker(in)
					require.ErrorIs(t, err, ErrDecodePrivateKey)
					require.ErrorContains(t, err, "leftover elements")
					assert.Nil(t, m)
				})
			}
		}
	}
}

// A public key field that holds no valid point of the scalar is refused,
// an empty one too: the field is there, so it must match.
func TestNewCorpAuthMaker_storedPublicKeyIsChecked(t *testing.T) {
	f, _ := sec1Fields(t, false)
	other, _ := sec1Fields(t, false)
	for name, pub := range map[string][]byte{
		"empty BIT STRING":                 tagged(t, 1, []byte{asn1.TagBitString, 1, 0}),
		"one zero byte, point at infinity": tagged(t, 1, []byte{asn1.TagBitString, 2, 0, 0}),
		"key of another scalar":            other[3],
	} {
		for _, der := range [][]byte{sequence(t, f[0], f[1], f[2], pub), sequence(t, f[0], f[1], pub)} {
			for format, in := range map[string][]byte{
				"SEC1":   pemBlock(ecPrivateKeyBlockType, der),
				"PKCS#8": pkcs8Block(t, der),
			} {
				t.Run(format+", "+name, func(t *testing.T) {
					m, err := NewCorpAuthMaker(in)
					require.ErrorIs(t, err, ErrDecodePrivateKey)
					require.ErrorIs(t, err, ErrInvalidEC)
					assert.Nil(t, m)
				})
			}
		}
	}
}

// Nothing may follow the sequence of a key: neither SEC1, on its own and
// in PKCS#8, nor PKCS#8 itself.
func TestNewCorpAuthMaker_bytesAfterTheSequence(t *testing.T) {
	f, _ := sec1Fields(t, false)
	full, noPublic := sequence(t, f[:]...), sequence(t, f[:3]...)
	pkcs8, _ := pem.Decode(pkcs8Block(t, full))
	require.NotNil(t, pkcs8)
	for name, tc := range map[string]struct{ der, after []byte }{
		"one byte":   {full, []byte{0}},
		"an element": {full, mustMarshal(t, []byte{1})},
		"[1]":        {noPublic, f[3]},
	} {
		der := bytes.Join([][]byte{tc.der, tc.after}, nil)
		for format, in := range map[string][]byte{
			"SEC1":                  pemBlock(ecPrivateKeyBlockType, der),
			"SEC1 in PKCS#8":        pkcs8Block(t, der),
			"PKCS#8, after its end": pemBlock(pkcs8PrivateKeyBlockType, bytes.Join([][]byte{pkcs8.Bytes, tc.after}, nil)),
		} {
			t.Run(format+", "+name, func(t *testing.T) {
				m, err := NewCorpAuthMaker(in)
				require.ErrorIs(t, err, ErrDecodePrivateKey)
				require.ErrorContains(t, err, "bytes after the")
				assert.Nil(t, m)
			})
		}
	}
}

// Any input either fails with ErrDecodePrivateKey or gives a maker of a
// SEC1 key that has only its own fields, in order, and whose stored
// public key, when there is one, is the maker's.
func FuzzNewCorpAuthMaker(f *testing.F) {
	for _, in := range [][]byte{
		secKey, secKeyPKCS8, secKeyNoPublic, secKeyCompressed, secKeyExplicit, secKeyExplicitPKCS8,
	} {
		for block, rest := pem.Decode(in); block != nil; block, rest = pem.Decode(rest) {
			f.Add(block.Bytes, block.Type == pkcs8PrivateKeyBlockType)
		}
	}
	// The key of secKeyNoPublic with an empty stored public key.
	block, _ := pem.Decode(secKeyNoPublic)
	var seq asn1.RawValue
	if _, err := asn1.Unmarshal(block.Bytes, &seq); err != nil {
		f.Fatal(err)
	}
	body := append(bytes.Clone(seq.Bytes), 0xa1, 3, asn1.TagBitString, 1, 0)
	f.Add(append([]byte{0x30, byte(len(body))}, body...), false)

	f.Fuzz(func(t *testing.T, der []byte, pkcs8 bool) {
		typ := ecPrivateKeyBlockType
		if pkcs8 {
			typ = pkcs8PrivateKeyBlockType
		}
		m, err := NewCorpAuthMaker(pemBlock(typ, der))
		if err != nil {
			require.ErrorIs(t, err, ErrDecodePrivateKey)
			require.Nil(t, m)

			return
		}
		if pkcs8 {
			var k pkcs8PrivateKey
			rest, err := asn1.Unmarshal(der, &k)
			require.NoError(t, err)
			require.Empty(t, rest)
			der = k.PrivateKey
		}
		var seq asn1.RawValue
		rest, err := asn1.Unmarshal(der, &seq)
		require.NoError(t, err)
		require.Empty(t, rest)
		var tags []string
		for rest = seq.Bytes; len(rest) > 0; {
			var e asn1.RawValue
			rest, err = asn1.Unmarshal(rest, &e)
			require.NoError(t, err)
			tags = append(tags, fmt.Sprintf("%d/%d", e.Class, e.Tag))
			if e.Class == asn1.ClassContextSpecific && e.Tag == 1 {
				var pub asn1.BitString
				_, err := asn1.Unmarshal(e.Bytes, &pub)
				require.NoError(t, err)
				point, err := secp256k1.ParsePubKey(pub.Bytes)
				require.NoError(t, err)
				require.True(t, point.ToECDSA().Equal(&m.privateKey.PublicKey))
			}
		}
		require.Contains(t, []string{"0/2 0/4", "0/2 0/4 2/0", "0/2 0/4 2/1", "0/2 0/4 2/0 2/1"}, strings.Join(tags, " "))
	})
}
