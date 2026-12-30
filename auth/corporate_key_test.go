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
	"encoding/base64"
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

	return pkcs8With(t, 0, pkcs8Algorithm(t), sec1, after...)
}

// pkcs8With is pkcs8Block with a given version and AlgorithmIdentifier.
func pkcs8With(t *testing.T, version int, algorithm, sec1 []byte, after ...[]byte) []byte {
	t.Helper()
	elements := [][]byte{mustMarshal(t, version), algorithm, mustMarshal(t, sec1)}

	return pemBlock(pkcs8PrivateKeyBlockType, sequence(t, append(elements, after...)...))
}

// pkcs8Algorithm is the AlgorithmIdentifier of an EC key on secp256k1,
// with extra following the curve.
func pkcs8Algorithm(t *testing.T, extra ...[]byte) []byte {
	t.Helper()

	return sequence(t, append([][]byte{mustMarshal(t, oidPublicKeyECDSA), mustMarshal(t, oidSecp256k1)}, extra...)...)
}

// outerPublicKey is the [1] IMPLICIT BIT STRING of PKCS#8 v2 (RFC 5958)
// with the given content: the number of unused bits, then the point.
func outerPublicKey(t *testing.T, content ...byte) []byte {
	t.Helper()

	return mustMarshal(t, asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 1, Bytes: content})
}

// pointOf returns the public key from the [1] of sec1Fields.
func pointOf(t *testing.T, field []byte) []byte {
	t.Helper()
	point := field[len(field)-65:]
	require.EqualValues(t, 4, point[0])

	return point
}

