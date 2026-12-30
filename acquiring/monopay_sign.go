package acquiring

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

var (
	// ErrInvalidMonoPayKey indicates that the merchant's private key is
	// missing, incomplete, unreadable, not on the P-256 curve or comes with
	// a public key that is not its own.
	ErrInvalidMonoPayKey = errors.New("acquiring: invalid monopay private key")
	// ErrInvalidMonoPayPayload indicates that the order given to
	// [SignMonoPayOrder] is not a single JSON object in UTF-8 without
	// whitespace around it.
	ErrInvalidMonoPayPayload = errors.New("acquiring: invalid monopay payload")
	// ErrInvalidMonoPayRequestID indicates that the request id given to
	// [SignMonoPayOrder] is not valid UTF-8. An empty one is
	// [ErrEmptyID].
	ErrInvalidMonoPayRequestID = errors.New("acquiring: invalid monopay request id")
)

var (
	errEncryptedMonoPayKey      = fmt.Errorf("%w: encrypted keys are not supported", ErrInvalidMonoPayKey)
	errMonoPayPublicKeyMismatch = fmt.Errorf("%w: the embedded public key does not match the private key", ErrInvalidMonoPayKey)
)

// MonoPaySignedOrder is the result of [SignMonoPayOrder]. The fields and
// their JSON names are parameters of window.MonoPay.init; the page adds
// keyId, the identifier returned by [Client.MonoPayKeyImport].
//
// Logs and fmt show only RequestID. The JSON is what the page needs and
// is not masked.
type MonoPaySignedOrder struct {
	// Signature is the base64 of the ASN.1 DER signature.
	Signature string `json:"signature"`
	RequestID string `json:"requestId"`
	// PayloadBase64 is the base64 of the signed order. It is an
	// encoding, not encryption: the buyer can read the whole order.
	PayloadBase64 string `json:"payloadBase64"`
}

// LogValue implements [slog.LogValuer]. The order can carry customer
// e-mails and free-text comments, so it is hidden with the signature.
func (o MonoPaySignedOrder) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("signature", redact.Secret(o.Signature)),
		slog.String("requestId", o.RequestID),
		slog.String("payloadBase64", redact.Secret(o.PayloadBase64)),
	)
}

// Format prints, for every verb, the masked view that
// [MonoPaySignedOrder.LogValue] gives slog.
func (o MonoPaySignedOrder) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// SignMonoPayOrder signs an order for the monopay button on the
// merchant's server. The signature is ECDSA P-256 over the SHA-256 of
// payload followed by requestID, with nothing between them. It is
// deterministic (RFC 6979): the same input gives the same signature.
//
// key is the private half of the key imported with
// [Client.MonoPayKeyImport]; [ParseMonoPayPrivateKey] reads it from PEM.
//
// requestID is the caller's unique id of the request; the docs give it a
// lifetime of 10 minutes. Use a new one for every order, for example
// rand.Text from crypto/rand. Reuse is not checked here.
//
// payload is the order as a JSON object with the fields of
// [CreateInvoiceRequest] that the widget page lists. The same bytes are
// signed and encoded, never changed, so whitespace around the object is
// an error, including the newline that [json.Encoder] adds. The docs
// build the string with JSON.stringify; write the JSON the same way:
// compact, and with [json.Encoder.SetEscapeHTML] off, because
// [json.Marshal] escapes <, > and &. U+2028 and U+2029 are escaped by
// encoding/json in any case.
//
// Take the amount and the items from the server's own data, not from
// the browser. Put nothing in the order that the buyer should not see:
// the page receives all of it. The function has no client, so the checks
// of [WithMode] do not apply to the payload.
//
// The docs describe the button as being in beta. The signature follows
// the published algorithm and has not been verified against the live
// bank.
//
// The error matches [ErrInvalidMonoPayKey], [ErrEmptyID],
// [ErrInvalidMonoPayRequestID] or [ErrInvalidMonoPayPayload] and does
// not quote the input.
//
// Docs: https://monobank.ua/api-docs/acquiring/methods/monopay/docs--signature-example
// and https://monobank.ua/api-docs/acquiring/methods/monopay/docs--js-widget
//
// An empty or blank requestID returns [ErrEmptyID]: nothing is signed.
func SignMonoPayOrder(key *ecdsa.PrivateKey, requestID string, payload []byte) (*MonoPaySignedOrder, error) {
	if err := checkMonoPayKey(key); err != nil {
		return nil, err
	}
	if blankID(requestID) {
		return nil, emptyID("requestID")
	}
	if !utf8.ValidString(requestID) {
		return nil, fmt.Errorf("%w: not UTF-8", ErrInvalidMonoPayRequestID)
	}
	if err := checkMonoPayPayload(payload); err != nil {
		return nil, err
	}
	sig, err := signMonoPay(key, payload, requestID)
	if err != nil {
		return nil, fmt.Errorf("sign monopay order: %w", err)
	}

	return &MonoPaySignedOrder{
		Signature:     base64.StdEncoding.EncodeToString(sig),
		RequestID:     requestID,
		PayloadBase64: base64.StdEncoding.EncodeToString(payload),
	}, nil
}

