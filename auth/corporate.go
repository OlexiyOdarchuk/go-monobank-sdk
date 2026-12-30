package auth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// Permission represents the permissions for corporate authorization:
// one letter per permission. The SDK sends them in the X-Permissions
// header on POST /personal/auth/request, and the signed string becomes
// X-Time + X-Permissions + path, as the corporate spec (v261113)
// defines it. Without the header the bank requests every permission
// the company has (GET /personal/corp/settings, field permission).
//
// The spec defines these letters: p (full name), s (personal accounts
// with balance and statements), f (FOP accounts with balance and
// statements), S (list of personal IBANs, no balance or statements),
// F (list of FOP IBANs), j (jars, needs sendIds in the request body),
// A (whether the client is an adult), d (monoID identification, granted
// only on separate review). It also says that i cannot be combined with
// other letters, without defining it, mentions m for accountants
// (client-info, managedClients) and g for payments (monoID, clientId).
// Only the separate client-info response for c (Checkbox) is undocumented.
//
// The typed string protects against accidental typos: the compiler
// will not let you pass "x" where a [Permission] is expected. When
// you need the value as a plain string (for example, for logs),
// convert explicitly: string(p).
type Permission string

// Constants for the letters the corporate spec defines (see
// [Permission]). The ones it mentions without defining, i, m, g and c,
// have none: use Permission("m") and so on. A lower-case and an upper-case
// letter are different permissions.
//
// The personal spec says only that the permissions field has one letter
// per permission, and names one letter: A, the grant that makes isAdult
// appear, with the same meaning as in the corporate spec. The other
// letters are defined only by the corporate spec.
const (
	// PermSt is "s": personal accounts with balance and their
	// statements.
	PermSt Permission = "s"
	// PermPI is "p": the client's full name.
	PermPI Permission = "p"
	// PermFOP is "f": sole-proprietor (FOP) accounts with balance and
	// their statements.
	PermFOP Permission = "f"
	// PermAccountList is "S": the list of the client's personal accounts
	// (IBAN) without balance or statements. With "s" the same accounts
	// come with both.
	PermAccountList Permission = "S"
	// PermFOPList is "F": the list of the client's sole-proprietor (FOP)
	// accounts (IBAN) without balance or statements. With "f" the same
	// accounts come with both.
	PermFOPList Permission = "F"
	// PermJar is "j": the client's jars and their statements, only the
	// jars whose sendId the request carries. The bank refuses a request
	// with "j" and no sendIds, and sendIds without "j", so ask for it
	// with [github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate.Client.AuthWithOptions],
	// which takes the sendIds in AuthOptions.SendIDs.
	PermJar Permission = "j"
	// PermAdult is "A": whether the client is an adult (18 or older).
	// Without it the isAdult field of the client info is absent, and its
	// absence says nothing about the client's age. The personal spec
	// calls this letter a grant and gives it the same meaning.
	PermAdult Permission = "A"
	// PermMonoID is "d": identification of the client through monoID.
	// The spec says the bank grants it only after a separate review,
	// usually to government bodies. Use the corporate client's
	// MonoID method for its separate client-info response.
	PermMonoID Permission = "d"
)