// requireRefused checks that in is refused with ErrDecodePrivateKey and
// the given reason, and that the text of the error shows no scalar.
func requireRefused(t *testing.T, in []byte, reason string, scalars ...[]byte) error {
	t.Helper()
	m, err := NewCorpAuthMaker(in)
	require.ErrorIs(t, err, ErrDecodePrivateKey)
	require.NotErrorIs(t, err, ErrNoPrivateKey)
	require.ErrorContains(t, err, reason)
	require.Nil(t, m)
	for _, field := range scalars {
		d := field[2:] // without the tag and the length of the OCTET STRING
		for _, shown := range []string{
			string(d), hex.EncodeToString(d), base64.StdEncoding.EncodeToString(d), fmt.Sprint(d),
			new(big.Int).SetBytes(d).String(),
		} {
			require.NotContains(t, strings.ToLower(err.Error()), strings.ToLower(shown))
		}
	}

	return err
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
	var own asn1.RawValue // [1] with the right public key
	_, err := asn1.Unmarshal(f[3], &own)
	require.NoError(t, err)
	for name, pub := range map[string][]byte{
		"empty BIT STRING":                 tagged(t, 1, []byte{asn1.TagBitString, 1, 0}),
		"one zero byte, point at infinity": tagged(t, 1, []byte{asn1.TagBitString, 2, 0, 0}),
		"key of another scalar":            other[3],
		"an element after the BIT STRING":  tagged(t, 1, append(bytes.Clone(own.Bytes), mustMarshal(t, 1)...)),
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

// A PEM text must hold one private key: with more blocks labeled as a
// private key it is refused, whatever is in them.
func TestNewCorpAuthMaker_severalPrivateKeys(t *testing.T) {
	a, _ := sec1Fields(t, false)
	b, _ := sec1Fields(t, false)
	aDER, bDER := sequence(t, a[:]...), sequence(t, b[:]...)
	aSEC1, bSEC1 := pemBlock(ecPrivateKeyBlockType, aDER), pemBlock(ecPrivateKeyBlockType, bDER)
	aPKCS8, bPKCS8 := pkcs8Block(t, aDER), pkcs8Block(t, bDER)
	params := pemBlock("EC PARAMETERS", mustMarshal(t, oidSecp256k1))
	cut := bSEC1[:len(bSEC1)/2]
	for name, blocks := range map[string][][]byte{
		"two SEC1":                         {aSEC1, bSEC1},
		"two PKCS#8":                       {aPKCS8, bPKCS8},
		"SEC1, PKCS#8":                     {aSEC1, bPKCS8},
		"PKCS#8, SEC1":                     {aPKCS8, bSEC1},
		"three":                            {aSEC1, bSEC1, aPKCS8},
		"the same block twice":             {aSEC1, aSEC1},
		"the same key as SEC1 and PKCS#8":  {aSEC1, aPKCS8},
		"parameters before each":           {params, aSEC1, params, bSEC1},
		"text between":                     {aSEC1, []byte("the old key\n"), bSEC1},
		"the second is not a key":          {aSEC1, pemBlock(ecPrivateKeyBlockType, []byte{1})},
		"the first is not a key":           {pemBlock(pkcs8PrivateKeyBlockType, []byte{1}), aSEC1},
		"the second has no end":            {aSEC1, cut},
		"the first has no end":             {cut, []byte("\n"), aSEC1},
		"the second begins inside a line":  {aSEC1, []byte("# "), bPKCS8},
		"the second is not valid base64":   {aSEC1, []byte("-----BEGIN PRIVATE KEY-----\n!!!!\n-----END PRIVATE KEY-----\n")},
		"the second with CRLF line breaks": {aSEC1, bytes.ReplaceAll(bSEC1, []byte("\n"), []byte("\r\n"))},
	} {
		t.Run(name, func(t *testing.T) {
			requireRefused(t, bytes.Join(blocks, nil), "private-key blocks, want one", a[1], b[1])
		})
	}
}

// Text and blocks of other kinds around the only private key are skipped.
func TestNewCorpAuthMaker_oneKeyAmongOtherBlocks(t *testing.T) {
	f, id := sec1Fields(t, false)
	der := sequence(t, f[:]...)
	params := pemBlock("EC PARAMETERS", mustMarshal(t, oidSecp256k1))
	for format, key := range map[string][]byte{
		"SEC1":   pemBlock(ecPrivateKeyBlockType, der),
		"PKCS#8": pkcs8Block(t, der),
	} {
		for name, blocks := range map[string][][]byte{
			"alone":               {key},
			"parameters before":   {params, key},
			"parameters after":    {key, params},
			"public key":          {key, pemBlock("PUBLIC KEY", []byte{1}), pemBlock("CERTIFICATE", []byte{1})},
			"encrypted key":       {pemBlock("ENCRYPTED PRIVATE KEY", []byte{1}), key},
			"text around":         {[]byte("PRIVATE KEY of the test\n"), key, []byte("EC PRIVATE KEY above\n")},
			"no new line at last": {bytes.TrimSpace(key)},
			// The label goes on, so it is not the marker of a private key.
			"longer label, PKCS#8": {key, []byte("-----BEGIN PRIVATE KEY (old)-----\n")},
			"longer label, SEC1":   {key, []byte("-----BEGIN EC PRIVATE KEY (old)-----\n")},
		} {
			in := bytes.Join(blocks, nil)
			for eol, in := range map[string][]byte{"LF": in, "CRLF": bytes.ReplaceAll(in, []byte("\n"), []byte("\r\n"))} {
				t.Run(format+", "+name+", "+eol, func(t *testing.T) {
					m, err := NewCorpAuthMaker(in)
					require.NoError(t, err)
					assert.Equal(t, id, m.KeyID)
				})
			}
		}
	}
}

// An encrypted key is refused with an error that says so and how to
// decrypt it, and that shows nothing of the block.
func TestNewCorpAuthMaker_encryptedKey(t *testing.T) {
	const reason = "the private key is encrypted; decrypt it first, " +
		"for example with openssl ec -in key.pem -out plain.pem"
	content := make([]byte, 128)
	_, err := rand.Read(content)
	require.NoError(t, err)
	// legacy is a PEM block encrypted as RFC 1421 describes, what
	// openssl ec -aes256 writes.
	legacy := func(typ string) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: content, Headers: map[string]string{
			"Proc-Type": "4,ENCRYPTED",
			"DEK-Info":  "AES-256-CBC,00112233445566778899AABBCCDDEEFF",
		}})
	}
	procType := func(value string, der []byte) []byte {
		return pem.EncodeToMemory(&pem.Block{
			Type: ecPrivateKeyBlockType, Bytes: der, Headers: map[string]string{"Proc-Type": value},
		})
	}
	const procLine, dekLine = "Proc-Type: 4,ENCRYPTED\n", "DEK-Info: AES-256-CBC,00112233445566778899AABBCCDDEEFF\n"
	swapped := bytes.Replace(legacy(ecPrivateKeyBlockType), []byte(procLine+dekLine), []byte(dekLine+procLine), 1)
	require.Contains(t, string(swapped), dekLine+procLine)
	f, _ := sec1Fields(t, false)
	pkcs8 := pemBlock("ENCRYPTED PRIVATE KEY", content)
	params := pemBlock("EC PARAMETERS", mustMarshal(t, oidSecp256k1))
	public := pemBlock("PUBLIC KEY", []byte{1})

	for name, tc := range map[string]struct {
		blocks [][]byte
		// noKey: the text has no block of the two kinds that load, so the
		// error keeps matching ErrNoPrivateKey.
		noKey bool
	}{
		"legacy SEC1":                               {[][]byte{legacy(ecPrivateKeyBlockType)}, false},
		"legacy SEC1 after the parameters":          {[][]byte{params, legacy(ecPrivateKeyBlockType)}, false},
		"legacy SEC1 before a public key":           {[][]byte{legacy(ecPrivateKeyBlockType), public}, false},
		"legacy header on PKCS#8":                   {[][]byte{legacy(pkcs8PrivateKeyBlockType)}, false},
		"legacy SEC1, DEK-Info first":               {[][]byte{swapped}, false},
		"legacy SEC1 without DEK-Info":              {[][]byte{procType("4,ENCRYPTED", content)}, false},
		"legacy SEC1, a space in Proc-Type":         {[][]byte{procType("4, ENCRYPTED", content)}, false},
		"the header on a key that is not encrypted": {[][]byte{procType("4,ENCRYPTED", sequence(t, f[:]...))}, false},
		"PKCS#8":                                  {[][]byte{pkcs8}, true},
		"PKCS#8 after the parameters":             {[][]byte{params, pkcs8}, true},
		"PKCS#8 before a public key":              {[][]byte{pkcs8, public}, true},
		"PKCS#8 twice":                            {[][]byte{pkcs8, pkcs8}, true},
		"PKCS#8 without its end":                  {[][]byte{pkcs8[:len(pkcs8)/2]}, true},
		"PKCS#8 that is not valid base64, public": {[][]byte{[]byte("-----BEGIN ENCRYPTED PRIVATE KEY-----\n!!!!\n-----END ENCRYPTED PRIVATE KEY-----\n"), public}, true},
	} {
		in := bytes.Join(tc.blocks, nil)
		for eol, in := range map[string][]byte{"LF": in, "CRLF": bytes.ReplaceAll(in, []byte("\n"), []byte("\r\n"))} {
			t.Run(name+", "+eol, func(t *testing.T) {
				m, err := NewCorpAuthMaker(in)
				require.ErrorIs(t, err, ErrDecodePrivateKey)
				assert.Nil(t, m)
				// The whole text, so nothing of the block is in it.
				want := ErrDecodePrivateKey.Error() + ": "
				if tc.noKey {
					require.ErrorIs(t, err, ErrNoPrivateKey)
					want += ErrNoPrivateKey.Error() + ": "
				} else {
					require.NotErrorIs(t, err, ErrNoPrivateKey)
				}
				require.EqualError(t, err, want+reason)
			})
		}
	}
}

