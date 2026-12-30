package corporate

import (
	"bytes"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

// ErrPublicKeyMismatch is returned by [Client.Register],
// [Client.RegistrationStatus] and [Client.RegistrationCancel] when the public
// key given is not the one the client signs with. Nothing is sent: the bank
// checks X-Sign with the key from the body.
var ErrPublicKeyMismatch = errors.New("corporate: the public key is not the one the client signs with")

// ErrNoPublicKey is returned by the same calls when no public key is given
// and the client's maker has no PublicKeyPEM method to take it from, as
// [auth.CorpAuthMaker] does. Nothing is sent.
var ErrNoPublicKey = errors.New("corporate: no public key given, and the auth maker does not tell its own")

// registrationKey returns the key to send for given: the maker's own when
// none is given, otherwise given as it is. When the maker tells its key,
// another one is refused.
func (c *Client) registrationKey(given []byte) ([]byte, error) {
	maker, ok := c.authMaker.(interface{ PublicKeyPEM() ([]byte, error) })
	if !ok {
		if len(given) == 0 {
			return nil, ErrNoPublicKey
		}

		return given, nil
	}
	own, err := maker.PublicKeyPEM()
	if err != nil {
		if len(given) > 0 {
			return given, nil // nothing to compare it with
		}

		return nil, fmt.Errorf("corporate: public key of the auth maker: %w", err)
	}
	if len(given) == 0 {
		return own, nil
	}
	if !samePublicKey(given, own) {
		return nil, ErrPublicKeyMismatch
	}

	return given, nil
}

// samePublicKey compares the keys and not the texts: one key has several PEM
// forms (line ends, a compressed point, explicit curve parameters).
func samePublicKey(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	p, q := publicPoint(a), publicPoint(b)

	return p != nil && q != nil && p.IsEqual(q)
}

// publicPoint reads the point of a PEM public key, or returns nil.
func publicPoint(text []byte) *secp256k1.PublicKey {
	block, _ := pem.Decode(text)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil
	}
	var info struct {
		Algorithm asn1.RawValue
		Key       asn1.BitString
	}
	if _, err := asn1.Unmarshal(block.Bytes, &info); err != nil {
		return nil
	}
	point, err := secp256k1.ParsePubKey(info.Key.Bytes)
	if err != nil {
		return nil
	}

	return point
}

// withoutKeyID signs like the authorizer in it and leaves X-Key-Id out. The
// spec says that the registration calls do not need it: the bank checks
// X-Sign with the key from the body, and does not know the id before it
// approves the application.
type withoutKeyID struct{ auth.Authorizer }

func (a withoutKeyID) SetAuth(r *http.Request) error {
	if err := a.Authorizer.SetAuth(r); err != nil {
		return err
	}
	if r != nil {
		r.Header.Del("X-Key-Id")
	}

	return nil
}