// Errors that may surface from the corporate-authorization helpers.
// [NewCorpAuthMaker] wraps every failure in [ErrDecodePrivateKey] and,
// where it applies, also in one of the more specific errors, so both
// match with errors.Is.
var (
	// ErrDecodePrivateKey indicates that the private key could not be
	// loaded.
	ErrDecodePrivateKey = errors.New("failed to decode private key")
	// ErrEncodePublicKey indicates that the SHA-1 of the public key
	// (needed as X-Key-Id) could not be produced.
	ErrEncodePublicKey = errors.New("failed to encode public key with sha1")
	// ErrNoPrivateKey indicates that the input bytes contain no PEM
	// block of type "EC PRIVATE KEY" or "PRIVATE KEY".
	ErrNoPrivateKey = errors.New("failed to find private key block")
	// ErrInvalidEC indicates that the key is not a valid secp256k1
	// private key: it names another curve or algorithm, its scalar is
	// outside [1, n), or the public key stored with it does not match.
	ErrInvalidEC = errors.New("invalid elliptic curve private key value")
	// ErrInvalidPrivateKey indicates an invalid private-key length
	// after stripping leading zeros (must be ≤ 32 bytes).
	ErrInvalidPrivateKey = errors.New("invalid private key length")

	// errEncryptedKey has no exported name: like the other forms that do
	// not load, it is for the person who prepares the file.
	errEncryptedKey = errors.New("the private key is encrypted; decrypt it first, " +
		"for example with openssl ec -in key.pem -out plain.pem")
)

// CorpAuthMakerAPI is the factory of per-call corporate authorizers.
// The corporate client uses it to pick the right scope for each
// request: either a request-id (for requests about data of an
// already-approved client) or permissions (for the initial
// /personal/auth/request).
type CorpAuthMakerAPI interface {
	// New returns an Authorizer for endpoints that pass the request-id
	// in X-Request-Id.
	New(requestID string) Authorizer

	// NewPermissions returns an Authorizer for /personal/auth/request,
	// passing permissions in X-Permissions. With an empty list no
	// header is sent, and the bank requests every permission of the
	// company (see [Permission]).
	NewPermissions(permissions ...Permission) Authorizer
}

// CorpAuthMaker holds the private ECDSA key (secp256k1) and the
// X-Key-Id derived from it (SHA-1 of the uncompressed public point).
// It produces per-request Authorizers that sign each request the way
// Mono expects.
type CorpAuthMaker struct {
	privateKey *ecdsa.PrivateKey
	// KeyID is the service's X-Key-Id: hex(sha1(uncompressed-pubkey)).
	KeyID string

	// now is a test seam for X-Time; nil means time.Now.
	now func() time.Time
}

func (c *CorpAuthMaker) clock() time.Time {
	if c.now != nil {
		return c.now()
	}

	return time.Now()
}

// ecPrivateKey is ECPrivateKey from SEC1. The curve and the public key
// are raw: the curve may be a named-curve OID or explicit parameters
// (openssl ec -param_enc explicit), and decoding a SEQUENCE into an
// OID field would leave both fields empty without an error. Elements
// that are none of these fields are found by hasLeftoverElements.
type ecPrivateKey struct {
	Version    int
	PrivateKey []byte
	Params     asn1.RawValue `asn1:"optional,explicit,tag:0"`
	PublicKey  asn1.RawValue `asn1:"optional,explicit,tag:1"`
}

// specifiedECDomain is SpecifiedECDomain (SEC1 C.2), the explicit form
// of the curve parameters.
type specifiedECDomain struct {
	Version  int
	FieldID  ecFieldID
	Curve    ecCurve
	Base     []byte
	Order    *big.Int
	Cofactor *big.Int `asn1:"optional"`
}

type ecFieldID struct {
	FieldType asn1.ObjectIdentifier
	Prime     *big.Int
}

type ecCurve struct {
	A, B []byte
	Seed asn1.BitString `asn1:"optional"`
}

// oidPrimeField is prime-field (X9.62), the field type of secp256k1.
var oidPrimeField = asn1.ObjectIdentifier{1, 2, 840, 10045, 1, 1}

// pkcs8PrivateKey is PrivateKeyInfo from RFC 5208 (OneAsymmetricKey in
// RFC 5958). What may follow the private key, the attributes and the
// public key, is read by checkAfterPKCS8Key.
type pkcs8PrivateKey struct {
	Version    int
	Algo       algorithmIdentifier
	PrivateKey []byte
}

// algorithmIdentifier is pkix.AlgorithmIdentifier that keeps its own DER,
// to find elements that are none of its fields.
type algorithmIdentifier struct {
	Raw        asn1.RawContent
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue `asn1:"optional"`
}