// Only an encrypted key is called encrypted.
func TestNewCorpAuthMaker_notEncryptedKey(t *testing.T) {
	f, id := sec1Fields(t, false)
	der := sequence(t, f[:]...)
	key := pemBlock(ecPrivateKeyBlockType, der)
	encrypted := pemBlock("ENCRYPTED PRIVATE KEY", []byte{1})
	withHeaders := func(typ string, der []byte, headers map[string]string) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der, Headers: headers})
	}

	for name, in := range map[string][]byte{
		"no headers":          key,
		"another header":      withHeaders(ecPrivateKeyBlockType, der, map[string]string{"Comment": "ENCRYPTED"}),
		"empty Proc-Type":     withHeaders(ecPrivateKeyBlockType, der, map[string]string{"Proc-Type": ""}),
		"lowercase":           withHeaders(ecPrivateKeyBlockType, der, map[string]string{"Proc-Type": "4,encrypted"}),
		"CRL":                 withHeaders(ecPrivateKeyBlockType, der, map[string]string{"Proc-Type": "4,CRL"}),
		"Proc-Type MIC-ONLY":  withHeaders(ecPrivateKeyBlockType, der, map[string]string{"Proc-Type": "4,MIC-ONLY"}),
		"Proc-Type MIC-CLEAR": withHeaders(ecPrivateKeyBlockType, der, map[string]string{"Proc-Type": "4,MIC-CLEAR"}),
		"Proc-Type that does not end in ENCRYPTED": withHeaders(ecPrivateKeyBlockType, der, map[string]string{"Proc-Type": "4,ENCRYPTED-X"}),
		"DEK-Info without Proc-Type":               withHeaders(ecPrivateKeyBlockType, der, map[string]string{"DEK-Info": "AES-256-CBC,00112233445566778899AABBCCDDEEFF"}),
		"an empty line where the headers were":     bytes.Replace(key, []byte("-----\n"), []byte("-----\n\n"), 1),
		"before encrypted":                         bytes.Join([][]byte{key, encrypted}, nil),
		"after encrypted":                          bytes.Join([][]byte{encrypted, key}, nil),
		"another block's header": bytes.Join([][]byte{
			withHeaders("RSA PRIVATE KEY", []byte{1}, map[string]string{"Proc-Type": "4,ENCRYPTED"}), key,
		}, nil),
	} {
		t.Run(name, func(t *testing.T) {
			m, err := NewCorpAuthMaker(in)
			require.NoError(t, err)
			assert.Equal(t, id, m.KeyID)
		})
	}

	damaged := []byte("-----BEGIN PRIVATE KEY-----\n!!!!\n-----END PRIVATE KEY-----\n")
	for name, in := range map[string][]byte{
		"no key":                        pemBlock("PUBLIC KEY", []byte{1}),
		"the words outside of a marker": []byte("ENCRYPTED PRIVATE KEY"),
		"a longer label":                pemBlock("ENCRYPTED PRIVATE KEY (old)", []byte{1}),
		// The plain key is the one meant, and it is damaged.
		"damaged key next to an encrypted one": bytes.Join([][]byte{damaged, encrypted}, nil),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewCorpAuthMaker(in)
			require.EqualError(t, err, ErrDecodePrivateKey.Error()+": "+ErrNoPrivateKey.Error())
			require.ErrorIs(t, err, ErrNoPrivateKey)
		})
	}
}

