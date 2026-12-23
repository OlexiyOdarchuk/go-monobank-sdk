package acquiring_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// The request id and the orders are the examples of the widget page:
// https://monobank.ua/api-docs/acquiring/methods/monopay/docs--js-widget
const (
	monoPayRequestID = "unique_request_id_12345"
	monoPayOrder     = `{"amount":5000,"ccy":980}`
)

// monoPayRFCKey returns the P-256 key of RFC 6979, appendix A.2.5.
func monoPayRFCKey(t testing.TB) *ecdsa.PrivateKey {
	t.Helper()
	d, err := hex.DecodeString("C9AFA9D845BA75166B5C215767B1D6934E50C3DB36E89B127B8A622B120F6721")
	require.NoError(t, err)
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
	require.NoError(t, err)

	return key
}

func newECKey(t *testing.T, curve elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	require.NoError(t, err)

	return key
}

// The payloadBase64 values of "init example" and "payloadBase64 example"
// are copied from the widget page. For "signing scheme" the page gives
// only the JSON; its base64 was computed with Python's base64 module. The
// page has no signature example, so the signatures were computed with a
// separate pure-Python implementation of RFC 6979 (hashlib and hmac
// only), itself checked against the vectors of appendix A.2.5.
func TestSignMonoPayOrderVectors(t *testing.T) {
	for name, tt := range map[string]struct{ payload, payloadBase64, signature string }{
		"signing scheme": {
			payload:       monoPayOrder,
			payloadBase64: "eyJhbW91bnQiOjUwMDAsImNjeSI6OTgwfQ==",
			signature:     "MEUCIAyWGt/9UWn7iNeVIOPJzfayN01hg17E/d2zMB/i0qSWAiEAn5DVE+4HdNLyN2+9riN+Df5Wqn0Ulsj1+cwy0e7tR7g=",
		},
		"init example": {
			payload:       `{"amount":5000,"ccy":980,"merchantPaymInfo":{"reference":"84d0070ee4e44667b31371d8f8813947","destination":"Покупка щастя","comment":"Покупка щастя"}}`,
			payloadBase64: "eyJhbW91bnQiOjUwMDAsImNjeSI6OTgwLCJtZXJjaGFudFBheW1JbmZvIjp7InJlZmVyZW5jZSI6Ijg0ZDAwNzBlZTRlNDQ2NjdiMzEzNzFkOGY4ODEzOTQ3IiwiZGVzdGluYXRpb24iOiLQn9C+0LrRg9C/0LrQsCDRidCw0YHRgtGPIiwiY29tbWVudCI6ItCf0L7QutGD0L/QutCwINGJ0LDRgdGC0Y8ifX0=",
			signature:     "MEQCIHxCQxqtlkqbEjYwaPW7wdPRPvu2vVJ+XBusJ+G/he30AiA5Y0FtskB4TV9kB/qTiCvvk6Fg+kus5tq1BIUXdACfFg==",
		},
		"payloadBase64 example": {
			payload:       `{"amount":5000,"ccy":980,"merchantPaymInfo":{"reference":"order_123456","destination":"Покупка товарів","comment":"Оплата замовлення"}}`,
			payloadBase64: "eyJhbW91bnQiOjUwMDAsImNjeSI6OTgwLCJtZXJjaGFudFBheW1JbmZvIjp7InJlZmVyZW5jZSI6Im9yZGVyXzEyMzQ1NiIsImRlc3RpbmF0aW9uIjoi0J/QvtC60YPQv9C60LAg0YLQvtCy0LDRgNGW0LIiLCJjb21tZW50Ijoi0J7Qv9C70LDRgtCwINC30LDQvNC+0LLQu9C10L3QvdGPIn19",
			signature:     "MEYCIQCJQ0vfi19rnd8Ak0gyViAcLYL7VxC4oYd+E1qr5RQJNQIhAJivZtVvvNgmSDzXmTpfu5nRdO7KjU1s0kSCo2NSMvhR",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := acquiring.SignMonoPayOrder(monoPayRFCKey(t), monoPayRequestID, []byte(tt.payload))
			require.NoError(t, err)
			assert.Equal(t, &acquiring.MonoPaySignedOrder{
				Signature:     tt.signature,
				RequestID:     monoPayRequestID,
				PayloadBase64: tt.payloadBase64,
			}, got)
		})
	}
}