const (
	ecPrivateKeyBlockType    = "EC PRIVATE KEY"
	pkcs8PrivateKeyBlockType = "PRIVATE KEY"
	encryptedKeyBlockType    = "ENCRYPTED PRIVATE KEY"
	ecPrivateKeyVersion      = 1

	pkcs8PrivateKeyFields = 3 // of pkcs8PrivateKey
	pkcs8AttributesTag    = 0 // [0] IMPLICIT SET OF Attribute, RFC 5958
	pkcs8PublicKeyTag     = 1 // [1] IMPLICIT BIT STRING, RFC 5958
)

// NewCorpAuthMaker builds a [CorpAuthMaker] from a PEM-encoded
// secp256k1 private key, either SEC1 ("EC PRIVATE KEY", what
// openssl ecparam -genkey writes) or unencrypted PKCS#8
// ("PRIVATE KEY", what openssl genpkey writes). Other PEM blocks, such
// as "EC PARAMETERS", are skipped. Text with more than one block of
// these two kinds is refused, also when they hold the same key: keep
// the key meant for the bank in a file of its own.
//
// An encrypted key ("ENCRYPTED PRIVATE KEY", or a block with the header
// "Proc-Type: 4,ENCRYPTED") is not decrypted here: the error says that
// it is encrypted. Decrypt it first, for example with
// openssl ec -in key.pem -out plain.pem.
//
// The key is checked before use: the curve in the key, given as an OID
// or as explicit parameters (openssl ec -param_enc explicit), must be
// secp256k1, the scalar must be in [1, n), and a public key stored
// with it, inside SEC1 or in the [1] of PKCS#8 (RFC 5958), an empty one
// included, must be a BIT STRING without unused bits and match the one
// derived from the scalar. A key for another curve would otherwise load
// and sign with a different key than the one registered with the bank.
//
// A SEC1 key, on its own or inside PKCS#8, with elements besides the
// version, the scalar, the curve and the public key, or with these out
// of order, is refused, and so is a SEC1 or PKCS#8 key followed by other
// bytes in its block.
//
// A PKCS#8 key is refused when its version is not 0 or 1, when its
// AlgorithmIdentifier has elements besides the algorithm and the curve,
// and when the private key is followed by an element that is not
// context-specific. Attributes [0] can appear once, immediately after
// the private key. The optional public key [1] can appear once, before
// unknown extensions. The content of the attributes ([0]) and of unknown
// context-specific elements after the private key is ignored, but both
// must be constructed, and an unknown one must hold exactly one readable
// element.
//
// To replace a key file that is refused for its form, export the key
// again from the program that made it and check that KeyID is the one
// registered with the bank.
//
// The error wraps [ErrDecodePrivateKey] and, where it applies,
// [ErrNoPrivateKey], [ErrInvalidEC] or [ErrInvalidPrivateKey].
func NewCorpAuthMaker(secKey []byte) (*CorpAuthMaker, error) {
	privateKey, err := decodePrivateKey(secKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecodePrivateKey, err)
	}

	// X-Key-Id = hex(sha1(uncompressed-pubkey)). SHA-1 here is the
	// bank's chosen format (not a crypto weakness: it is only an
	// identifier, not a signature). The point is serialized via
	// secp256k1.SerializeUncompressed (the deprecated elliptic.Marshal
	// is replaced by the native method).
	pkBytes := serializeECDSAPubKeyUncompressed(&privateKey.PublicKey)
	hash := sha1.New()
	if _, err := hash.Write(pkBytes); err != nil {
		return nil, ErrEncodePublicKey
	}
	keyID := hex.EncodeToString(hash.Sum(nil))

	return &CorpAuthMaker{
		privateKey: privateKey,
		KeyID:      keyID,
	}, nil
}