// PKCS#8 has versions 0 and 1 (RFC 5958), nothing else.
func TestNewCorpAuthMaker_pkcs8Version(t *testing.T) {
	f, id := sec1Fields(t, false)
	der := sequence(t, f[:]...)
	for _, version := range []int{0, 1} {
		m, err := NewCorpAuthMaker(pkcs8With(t, version, pkcs8Algorithm(t), der))
		require.NoError(t, err, "version %d", version)
		assert.Equal(t, id, m.KeyID)
	}
	for _, version := range []int{-1, 2, 7, 256} {
		requireRefused(t, pkcs8With(t, version, pkcs8Algorithm(t), der), "PKCS#8 version", f[1])
	}
}

// The AlgorithmIdentifier of PKCS#8 holds the algorithm and the curve,
// nothing else.
func TestNewCorpAuthMaker_pkcs8Algorithm(t *testing.T) {
	f, _ := sec1Fields(t, false)
	der := sequence(t, f[:]...)
	explicit, _ := pem.Decode(secKeyExplicitPKCS8)
	require.NotNil(t, explicit)
	var k pkcs8PrivateKey
	_, err := asn1.Unmarshal(explicit.Bytes, &k)
	require.NoError(t, err)
	explicitCurve := k.Algo.Parameters.FullBytes
	for name, extra := range map[string][]byte{
		"NULL":                      {asn1.TagNull, 0},
		"the curve again":           mustMarshal(t, oidSecp256k1),
		"[0]":                       tagged(t, 0, mustMarshal(t, 1)),
		"a byte that is no element": {0},
	} {
		t.Run(name, func(t *testing.T) {
			requireRefused(t, pkcs8With(t, 0, pkcs8Algorithm(t, extra), der), "AlgorithmIdentifier", f[1])
			algo := sequence(t, mustMarshal(t, oidPublicKeyECDSA), explicitCurve, extra)
			requireRefused(t, pkcs8With(t, 0, algo, der), "AlgorithmIdentifier", f[1])
		})
	}
	t.Run("no curve", func(t *testing.T) {
		err := requireRefused(t, pkcs8With(t, 0, sequence(t, mustMarshal(t, oidPublicKeyECDSA)), der), "without curve", f[1])
		require.ErrorIs(t, err, ErrInvalidEC)
	})
}