// ParseMonoPayPrivateKey reads the merchant's P-256 private key for
// [SignMonoPayOrder] from PEM: unencrypted SEC 1 ("EC PRIVATE KEY") or
// unencrypted PKCS#8 ("PRIVATE KEY"). A key with a passphrase is not
// supported in either form. The first block of either type is used and
// blocks of other types are skipped, so the "EC PARAMETERS" block that
// `openssl ecparam -name prime256v1 -genkey` writes before the key does
// no harm.
//
// Both forms can carry the public key next to the private one, in the
// publicKey field of the SEC 1 structure, which PKCS#8 also wraps.
// PKCS#8 version 2 (RFC 5958) has a publicKey field of its own as well.
// Each of them that is there has to be the public key of this private
// key, as an uncompressed or compressed point; otherwise the key is
// refused, because its signatures would not verify against that public
// key once it is registered with the bank. A key without a public key is
// accepted.
//
// The error matches [ErrInvalidMonoPayKey].
//
// Docs: https://monobank.ua/api-docs/acquiring/methods/monopay/docs--signature-example
func ParseMonoPayPrivateKey(pemBytes []byte) (*ecdsa.PrivateKey, error) {
	encrypted := false
	for {
		var block *pem.Block
		block, pemBytes = pem.Decode(pemBytes)
		if block == nil && encrypted {
			return nil, errEncryptedMonoPayKey
		}
		if block == nil {
			return nil, fmt.Errorf("%w: no EC PRIVATE KEY or PRIVATE KEY block in the PEM", ErrInvalidMonoPayKey)
		}

		var parsed any
		var err error
		switch block.Type {
		case "EC PRIVATE KEY":
			// RFC 1421 header of a SEC 1 key with a passphrase.
			if strings.HasSuffix(block.Headers["Proc-Type"], "ENCRYPTED") {
				return nil, errEncryptedMonoPayKey
			}
			parsed, err = x509.ParseECPrivateKey(block.Bytes)
		case "PRIVATE KEY":
			parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		case "ENCRYPTED PRIVATE KEY":
			encrypted = true
			continue
		default:
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidMonoPayKey, err)
		}
		key, ok := parsed.(*ecdsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("%w: expected ECDSA, got %T", ErrInvalidMonoPayKey, parsed)
		}
		if err := checkMonoPayKey(key); err != nil {
			return nil, err
		}
		if err := checkEmbeddedMonoPayPublicKey(key, block); err != nil {
			return nil, err
		}

		return key, nil
	}
}

// monoPayOneAsymmetricKey is the OneAsymmetricKey of RFC 5958, section 2.
// Without PublicKey it is the PrivateKeyInfo of RFC 5208. The optional
// fields are raw for the reason given at [monoPayECPrivateKey].
type monoPayOneAsymmetricKey struct {
	Version    int
	Algorithm  asn1.RawValue
	PrivateKey []byte
	Attributes asn1.RawValue `asn1:"optional,tag:0"`
	PublicKey  asn1.RawValue `asn1:"optional,tag:1"`
}

// monoPayECPrivateKey is the ECPrivateKey of RFC 5915, section 3. The
// optional fields are raw: encoding/asn1 treats an optional field of an
// unexpected type as absent, and a malformed public key has to be seen.
type monoPayECPrivateKey struct {
	Version    int
	PrivateKey []byte
	Parameters asn1.RawValue `asn1:"optional,tag:0"`
	PublicKey  asn1.RawValue `asn1:"optional,tag:1"`
}