// LogValue is the slog serializer that hides the private ECDSA key.
// Without it, `slog.Info("maker", "v", maker)` would dump the raw key
// coordinates.
func (c *CorpAuthMaker) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("KeyID", c.KeyID),
		slog.String("privateKey", "***"),
	)
}

// Format prints the same masked view as [CorpAuthMaker.LogValue] for
// every verb.
func (c *CorpAuthMaker) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// New returns a [Corp] authorizer bound to the given requestID. An
// empty requestID is used for endpoints signed without one (for
// example /personal/corp/settings, /personal/auth/registration):
// their X-Sign covers X-Time + path. Such requests carry
// X-Key-Id too; the corporate client removes it from the registration
// calls, which per the spec do not need it (there the bank checks the
// signature with the public key from the body).
func (c *CorpAuthMaker) New(requestID string) Authorizer {
	return Corp{maker: c, requestID: requestID}
}

// NewPermissions returns a [Corp] authorizer bound to a set of
// permissions (sent in X-Permissions). Used only for
// /personal/auth/request — for other endpoints use [CorpAuthMaker.New].
//
// A letter given more than once is sent once, in the place it first
// appeared: the bank answers a repeated letter with 400 "Duplicate
// values in 'X-Permissions'". An empty permission is dropped; callers who
// need it refused use Auth or AuthWithOptions of the corporate client.
func (c *CorpAuthMaker) NewPermissions(permissions ...Permission) Authorizer {
	var b strings.Builder
	for _, p := range permissions {
		for _, l := range string(p) {
			if !strings.ContainsRune(b.String(), l) {
				b.WriteRune(l)
			}
		}
	}

	return Corp{maker: c, permissions: b.String()}
}

// Corp is the corporate Authorizer for a single request. Do not
// construct it directly; obtain one via [CorpAuthMaker.New] or
// [CorpAuthMaker.NewPermissions].
type Corp struct {
	maker       *CorpAuthMaker
	requestID   string
	permissions string
}

// LogValue implements [slog.LogValuer]. The request id is hidden, as in
// the types of package corporate; the key id and the permissions are not
// secret.
func (a Corp) LogValue() slog.Value {
	var attrs []slog.Attr
	if a.maker != nil {
		attrs = append(attrs, slog.String("KeyID", a.maker.KeyID))
	}
	if a.requestID != "" {
		attrs = append(attrs, slog.String("requestId", redact.Secret(a.requestID)))
	}
	if a.permissions != "" {
		attrs = append(attrs, slog.String("permissions", a.permissions))
	}

	return slog.GroupValue(attrs...)
}

// Format prints the same masked view as [Corp.LogValue] for every verb.
func (a Corp) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// SetAuth signs the outgoing request and sets the X-Key-Id, X-Time,
// X-Sign headers plus either X-Request-Id or X-Permissions depending
// on how this Corp was constructed. A nil request is a no-op; a
// request without a URL returns an error (the signature requires the
// path).
//
// The signed string is X-Time, then the actor (X-Request-Id or
// X-Permissions, nothing for endpoints with neither), then URL.Path:
// no domain, no query. URL.Path is the decoded path. When escaping
// changes a segment (an account id with "/", "%" or a space), the path
// on the wire is URL.EscapedPath and differs from the signed one; the
// spec asks for "the actual request path" and does not say which form
// the bank verifies, so the SDK keeps signing the decoded one.
//
// Clock skew: X-Time is time.Now().Unix() on the caller's host. The
// bank accepts at most 10 minutes of difference either way and answers
// anything else with 400 "Invalid header 'X-Time'". Run NTP (chrony /
// systemd-timesyncd) and alert on drift > 30s.
func (a Corp) SetAuth(r *http.Request) error {
	if r == nil {
		return nil
	}

	var actor string
	switch {
	case a.requestID != "":
		actor = a.requestID
		r.Header.Set("X-Request-Id", actor)
	case a.permissions != "":
		actor = a.permissions
		r.Header.Set("X-Permissions", actor)
	}

	timestamp := strconv.FormatInt(a.maker.clock().Unix(), 10)

	if r.URL == nil {
		return errors.New("missing URL in request")
	}
	sign, err := a.sign(timestamp, actor, r.URL.Path)
	if err != nil {
		return fmt.Errorf("calculate Sign: %w", err)
	}

	r.Header.Set("X-Key-Id", a.maker.KeyID)
	r.Header.Set("X-Time", timestamp)
	r.Header.Set("X-Sign", sign)

	return nil
}