// After the private key PKCS#8 may hold context-specific elements only.
func TestNewCorpAuthMaker_pkcs8ElementsAfterTheKey(t *testing.T) {
	f, id := sec1Fields(t, false)
	der, point := sequence(t, f[:]...), pointOf(t, f[3])
	attributes := tagged(t, 0, sequence(t, mustMarshal(t, asn1.ObjectIdentifier{1, 2, 3})))
	own := outerPublicKey(t, append([]byte{0}, point...)...)
	for name, after := range map[string][][]byte{
		"attributes":                {attributes},
		"empty attributes":          {tagged(t, 0, nil)},
		"public key":                {own},
		"attributes and public key": {attributes, own},
		"an unknown [2]":            {attributes, own, tagged(t, 2, mustMarshal(t, 1))},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := NewCorpAuthMaker(pkcs8With(t, 1, pkcs8Algorithm(t), der, after...))
			require.NoError(t, err)
			assert.Equal(t, id, m.KeyID)
		})
	}
	octets := mustMarshal(t, []byte{1})
	for name, after := range map[string][][]byte{
		"OCTET STRING":                    {octets},
		"NULL":                            {{asn1.TagNull, 0}},
		"SEQUENCE":                        {sequence(t, octets)},
		"after the attributes":            {attributes, octets},
		"before the attributes":           {octets, attributes},
		"after the public key":            {own, octets},
		"application class":               {{0x61, 0}},
		"private class":                   {{0xe1, 0}},
		"a byte that is no element":       {{0xa0}},
		"no element after the attributes": {attributes, {0xa0, 5, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, version := range []int{0, 1} {
				in := pkcs8With(t, version, pkcs8Algorithm(t), der, after...)
				requireRefused(t, in, "after the private key in PKCS#8", f[1])
			}
		})
	}
}

// The public key that PKCS#8 v2 stores next to the private key is
// checked like the one inside SEC1.
func TestNewCorpAuthMaker_pkcs8OuterPublicKey(t *testing.T) {
	f, id := sec1Fields(t, false)
	// "unused bits" below needs a point whose last bit is zero.
	for f[3][len(f[3])-1]&1 != 0 {
		f, id = sec1Fields(t, false)
	}
	other, _ := sec1Fields(t, false)
	point, otherPoint := pointOf(t, f[3]), pointOf(t, other[3])
	pub, err := secp256k1.ParsePubKey(point)
	require.NoError(t, err)
	content := func(point []byte) []byte { return append([]byte{0}, point...) }
	own := outerPublicKey(t, content(point)...)
	attributes := tagged(t, 0, sequence(t, mustMarshal(t, asn1.ObjectIdentifier{1, 2, 3})))

	for name, der := range map[string][]byte{
		"public key in SEC1":    sequence(t, f[:]...),
		"no public key in SEC1": sequence(t, f[:2]...),
	} {
		t.Run(name, func(t *testing.T) {
			for _, outer := range [][]byte{own, outerPublicKey(t, content(pub.SerializeCompressed())...)} {
				m, err := NewCorpAuthMaker(pkcs8With(t, 1, pkcs8Algorithm(t), der, outer))
				require.NoError(t, err)
				assert.Equal(t, id, m.KeyID)
			}
			for name, after := range map[string][][]byte{
				"of another scalar":             {outerPublicKey(t, content(otherPoint)...)},
				"of another scalar, attributes": {attributes, outerPublicKey(t, content(otherPoint)...)},
				"of another scalar, before [0]": {outerPublicKey(t, content(otherPoint)...), attributes},
				"of another scalar, second":     {own, outerPublicKey(t, content(otherPoint)...)},
				"empty BIT STRING":              {outerPublicKey(t, 0)},
				"no content":                    {outerPublicKey(t)},
				"not a point":                   {outerPublicKey(t, 0, 4, 1, 2, 3)},
				"unused bits":                   {outerPublicKey(t, append([]byte{1}, point...)...)},
				"explicit tag":                  {f[3]},
			} {
				reason := "stored public key"
				switch name {
				case "no content", "unused bits", "explicit tag":
					reason = "not a BIT STRING of whole bytes"
				}
				t.Run(name, func(t *testing.T) {
					for _, version := range []int{0, 1} {
						in := pkcs8With(t, version, pkcs8Algorithm(t), der, after...)
						err := requireRefused(t, in, reason, f[1], other[1])
						require.ErrorIs(t, err, ErrInvalidEC)
					}
				})
			}
		})
	}
}