// checkEmbeddedMonoPayPublicKey refuses a block with a public key that is
// not the one of key. crypto/x509 ignores those fields and derives the
// public key from the private one, so [checkMonoPayKey] cannot see the
// difference. block is the one key was read from.
func checkEmbeddedMonoPayPublicKey(key *ecdsa.PrivateKey, block *pem.Block) error {
	own, err := key.PublicKey.Bytes()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidMonoPayKey, err)
	}

	der := block.Bytes
	if block.Type == "PRIVATE KEY" {
		var outer monoPayOneAsymmetricKey
		if _, err := asn1.Unmarshal(der, &outer); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidMonoPayKey, err)
		}
		// The version is not looked at, as in crypto/x509: a public key
		// that is there is checked in any version.
		if !absentOrOwnMonoPayPublicKey(outer.PublicKey, "tag:1", own) {
			return errMonoPayPublicKeyMismatch
		}
		der = outer.PrivateKey
	}
	var ec monoPayECPrivateKey
	if _, err := asn1.Unmarshal(der, &ec); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidMonoPayKey, err)
	}
	if !absentOrOwnMonoPayPublicKey(ec.PublicKey, "explicit,tag:1", own) {
		return errMonoPayPublicKeyMismatch
	}

	return nil
}

// absentOrOwnMonoPayPublicKey reports whether an optional BIT STRING
// field, tagged as params say, is absent or holds the point own, which is
// given uncompressed.
func absentOrOwnMonoPayPublicKey(field asn1.RawValue, params string, own []byte) bool {
	if len(field.FullBytes) == 0 {
		return true
	}
	var public asn1.BitString
	rest, err := asn1.UnmarshalWithParams(field.FullBytes, &public, params)
	if err != nil || len(rest) != 0 || public.BitLength != 8*len(public.Bytes) {
		return false
	}
	// SEC 1, section 2.3.3: 4, X, Y, or 2 plus the parity of Y, X.
	compressed := append([]byte{2 | own[64]&1}, own[1:33]...)

	return bytes.Equal(public.Bytes, own) || bytes.Equal(public.Bytes, compressed)
}

// checkMonoPayKey refuses a key that cannot sign. crypto/ecdsa panics on
// a missing number, so those are checked before it sees the key. It also
// accepts a public half that belongs to another key, and a signature
// made with such a key would not verify.
func checkMonoPayKey(key *ecdsa.PrivateKey) error {
	if key == nil {
		return fmt.Errorf("%w: nil key", ErrInvalidMonoPayKey)
	}
	if key.Curve != elliptic.P256() {
		return fmt.Errorf("%w: expected P-256", ErrInvalidMonoPayKey)
	}
	if key.D == nil || key.X == nil || key.Y == nil { //nolint:staticcheck // Bytes panics on nil
		return fmt.Errorf("%w: incomplete key", ErrInvalidMonoPayKey)
	}
	raw, err := key.Bytes()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidMonoPayKey, err)
	}
	own, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidMonoPayKey, err)
	}
	if !own.PublicKey.Equal(&key.PublicKey) {
		return fmt.Errorf("%w: the public key does not match the private key", ErrInvalidMonoPayKey)
	}

	return nil
}

func checkMonoPayPayload(payload []byte) error {
	switch {
	case len(payload) == 0:
		return fmt.Errorf("%w: empty", ErrInvalidMonoPayPayload)
	case !utf8.Valid(payload):
		// json.Valid accepts such strings.
		return fmt.Errorf("%w: not UTF-8", ErrInvalidMonoPayPayload)
	case payload[0] != '{' || payload[len(payload)-1] != '}':
		return fmt.Errorf("%w: not a JSON object without whitespace around it", ErrInvalidMonoPayPayload)
	case !json.Valid(payload):
		return fmt.Errorf("%w: not valid JSON", ErrInvalidMonoPayPayload)
	}

	return nil
}

// signMonoPay returns the ASN.1 DER signature of payload followed by
// requestID. A nil random source selects the deterministic RFC 6979
// signature.
func signMonoPay(key *ecdsa.PrivateKey, payload []byte, requestID string) ([]byte, error) {
	h := sha256.New()
	h.Write(payload)
	h.Write([]byte(requestID))

	return key.Sign(nil, h.Sum(nil), crypto.SHA256)
}