// sign computes Sign = base64(ECDSA(SHA-256(X-Time | actor | URL.Path))),
// where actor is the X-Request-Id or X-Permissions value (empty for
// endpoints that have neither). Concatenation uses no separators.
//
// Only the path is signed, never the domain or the query string: the
// spec says so for every endpoint, and for monoKEP status and cancel
// it adds that query parameters are not signed.
// For which form of the path, see [Corp.SetAuth].
func (a Corp) sign(timestamp, actor, urlPath string) (string, error) {
	return a.signString(timestamp + actor + urlPath)
}

func (a Corp) signString(str string) (string, error) {
	hash := sha256.Sum256([]byte(str))

	// ecdsa.SignASN1 produces DER-encoded (r,s) directly, replacing
	// the manual ecdsa.Sign + asn1.Marshal pair and dropping the
	// math/big dependency on the hot path.
	der, err := ecdsa.SignASN1(rand.Reader, a.maker.privateKey, hash[:])
	if err != nil {
		return "", err
	}

	return base64.StdEncoding.EncodeToString(der), nil
}

// serializeECDSAPubKeyUncompressed returns the uncompressed encoding
// (SEC1 §2.3.3) of a secp256k1 point: one prefix byte 0x04 + X
// (32 bytes, left-padded) + Y (32 bytes, left-padded). It replaces
// the deprecated elliptic.Marshal.
func serializeECDSAPubKeyUncompressed(pub *ecdsa.PublicKey) []byte {
	const coordSize = 32
	out := make([]byte, 1+2*coordSize)
	out[0] = 0x04
	xb := pub.X.Bytes()
	yb := pub.Y.Bytes()
	copy(out[1+coordSize-len(xb):1+coordSize], xb)
	copy(out[1+2*coordSize-len(yb):], yb)
	return out
}

// decodePrivateKey extracts a secp256k1 ECDSA private key from the only
// SEC1 ("EC PRIVATE KEY") or PKCS#8 ("PRIVATE KEY") PEM block.
func decodePrivateKey(b []byte) (*ecdsa.PrivateKey, error) {
	// By the BEGIN markers, not the decoded blocks: pem.Decode skips a
	// damaged block without a word, and the key meant may be that one.
	count := 0
	for _, typ := range []string{ecPrivateKeyBlockType, pkcs8PrivateKeyBlockType} {
		count += bytes.Count(b, []byte("-----BEGIN "+typ+"-----"))
	}
	if count > 1 {
		return nil, fmt.Errorf("the PEM text has %d private-key blocks, want one", count)
	}
	encrypted := bytes.Contains(b, []byte("-----BEGIN "+encryptedKeyBlockType+"-----"))
	for {
		var block *pem.Block
		block, b = pem.Decode(b)
		if block == nil {
			if count == 0 && encrypted {
				return nil, fmt.Errorf("%w: %w", ErrNoPrivateKey, errEncryptedKey)
			}

			return nil, ErrNoPrivateKey
		}
		if block.Type != ecPrivateKeyBlockType && block.Type != pkcs8PrivateKeyBlockType {
			continue
		}
		// RFC 1421: the header of a key encrypted in the legacy form.
		if strings.HasSuffix(block.Headers["Proc-Type"], "ENCRYPTED") {
			return nil, errEncryptedKey
		}
		if block.Type == ecPrivateKeyBlockType {
			return parseECPrivateKey(block.Bytes)
		}

		return parsePKCS8PrivateKey(block.Bytes)
	}
}