// A public key is whole bytes, so the BIT STRING that holds it in SEC1 has
// no unused bits, also when those bits are zero.
func TestNewCorpAuthMaker_storedPublicKeyUnusedBits(t *testing.T) {
	// The seven last bits of the point are zero, so the BIT STRING is valid
	// with any count of unused bits from 1 to 7.
	f, id := sec1Fields(t, false)
	for f[3][len(f[3])-1]&0x7f != 0 {
		f, id = sec1Fields(t, false)
	}
	point := pointOf(t, f[3])
	stored := func(unused byte) []byte {
		content := append([]byte{unused}, point...)

		return tagged(t, 1, append([]byte{asn1.TagBitString, byte(len(content))}, content...))
	}
	require.Equal(t, f[3], stored(0))

	for unused := range byte(9) { // 8 is no valid count
		for name, der := range map[string][]byte{
			"curve":    sequence(t, f[0], f[1], f[2], stored(unused)),
			"no curve": sequence(t, f[0], f[1], stored(unused)),
		} {
			for format, in := range map[string][]byte{
				"SEC1":   pemBlock(ecPrivateKeyBlockType, der),
				"PKCS#8": pkcs8Block(t, der),
			} {
				t.Run(fmt.Sprintf("%s, %s, %d", format, name, unused), func(t *testing.T) {
					if unused == 0 {
						m, err := NewCorpAuthMaker(in)
						require.NoError(t, err)
						assert.Equal(t, id, m.KeyID)

						return
					}
					err := requireRefused(t, in, "stored public key is not a BIT STRING of whole bytes", f[1])
					require.ErrorIs(t, err, ErrInvalidEC)
				})
			}
		}
	}
}

// The attributes and the unknown elements after the private key in PKCS#8
// are constructed, and an unknown one holds one readable element.
func TestNewCorpAuthMaker_pkcs8TaggedElements(t *testing.T) {
	f, id := sec1Fields(t, false)
	der := sequence(t, f[:]...)
	integer := mustMarshal(t, 1)
	attributes := tagged(t, 0, sequence(t, mustMarshal(t, asn1.ObjectIdentifier{1, 2, 3})))
	own := outerPublicKey(t, append([]byte{0}, pointOf(t, f[3])...)...)
	primitive := func(tag int, content ...byte) []byte {
		return mustMarshal(t, asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: tag, Bytes: content})
	}
	places := func(element []byte) map[string][][]byte {
		return map[string][][]byte{
			"alone":                {element},
			"after the attributes": {attributes, element},
			"after the public key": {own, element},
			"before the last":      {own, element, tagged(t, 2, integer)},
		}
	}

	for name, element := range map[string][]byte{
		"[2] with a number":           tagged(t, 2, integer),
		"[2] with a SEQUENCE":         tagged(t, 2, sequence(t, integer, integer)),
		"[2] with a tagged element":   tagged(t, 2, primitive(0, 1)),
		"[3]":                         tagged(t, 3, integer),
		"[31], a tag of two bytes":    tagged(t, 31, integer),
		"[0] with content not read":   tagged(t, 0, []byte{asn1.TagOctetString}),
		"[0] with several attributes": tagged(t, 0, append(sequence(t, integer), sequence(t, integer)...)),
	} {
		for place, after := range places(element) {
			if strings.HasPrefix(name, "[0]") && place != "alone" {
				requireRefused(t, pkcs8With(t, 1, pkcs8Algorithm(t), der, after...), "attributes out of order", f[1])
				continue
			}
			t.Run("loads, "+name+", "+place, func(t *testing.T) {
				m, err := NewCorpAuthMaker(pkcs8With(t, 1, pkcs8Algorithm(t), der, after...))
				require.NoError(t, err)
				assert.Equal(t, id, m.KeyID)
			})
		}
	}

	for name, tc := range map[string]struct {
		element []byte
		reason  string
	}{
		"[0], primitive":                      {primitive(0, 1), "primitive [0]"},
		"[0], primitive, empty":               {primitive(0), "primitive [0]"},
		"[0], primitive, readable":            {primitive(0, integer...), "primitive [0]"},
		"[2], primitive":                      {primitive(2, 1), "primitive [2]"},
		"[2], primitive, empty":               {primitive(2), "primitive [2]"},
		"[2], primitive, readable":            {primitive(2, integer...), "primitive [2]"},
		"[31], primitive, readable":           {primitive(31, integer...), "primitive [31]"},
		"[2], empty":                          {tagged(t, 2, nil), "unreadable [2]"},
		"[2], a tag only":                     {tagged(t, 2, []byte{asn1.TagOctetString}), "unreadable [2]"},
		"[2], shorter than its element says":  {tagged(t, 2, []byte{asn1.TagOctetString, 5, 1}), "unreadable [2]"},
		"[2], a byte after its element":       {tagged(t, 2, append(bytes.Clone(integer), 0)), "unreadable [2]"},
		"[2], two elements":                   {tagged(t, 2, append(bytes.Clone(integer), integer...)), "unreadable [2]"},
		"[3], empty":                          {tagged(t, 3, nil), "unreadable [3]"},
		"[31], shorter than its element says": {tagged(t, 31, []byte{asn1.TagOctetString, 5, 1}), "unreadable [31]"},
	} {
		for place, after := range places(tc.element) {
			t.Run("refused, "+name+", "+place, func(t *testing.T) {
				for _, version := range []int{0, 1} {
					in := pkcs8With(t, version, pkcs8Algorithm(t), der, after...)
					requireRefused(t, in, tc.reason+" after the private key in PKCS#8", f[1])
				}
			})
		}
	}
}