// The JSON names are the parameters of window.MonoPay.init.
func TestMonoPaySignedOrderJSON(t *testing.T) {
	raw, err := json.Marshal(acquiring.MonoPaySignedOrder{Signature: "s", RequestID: "r", PayloadBase64: "p"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"signature":"s","requestId":"r","payloadBase64":"p"}`, string(raw))
}

// Run with -race: a server signs many orders with one key.
func TestSignMonoPayOrderConcurrent(t *testing.T) {
	key := newECKey(t, elliptic.P256())
	payload := []byte(monoPayOrder)
	want, err := acquiring.SignMonoPayOrder(key, monoPayRequestID, payload)
	require.NoError(t, err)

	const workers = 64
	got := make([]*acquiring.MonoPaySignedOrder, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			<-start
			got[i], errs[i] = acquiring.SignMonoPayOrder(key, monoPayRequestID, payload)
		})
	}
	close(start)
	wg.Wait()

	for i := range workers {
		require.NoError(t, errs[i])
		assert.Equal(t, want, got[i])
	}
}

func TestSignMonoPayOrderProperties(t *testing.T) {
	verifies := func(key *ecdsa.PrivateKey, message, sig []byte) bool {
		hash := sha256.Sum256(message)

		return ecdsa.VerifyASN1(&key.PublicKey, hash[:], sig)
	}
	for range 50 {
		key := newECKey(t, elliptic.P256())
		requestID := rand.Text()
		// Inner whitespace, key order and escapes are the caller's and
		// have to survive.
		payload := []byte(`{ "comment":"<` + rand.Text() + `> & \u003c ґ",  "amount" : 1}`)
		// Spare capacity, so that an append to payload would be seen.
		withRoom := append(make([]byte, 0, len(payload)+128), payload...)

		got, err := acquiring.SignMonoPayOrder(key, requestID, withRoom)
		require.NoError(t, err)
		assert.Equal(t, requestID, got.RequestID)
		assert.Equal(t, payload, withRoom, "payload was changed")
		assert.Equal(t, make([]byte, 128), withRoom[len(payload):cap(withRoom)][:128], "wrote past the payload")

		sent, err := base64.StdEncoding.DecodeString(got.PayloadBase64)
		require.NoError(t, err)
		assert.Equal(t, payload, sent)

		sig, err := base64.StdEncoding.DecodeString(got.Signature)
		require.NoError(t, err)
		message := append(bytes.Clone(payload), requestID...)
		assert.True(t, verifies(key, message, sig))
		for _, i := range []int{0, len(payload) - 1, len(payload), len(message) - 1} {
			changed := bytes.Clone(message)
			changed[i] ^= 1
			assert.False(t, verifies(key, changed, sig), "byte %d is not signed", i)
		}

		again, err := acquiring.SignMonoPayOrder(key, requestID, payload)
		require.NoError(t, err)
		assert.Equal(t, got, again)
	}
}

//nolint:staticcheck // broken keys can only be built through the fields
func TestSignMonoPayOrderBadKey(t *testing.T) {
	order := new(big.Int).Set(elliptic.P256().Params().N)
	change := func(f func(k *ecdsa.PrivateKey)) *ecdsa.PrivateKey {
		k := *monoPayRFCKey(t)
		f(&k)

		return &k
	}
	for name, key := range map[string]*ecdsa.PrivateKey{
		"nil":                nil,
		"zero value":         {},
		"P-224":              newECKey(t, elliptic.P224()),
		"P-384":              newECKey(t, elliptic.P384()),
		"P-521":              newECKey(t, elliptic.P521()),
		"no curve":           change(func(k *ecdsa.PrivateKey) { k.Curve = nil }),
		"no D":               change(func(k *ecdsa.PrivateKey) { k.D = nil }),
		"no X":               change(func(k *ecdsa.PrivateKey) { k.X = nil }),
		"no Y":               change(func(k *ecdsa.PrivateKey) { k.Y = nil }),
		"zero D":             change(func(k *ecdsa.PrivateKey) { k.D = new(big.Int) }),
		"negative D":         change(func(k *ecdsa.PrivateKey) { k.D = big.NewInt(-1) }),
		"D is the order":     change(func(k *ecdsa.PrivateKey) { k.D = order }),
		"D too long":         change(func(k *ecdsa.PrivateKey) { k.D = new(big.Int).Lsh(order, 8) }),
		"negative X":         change(func(k *ecdsa.PrivateKey) { k.X = big.NewInt(-1) }),
		"point off curve":    change(func(k *ecdsa.PrivateKey) { k.X = big.NewInt(1) }),
		"another public key": change(func(k *ecdsa.PrivateKey) { k.PublicKey = newECKey(t, elliptic.P256()).PublicKey }),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := acquiring.SignMonoPayOrder(key, monoPayRequestID, []byte(monoPayOrder))
			require.ErrorIs(t, err, acquiring.ErrInvalidMonoPayKey)
			assert.Nil(t, got)
			if strings.HasPrefix(name, "P-") {
				assert.ErrorContains(t, err, "expected P-256")
			}
		})
	}
}

func TestSignMonoPayOrderBadInput(t *testing.T) {
	key := monoPayRFCKey(t)
	payloadErr, requestErr := acquiring.ErrInvalidMonoPayPayload, acquiring.ErrInvalidMonoPayRequestID
	for name, tt := range map[string]struct {
		requestID, payload string
		want               error
	}{
		"empty request id":        {"", monoPayOrder, acquiring.ErrEmptyID},
		"request id not UTF-8":    {"secret\xff", monoPayOrder, requestErr},
		"empty payload":           {monoPayRequestID, "", payloadErr},
		"not JSON":                {monoPayRequestID, `{secret}`, payloadErr},
		"cut JSON":                {monoPayRequestID, `{"secret":1`, payloadErr},
		"two objects":             {monoPayRequestID, `{"secret":1}{}`, payloadErr},
		"array":                   {monoPayRequestID, `["secret"]`, payloadErr},
		"string":                  {monoPayRequestID, `"secret"`, payloadErr},
		"null":                    {monoPayRequestID, `null`, payloadErr},
		"payload not UTF-8":       {monoPayRequestID, "{\"a\":\"secret\xff\"}", payloadErr},
		"newline of json.Encoder": {monoPayRequestID, monoPayOrder + "\n", payloadErr},
		"trailing space":          {monoPayRequestID, monoPayOrder + " ", payloadErr},
		"leading space":           {monoPayRequestID, " " + monoPayOrder, payloadErr},
		"byte order mark":         {monoPayRequestID, "\ufeff" + monoPayOrder, payloadErr},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := acquiring.SignMonoPayOrder(key, tt.requestID, []byte(tt.payload))
			require.ErrorIs(t, err, tt.want)
			assert.Nil(t, got)
			assert.NotContains(t, err.Error(), "secret", "the error quotes the input")
		})
	}
}

func pemBlock(typ string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}))
}

func sec1(t testing.TB, key *ecdsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	return pemBlock("EC PRIVATE KEY", der)
}

func pkcs8(t testing.TB, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)

	return pemBlock("PRIVATE KEY", der)
}

// ecParameters is the block `openssl ecparam -name prime256v1 -genkey`
// writes before the key: the object identifier of the curve.
const ecParameters = "-----BEGIN EC PARAMETERS-----\nBggqhkjOPQMBBw==\n-----END EC PARAMETERS-----\n"

func TestParseMonoPayPrivateKey(t *testing.T) {
	key := monoPayRFCKey(t)
	for name, in := range map[string]string{
		"SEC1":                     sec1(t, key),
		"SEC1 after EC PARAMETERS": ecParameters + sec1(t, key),
		"PKCS#8":                   pkcs8(t, key),
		"text around the blocks":   "Key:\n" + ecParameters + "\n" + pkcs8(t, key) + "\nend\n",
		"first of two keys":        sec1(t, key) + pkcs8(t, newECKey(t, elliptic.P256())),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := acquiring.ParseMonoPayPrivateKey([]byte(in))
			require.NoError(t, err)
			assert.True(t, key.Equal(got))

			_, err = acquiring.SignMonoPayOrder(got, monoPayRequestID, []byte(monoPayOrder))
			require.NoError(t, err)
		})
	}
}

func TestParseMonoPayPrivateKeyErrors(t *testing.T) {
	key := monoPayRFCKey(t)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	for name, in := range map[string]string{
		"empty":                "",
		"not PEM":              "secret",
		"cut PEM":              strings.TrimSuffix(sec1(t, key), "-----END EC PRIVATE KEY-----\n"),
		"only EC PARAMETERS":   ecParameters,
		"public key":           pemBlock("PUBLIC KEY", spki),
		"broken SEC1":          pemBlock("EC PRIVATE KEY", []byte("secret")),
		"broken PKCS#8":        pemBlock("PRIVATE KEY", []byte("secret")),
		"broken key, then key": pemBlock("EC PRIVATE KEY", []byte("secret")) + sec1(t, key),
		"SEC1 P-384":           sec1(t, newECKey(t, elliptic.P384())),
		"PKCS#8 P-384":         pkcs8(t, newECKey(t, elliptic.P384())),
		"PKCS#8 RSA":           pkcs8(t, rsaKey),
		"PKCS#8 Ed25519":       pkcs8(t, edKey),
		"PKCS#1 RSA":           pemBlock("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey)),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := acquiring.ParseMonoPayPrivateKey([]byte(in))
			require.ErrorIs(t, err, acquiring.ErrInvalidMonoPayKey)
			assert.Nil(t, got)
			assert.NotContains(t, err.Error(), "secret", "the error quotes the input")
		})
	}
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(s)
	require.NoError(t, err)

	return raw
}

func der(t *testing.T, class, tag int, compound bool, parts ...[]byte) []byte {
	t.Helper()
	raw, err := asn1.Marshal(asn1.RawValue{Class: class, Tag: tag, IsCompound: compound, Bytes: bytes.Join(parts, nil)})
	require.NoError(t, err)

	return raw
}

// The structures are built field by field from RFC 5915, section 3, and
// RFC 5208, section 5. The key is the one of RFC 6979, appendix A.2.5,
// which also publishes its public key; the other point is the base point
// of P-256 (SEC 2, section 2.4.2).
func TestParseMonoPayPrivateKeyEmbeddedPublicKey(t *testing.T) {
	const (
		p256   = "ffffffff00000001000000000000000000000000ffffffffffffffffffffffff"
		scalar = "c9afa9d845ba75166b5c215767b1d6934e50c3db36e89b127b8a622b120f6721"
		pubX   = "60fed4ba255a9d31c961eb74c6356d68c049b8923b61fa6ce669622e60f29fb6"
		pubY   = "7903fe1008b8bc99a41ae9e95628bc64f2f1b20c2d7e9f5177a3c294d4462299"
		baseX  = "6b17d1f2e12c4247f8bce6e563a440f277037d812deb33a0f4a13945d898c296"
		baseY  = "4fe342e2fe1a7f9b8ee7eb4a7c0f9e162bce33576b315ececbb6406837bf51f5"
	)
	x, y := unhex(t, pubX), unhex(t, pubY)
	minusY := new(big.Int).Sub(new(big.Int).SetBytes(unhex(t, p256)), new(big.Int).SetBytes(y)).FillBytes(make([]byte, 32))
	point := func(form byte, coordinates ...[]byte) []byte {
		return append([]byte{form}, bytes.Join(coordinates, nil)...)
	}
	own := point(4, x, y)
	offCurve := bytes.Clone(own)
	offCurve[64] ^= 1

	const universal, context = asn1.ClassUniversal, asn1.ClassContextSpecific
	bitString := func(unused byte, b []byte) []byte {
		return der(t, universal, asn1.TagBitString, false, []byte{unused}, b)
	}
	publicKey := func(b []byte) []byte { return der(t, context, 1, true, bitString(0, b)) }
	version := func(v byte) []byte { return der(t, universal, asn1.TagInteger, false, []byte{v}) }
	curve, err := asn1.Marshal(asn1.ObjectIdentifier{1, 2, 840, 10045, 3, 1, 7})
	require.NoError(t, err)
	algorithm, err := asn1.Marshal(asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1})
	require.NoError(t, err)
	parameters := der(t, context, 0, true, curve)
	ecPrivateKeyOf := func(scalar []byte, rest ...[]byte) []byte {
		return der(t, universal, asn1.TagSequence, true, version(1),
			der(t, universal, asn1.TagOctetString, false, scalar), bytes.Join(rest, nil))
	}
	ecPrivateKey := func(rest ...[]byte) []byte { return ecPrivateKeyOf(unhex(t, scalar), rest...) }
	// oneAsymmetricKey is the structure of RFC 5958, section 2.
	oneAsymmetricKey := func(v byte, key []byte, rest ...[]byte) []byte {
		return der(t, universal, asn1.TagSequence, true, version(v),
			der(t, universal, asn1.TagSequence, true, algorithm, curve),
			der(t, universal, asn1.TagOctetString, false, key), bytes.Join(rest, nil))
	}
	// wrap returns the PrivateKeyInfo around an ECPrivateKey.
	wrap := func(key []byte) []byte { return oneAsymmetricKey(0, key) }

	check := func(t *testing.T, in string, ok bool) {
		t.Helper()
		got, err := acquiring.ParseMonoPayPrivateKey([]byte(in))
		if ok {
			require.NoError(t, err)
			assert.True(t, monoPayRFCKey(t).Equal(got))

			return
		}
		require.ErrorIs(t, err, acquiring.ErrInvalidMonoPayKey)
		assert.Nil(t, got)
		// The fixed text leaves no room for bytes of the key.
		require.EqualError(t, err, acquiring.ErrInvalidMonoPayKey.Error()+
			": the embedded public key does not match the private key")
		out := strings.ToLower(printedAll(err))
		for _, hidden := range []string{scalar, pubX, pubY, baseX, baseY} {
			assert.NotContains(t, out, hidden[:16])
		}
	}

	for name, tt := range map[string]struct {
		publicKey []byte // the whole [1] field; nil leaves it out
		ok        bool
	}{
		"absent":                   {nil, true},
		"own":                      {publicKey(own), true},
		"own, compressed":          {publicKey(point(3, x)), true}, // RFC 5480, section 2.2
		"another point":            {publicKey(point(4, unhex(t, baseX), unhex(t, baseY))), false},
		"another compressed point": {publicKey(point(3, unhex(t, baseX))), false},
		"same X, other Y":          {publicKey(point(4, x, minusY)), false},
		"compressed, other Y":      {publicKey(point(2, x)), false},
		"not on the curve":         {publicKey(offCurve), false},
		"all zero":                 {publicKey(make([]byte, 65)), false},
		"point at infinity":        {publicKey([]byte{0}), false},
		"empty":                    {publicKey(nil), false},
		"one byte short":           {publicKey(own[:64]), false},
		"only X":                   {publicKey(own[:33]), false},
		"one byte long":            {publicKey(append(bytes.Clone(own), 0)), false},
		"no form byte":             {publicKey(own[1:]), false},
		"hybrid form":              {publicKey(point(7, x, y)), false},                           // RFC 5480 forbids it
		"unused bits":              {der(t, context, 1, true, bitString(1, point(3, x))), false}, // X ends in a zero bit
		"not a bit string": {der(t, context, 1, true,
			der(t, universal, asn1.TagOctetString, false, own)), false},
		"two bit strings":  {der(t, context, 1, true, bitString(0, own), bitString(0, own)), false},
		"not explicit tag": {der(t, context, 1, false, []byte{0}, own), false},
	} {
		for form, in := range map[string]string{
			"SEC1":                      pemBlock("EC PRIVATE KEY", ecPrivateKey(parameters, tt.publicKey)),
			"SEC1 after EC PARAMETERS":  ecParameters + pemBlock("EC PRIVATE KEY", ecPrivateKey(parameters, tt.publicKey)),
			"PKCS#8":                    pemBlock("PRIVATE KEY", wrap(ecPrivateKey(tt.publicKey))),
			"PKCS#8, inner parameters":  pemBlock("PRIVATE KEY", wrap(ecPrivateKey(parameters, tt.publicKey))),
			"PKCS#8, parameters not ID": pemBlock("PRIVATE KEY", wrap(ecPrivateKey(der(t, context, 0, true, version(1)), tt.publicKey))),
		} {
			t.Run(name+"/"+form, func(t *testing.T) { check(t, in, tt.ok) })
		}
	}

	// RFC 5958: publicKey [1] BIT STRING of the outer structure, where the
	// module has implicit tags.
	outerKey := func(b []byte) []byte { return der(t, context, 1, false, []byte{0}, b) }
	another := point(4, unhex(t, baseX), unhex(t, baseY))
	attributes := der(t, context, 0, true, der(t, universal, asn1.TagSequence, true, algorithm,
		der(t, universal, asn1.TagSet, true, version(1))))
	for name, tt := range map[string]struct {
		outer []byte // the whole [1] field; nil leaves it out
		ok    bool
	}{
		"absent":                   {nil, true},
		"own":                      {outerKey(own), true},
		"own, compressed":          {outerKey(point(3, x)), true},
		"another point":            {outerKey(another), false},
		"another compressed point": {outerKey(point(3, unhex(t, baseX))), false},
		"same X, other Y":          {outerKey(point(4, x, minusY)), false},
		"not on the curve":         {outerKey(offCurve), false},
		"all zero":                 {outerKey(make([]byte, 65)), false},
		"point at infinity":        {outerKey([]byte{0}), false},
		"empty":                    {outerKey(nil), false},
		"no content":               {der(t, context, 1, false), false},
		"one byte short":           {outerKey(own[:64]), false},
		"one byte long":            {outerKey(append(bytes.Clone(own), 0)), false},
		"hybrid form":              {outerKey(point(7, x, y)), false},
		"unused bits":              {der(t, context, 1, false, []byte{1}, point(3, x)), false},
		"explicit tag":             {publicKey(own), false},
	} {
		for form, key := range map[string][]byte{
			"no inner":                   oneAsymmetricKey(1, ecPrivateKey(), tt.outer),
			"own inner":                  oneAsymmetricKey(1, ecPrivateKey(publicKey(own)), tt.outer),
			"after attributes":           oneAsymmetricKey(1, ecPrivateKey(), attributes, tt.outer),
			"version 1 of the structure": oneAsymmetricKey(0, ecPrivateKey(), tt.outer),
		} {
			t.Run("outer/"+name+"/"+form, func(t *testing.T) { check(t, pemBlock("PRIVATE KEY", key), tt.ok) })
		}
	}
	t.Run("outer/own/another inner", func(t *testing.T) {
		check(t, pemBlock("PRIVATE KEY", oneAsymmetricKey(1, ecPrivateKey(publicKey(another)), outerKey(own))), false)
	})

	// The key above has an odd Y. The order of the curve minus one gives
	// the base point with the opposite Y, which is even.
	t.Run("own, compressed, even Y", func(t *testing.T) {
		d := new(big.Int).Sub(elliptic.P256().Params().N, big.NewInt(1)).Bytes()
		parse := func(form byte) error {
			_, err := acquiring.ParseMonoPayPrivateKey([]byte(pemBlock("EC PRIVATE KEY",
				ecPrivateKeyOf(d, parameters, publicKey(point(form, unhex(t, baseX)))))))

			return err
		}
		require.NoError(t, parse(2))
		require.ErrorIs(t, parse(3), acquiring.ErrInvalidMonoPayKey)
	})
}

// The two forms in which openssl writes a key with a passphrase.
func TestParseMonoPayPrivateKeyEncrypted(t *testing.T) {
	sec1Encrypted := string(pem.EncodeToMemory(&pem.Block{
		Type: "EC PRIVATE KEY",
		Headers: map[string]string{
			"Proc-Type": "4,ENCRYPTED",
			"DEK-Info":  "AES-128-CBC,00112233445566778899AABBCCDDEEFF",
		},
		Bytes: []byte("secret"),
	}))
	pkcs8Encrypted := pemBlock("ENCRYPTED PRIVATE KEY", []byte("secret"))

	for name, in := range map[string]string{
		"SEC1":                     sec1Encrypted,
		"SEC1 after EC PARAMETERS": ecParameters + sec1Encrypted,
		"PKCS#8":                   pkcs8Encrypted,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := acquiring.ParseMonoPayPrivateKey([]byte(in))
			require.ErrorIs(t, err, acquiring.ErrInvalidMonoPayKey)
			assert.Nil(t, got)
			assert.EqualError(t, err, acquiring.ErrInvalidMonoPayKey.Error()+": encrypted keys are not supported")
		})
	}

	// A block of a type that is not read does not hide a later key.
	key := monoPayRFCKey(t)
	got, err := acquiring.ParseMonoPayPrivateKey([]byte(pkcs8Encrypted + sec1(t, key)))
	require.NoError(t, err)
	assert.True(t, key.Equal(got))
}

func FuzzParseMonoPayPrivateKey(f *testing.F) {
	// The published RFC 6979 key, so that the seeds also reach the code
	// after a successful parse.
	f.Add([]byte(ecParameters + sec1(f, monoPayRFCKey(f))))
	f.Add([]byte(pkcs8(f, monoPayRFCKey(f))))
	f.Add([]byte(ecParameters))
	f.Add([]byte("-----BEGIN EC PRIVATE KEY-----\n\n-----END EC PRIVATE KEY-----\n"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		key, err := acquiring.ParseMonoPayPrivateKey(raw)
		if (key == nil) == (err == nil) {
			t.Fatalf("key set: %t, error: %v", key != nil, err)
		}
		if err != nil {
			return
		}
		if _, err := acquiring.SignMonoPayOrder(key, "id", []byte(`{}`)); err != nil {
			t.Fatalf("parsed key does not sign: %v", err)
		}
	})
}

func TestFormatMasksMonoPaySignedOrder(t *testing.T) {
	payload := `{"amount":5000,"merchantPaymInfo":{"customerEmails":["` + fmtEmail + `"]}}`
	order, err := acquiring.SignMonoPayOrder(monoPayRFCKey(t), monoPayRequestID, []byte(payload))
	require.NoError(t, err)

	for _, v := range []any{*order, order} {
		out := printedAll(v)
		assert.Contains(t, out, monoPayRequestID)
		for _, hidden := range []string{order.Signature, order.PayloadBase64, fmtEmail} {
			assert.NotContains(t, out, hidden)
			assert.NotContains(t, out, hex.EncodeToString([]byte(hidden)))
		}
	}
}