// parsePKCS8PrivateKey reads an unencrypted PKCS#8 blob that holds a
// SEC1 secp256k1 key. crypto/x509 cannot do it: it knows no
// secp256k1.
func parsePKCS8PrivateKey(b []byte) (*ecdsa.PrivateKey, error) {
	var key pkcs8PrivateKey
	rest, err := asn1.Unmarshal(b, &key)
	if err != nil {
		return nil, fmt.Errorf("parse PKCS#8 private key: %w", err)
	}
	if len(rest) > 0 {
		return nil, errors.New("bytes after the PKCS#8 private key")
	}
	if key.Version != 0 && key.Version != 1 {
		return nil, fmt.Errorf("unknown PKCS#8 version %d", key.Version)
	}
	if !key.Algo.Algorithm.Equal(oidPublicKeyECDSA) {
		return nil, fmt.Errorf("%w: PKCS#8 algorithm %v is not EC", ErrInvalidEC, key.Algo.Algorithm)
	}
	if len(key.Algo.Parameters.FullBytes) == 0 {
		return nil, fmt.Errorf("%w: PKCS#8 key without curve parameters", ErrInvalidEC)
	}
	if rest, err := afterElements(key.Algo.Raw, 2); err != nil || len(rest) > 0 {
		return nil, errors.New("PKCS#8 AlgorithmIdentifier has leftover elements")
	}
	if err := checkSecp256k1(key.Algo.Parameters.FullBytes); err != nil {
		return nil, err
	}
	priv, err := parseECPrivateKey(key.PrivateKey)
	if err != nil {
		return nil, err
	}
	if err := checkAfterPKCS8Key(b, &priv.PublicKey); err != nil {
		return nil, err
	}

	return priv, nil
}

// checkAfterPKCS8Key checks what follows the private key in the PKCS#8
// SEQUENCE in der. The optional public key must match pub. The version does
// not matter here: a stored public key is checked with version 0 too.
func checkAfterPKCS8Key(der []byte, pub *ecdsa.PublicKey) error {
	rest, err := afterElements(der, pkcs8PrivateKeyFields)
	if err != nil {
		return errors.New("unreadable PKCS#8 private key")
	}
	previousTag := -1
	for len(rest) > 0 {
		var element asn1.RawValue
		if rest, err = asn1.Unmarshal(rest, &element); err != nil {
			return errors.New("unreadable element after the private key in PKCS#8")
		}
		if element.Class != asn1.ClassContextSpecific {
			return errors.New("unexpected element after the private key in PKCS#8")
		}
		if element.Tag != pkcs8PublicKeyTag {
			if err := checkTaggedElement(element); err != nil {
				return err
			}
			if element.Tag == pkcs8AttributesTag && previousTag >= 0 {
				return errors.New("PKCS#8 attributes out of order: export the key again")
			}
			previousTag = element.Tag
			continue
		}
		if previousTag >= pkcs8PublicKeyTag {
			return fmt.Errorf("%w: repeated or misplaced stored public key in PKCS#8: export the key again", ErrInvalidEC)
		}
		previousTag = element.Tag
		var stored asn1.BitString
		_, err := asn1.UnmarshalWithParams(element.FullBytes, &stored, fmt.Sprintf("tag:%d", pkcs8PublicKeyTag))
		if err != nil || stored.BitLength%8 != 0 {
			return fmt.Errorf("%w: public key in PKCS#8 is not a BIT STRING of whole bytes", ErrInvalidEC)
		}
		if err := checkStoredPublicKey(stored.Bytes, pub); err != nil {
			return err
		}
	}

	return nil
}