// Any input either fails with ErrDecodePrivateKey or gives a maker of a
// SEC1 key that has only its own fields, in order, and whose stored
// public key, when there is one, is the maker's. The PKCS#8 around it has
// version 0 or 1, an AlgorithmIdentifier of two elements and only
// context-specific elements after the key: at most one [0], right after
// the key, then at most one [1], the maker's too, then the others. All
// but [1] are constructed, and those besides [0] hold one element.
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
	for _, der := range pkcs8Seeds(f) {
		f.Add(der, true)
	}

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
			requireStrictPKCS8(t, der, &m.privateKey.PublicKey)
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
				require.Zero(t, pub.BitLength%8)
				point, err := secp256k1.ParsePubKey(pub.Bytes)
				require.NoError(t, err)
				require.True(t, point.ToECDSA().Equal(&m.privateKey.PublicKey))
			}
		}
		require.Contains(t, []string{"0/2 0/4", "0/2 0/4 2/0", "0/2 0/4 2/1", "0/2 0/4 2/0 2/1"}, strings.Join(tags, " "))
	})
}

// pkcs8Seeds returns variants of secKeyPKCS8: its version, its
// AlgorithmIdentifier and what follows the private key are changed.
func pkcs8Seeds(f *testing.F) [][]byte {
	f.Helper()
	block, _ := pem.Decode(secKeyPKCS8)
	var seq, version, algo, key asn1.RawValue
	rest := block.Bytes
	for _, v := range []*asn1.RawValue{&seq, &version, &algo, &key} {
		var err error
		if rest, err = asn1.Unmarshal(rest, v); err != nil {
			f.Fatal(err)
		}
		if v == &seq {
			rest = seq.Bytes
		}
	}
	wrap := func(tag byte, parts ...[]byte) []byte {
		body := bytes.Join(parts, nil)
		if len(body) < 0x80 {
			return append([]byte{tag, byte(len(body))}, body...)
		}

		return append([]byte{tag, 0x82, byte(len(body) >> 8), byte(len(body))}, body...)
	}
	point := key.Bytes[len(key.Bytes)-65:]
	null := []byte{asn1.TagNull, 0}
	v := func(n byte) []byte { return []byte{asn1.TagInteger, 1, n} }

	return [][]byte{
		wrap(0x30, v(7), algo.FullBytes, key.FullBytes),
		wrap(0x30, v(0), wrap(0x30, algo.Bytes, null), key.FullBytes),
		wrap(0x30, v(0), algo.FullBytes, key.FullBytes, null),
		wrap(0x30, v(0), algo.FullBytes, key.FullBytes, wrap(0xa0, null)),
		wrap(0x30, v(1), algo.FullBytes, key.FullBytes, wrap(0x81, []byte{0}, point)),
		wrap(0x30, v(1), algo.FullBytes, key.FullBytes, wrap(0xa0, null), wrap(0x81, []byte{0}, point)),
		wrap(0x30, v(1), algo.FullBytes, key.FullBytes, wrap(0x81, []byte{0, 4}, point[:64])),
		wrap(0x30, v(1), algo.FullBytes, key.FullBytes, wrap(0x81, []byte{0}, point), wrap(0xa0, null)),
		wrap(0x30, v(1), algo.FullBytes, key.FullBytes, wrap(0x81, []byte{0}, point), wrap(0x81, []byte{0}, point)),
		wrap(0x30, v(1), algo.FullBytes, key.FullBytes, wrap(0xa2, null), wrap(0x81, []byte{0}, point)),
		wrap(0x30, v(0), algo.FullBytes, key.FullBytes, wrap(0x80, null)),
		wrap(0x30, v(0), algo.FullBytes, key.FullBytes, wrap(0xa2, null)),
		wrap(0x30, v(0), algo.FullBytes, key.FullBytes, wrap(0x82, null)),
		wrap(0x30, v(0), algo.FullBytes, key.FullBytes, wrap(0xa2, null, null)),
	}
}

// requireStrictPKCS8 checks a PKCS#8 key that has loaded, element by
// element.
func requireStrictPKCS8(t *testing.T, der []byte, pub *ecdsa.PublicKey) {
	t.Helper()
	children := func(der []byte) (out []asn1.RawValue) {
		var seq asn1.RawValue
		_, err := asn1.Unmarshal(der, &seq)
		require.NoError(t, err)
		for rest := seq.Bytes; len(rest) > 0; {
			var e asn1.RawValue
			rest, err = asn1.Unmarshal(rest, &e)
			require.NoError(t, err)
			out = append(out, e)
		}

		return out
	}
	elements := children(der)
	require.GreaterOrEqual(t, len(elements), 3)
	require.Contains(t, []string{"\x00", "\x01"}, string(elements[0].Bytes))
	require.Len(t, children(elements[1].FullBytes), 2)
	for i, e := range elements[3:] {
		require.Equal(t, asn1.ClassContextSpecific, e.Class)
		switch e.Tag {
		case 0:
			require.Zero(t, i, "[0] is not right after the key")
		case 1:
			// The element before [1] is the key itself or a [0].
			require.True(t, i == 0 || i == 1 && elements[3].Tag == 0, "[1] is not right after the key or [0]")
		}
		if e.Tag != 1 {
			require.True(t, e.IsCompound)
			if e.Tag != 0 {
				require.Len(t, children(e.FullBytes), 1)
			}

			continue
		}
		require.NotEmpty(t, e.Bytes)
		require.Zero(t, e.Bytes[0])
		point, err := secp256k1.ParsePubKey(e.Bytes[1:])
		require.NoError(t, err)
		require.True(t, point.ToECDSA().Equal(pub))
	}
}

func TestPKCS8OptionalFieldOrder(t *testing.T) {
	f, id := sec1Fields(t, false)
	der := sequence(t, f[:]...)
	own := outerPublicKey(t, append([]byte{0}, pointOf(t, f[3])...)...)
	attr := tagged(t, 0, nil)
	ext := tagged(t, 2, mustMarshal(t, 1))
	for _, v := range []int{0, 1} {
		for name, fields := range map[string][][]byte{
			"duplicate public key":                   {own, own},
			"constructed public key after primitive": {own, f[3]},
			"late attributes":                        {own, attr},
			"repeated attributes":                    {attr, attr},
			"public key after extension":             {ext, own},
			"attributes after extension":             {ext, attr},
		} {
			t.Run(fmt.Sprintf("%d/%s", v, name), func(t *testing.T) {
				in := pkcs8With(t, v, pkcs8Algorithm(t), der, fields...)
				requireRefused(t, in, "export", f[1])
			})
		}
		for _, fields := range [][][]byte{{attr, own, ext}, {own}, {tagged(t, 2, []byte{0x0e, 0})}} {
			maker, err := NewCorpAuthMaker(pkcs8With(t, v, pkcs8Algorithm(t), der, fields...))
			require.NoError(t, err)
			require.Equal(t, id, maker.KeyID)
		}
		huge := []byte{0xbf, 0x88, 0x80, 0x80, 0x80, 0x00, 0x03, 2, 1, 1}
		requireRefused(t, pkcs8With(t, v, pkcs8Algorithm(t), der, huge), "unreadable", f[1])
	}
}