// checkTaggedElement checks the form of an element after the private key
// in PKCS#8 that is not the public key: the attributes, or an extension
// unknown to the SDK (RFC 5958 leaves room for them). Both must be
// constructed. The type of an extension is unknown, so it is read as an
// explicit tag around one element: the tag and the length of that element
// must be readable and nothing may follow it. What the element is, an
// unknown universal tag included, is not interpreted. The content of the
// attributes is not read at all.
func checkTaggedElement(element asn1.RawValue) error {
	if !element.IsCompound {
		return fmt.Errorf("primitive [%d] after the private key in PKCS#8", element.Tag)
	}
	if element.Tag == pkcs8AttributesTag {
		return nil
	}
	var content asn1.RawValue
	if rest, err := asn1.Unmarshal(element.Bytes, &content); err != nil || len(rest) > 0 {
		return fmt.Errorf("unreadable [%d] after the private key in PKCS#8", element.Tag)
	}

	return nil
}

// checkStoredPublicKey checks that the point stored with a private key
// is the public key derived from its scalar.
func checkStoredPublicKey(point []byte, pub *ecdsa.PublicKey) error {
	stored, err := secp256k1.ParsePubKey(point)
	if err != nil {
		return fmt.Errorf("%w: stored public key: %w", ErrInvalidEC, err)
	}
	if !stored.ToECDSA().Equal(pub) {
		return fmt.Errorf("%w: stored public key does not match the private key", ErrInvalidEC)
	}

	return nil
}

// parseECPrivateKey reads a SEC1 ASN.1 EC private-key blob and constructs
// an ecdsa.PrivateKey on secp256k1.
func parseECPrivateKey(b []byte) (*ecdsa.PrivateKey, error) {
	var privKey ecPrivateKey
	rest, err := asn1.Unmarshal(b, &privKey)
	if err != nil {
		return nil, fmt.Errorf("failed to parse EC private key: %w", err)
	}
	if len(rest) > 0 {
		return nil, errors.New("bytes after the EC private key")
	}
	if hasLeftoverElements(b, &privKey) {
		return nil, errors.New("EC private key has leftover elements")
	}
	if privKey.Version != ecPrivateKeyVersion {
		return nil, fmt.Errorf("unknown EC private key version %d", privKey.Version)
	}
	// The curve is optional in SEC1 (PKCS#8 names it outside), but when
	// it is there it must be secp256k1: the scalar of a P-256 key is a
	// valid secp256k1 scalar too and would load as a different key.
	if len(privKey.Params.FullBytes) > 0 {
		if err := checkSecp256k1(privKey.Params.Bytes); err != nil {
			return nil, err
		}
	}
	var pub asn1.BitString
	if len(privKey.PublicKey.FullBytes) > 0 {
		rest, err := asn1.Unmarshal(privKey.PublicKey.Bytes, &pub)
		if err != nil || len(rest) > 0 || pub.BitLength%8 != 0 {
			return nil, fmt.Errorf("%w: stored public key is not a BIT STRING of whole bytes", ErrInvalidEC)
		}
	}

	//nolint:staticcheck // SA1019: Mono signs on secp256k1; the deprecated S256() is the only way to get an elliptic.Curve for crypto/ecdsa interop.
	curve := secp256k1.S256()
	// SEC1 allows leading zeros; secp256k1 expects exactly 32 bytes.
	raw := privKey.PrivateKey
	expected := (curve.Params().N.BitLen() + 7) / 8
	for len(raw) > expected && raw[0] == 0 {
		raw = raw[1:]
	}
	if len(raw) > expected {
		return nil, ErrInvalidPrivateKey
	}

	if d := new(big.Int).SetBytes(raw); d.Sign() == 0 || d.Cmp(curve.Params().N) >= 0 {
		return nil, fmt.Errorf("%w: scalar outside [1, n)", ErrInvalidEC)
	}

	padded := make([]byte, expected)
	copy(padded[expected-len(raw):], raw)

	priv := secp256k1.PrivKeyFromBytes(padded).ToECDSA()
	// By the field, not its content: an empty public key is no match either.
	if len(privKey.PublicKey.FullBytes) > 0 {
		if err := checkStoredPublicKey(pub.Bytes, &priv.PublicKey); err != nil {
			return nil, err
		}
	}

	return priv, nil
}

// hasLeftoverElements reports whether the SEQUENCE in der, which decoded
// into key, holds anything besides the fields of key. encoding/asn1 does
// not say so: it leaves an optional field empty when the next element has
// another tag, and ignores what is left at the end of the SEQUENCE.
func hasLeftoverElements(der []byte, key *ecPrivateKey) bool {
	known := 2 // the version and the scalar are not optional
	if len(key.Params.FullBytes) > 0 {
		known++
	}
	if len(key.PublicKey.FullBytes) > 0 {
		known++
	}
	rest, err := afterElements(der, known)

	return err != nil || len(rest) > 0
}

// afterElements returns what follows the first n elements of the
// SEQUENCE in der.
func afterElements(der []byte, n int) ([]byte, error) {
	var seq, element asn1.RawValue
	if _, err := asn1.Unmarshal(der, &seq); err != nil {
		return nil, err
	}
	rest := seq.Bytes
	for range n {
		var err error
		if rest, err = asn1.Unmarshal(rest, &element); err != nil {
			return nil, err
		}
	}

	return rest, nil
}

// checkSecp256k1 accepts the DER of ECParameters that name secp256k1,
// by OID or by explicit parameters equal to those of secp256k1, and
// refuses everything else (another curve, implicitCA) with
// [ErrInvalidEC].
func checkSecp256k1(der []byte) error {
	var raw asn1.RawValue
	if rest, err := asn1.Unmarshal(der, &raw); err != nil || len(rest) > 0 {
		return fmt.Errorf("%w: unreadable curve parameters", ErrInvalidEC)
	}
	if raw.Class != asn1.ClassUniversal {
		return fmt.Errorf("%w: unsupported curve parameters", ErrInvalidEC)
	}
	switch raw.Tag {
	case asn1.TagOID:
		var oid asn1.ObjectIdentifier
		if _, err := asn1.Unmarshal(der, &oid); err != nil {
			return fmt.Errorf("%w: unreadable curve OID", ErrInvalidEC)
		}
		if !oid.Equal(oidSecp256k1) {
			return fmt.Errorf("%w: curve %v, want secp256k1", ErrInvalidEC, oid)
		}

		return nil
	case asn1.TagSequence:
		var d specifiedECDomain
		if _, err := asn1.Unmarshal(der, &d); err != nil {
			return fmt.Errorf("%w: unreadable explicit curve parameters", ErrInvalidEC)
		}
		if !isSecp256k1Domain(&d) {
			return fmt.Errorf("%w: explicit curve parameters are not those of secp256k1", ErrInvalidEC)
		}

		return nil
	default:
		return fmt.Errorf("%w: unsupported curve parameters", ErrInvalidEC)
	}
}

// isSecp256k1Domain compares explicit parameters with secp256k1:
// y^2 = x^3 + 7 over the field of p, base point G, order n, cofactor 1.
func isSecp256k1Domain(d *specifiedECDomain) bool {
	k1 := secp256k1.Params()
	if !d.FieldID.FieldType.Equal(oidPrimeField) || d.FieldID.Prime == nil || d.FieldID.Prime.Cmp(k1.P) != 0 {
		return false
	}
	if new(big.Int).SetBytes(d.Curve.A).Sign() != 0 || new(big.Int).SetBytes(d.Curve.B).Cmp(big.NewInt(7)) != 0 {
		return false
	}
	if d.Order == nil || d.Order.Cmp(k1.N) != 0 {
		return false
	}
	if d.Cofactor != nil && d.Cofactor.Cmp(big.NewInt(int64(k1.H))) != 0 {
		return false
	}
	g, err := secp256k1.ParsePubKey(d.Base)
	if err != nil {
		return false
	}
	gx, gy := g.X(), g.Y()

	return gx.Cmp(k1.Gx) == 0 && gy.Cmp(k1.Gy) == 0
}
