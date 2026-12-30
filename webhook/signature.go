// Package webhook provides server-side helpers for monobank webhooks:
// signature verification, payload parsing, a mountable http.Handler
// with automatic key rotation, plus an in-memory deduper that
// absorbs Mono's 60-second and 600-second redeliveries.
//
// The SDK expects each webhook body to be signed with ECDSA on the
// secp256k1 curve, with the key identifier in X-Key-Id and the
// signature in X-Sign, verified against the key the bank publishes at
// /bank/sync ([bank.Client.ServerKey]). monobank support (December
// 2026) said the signing key has changed once in all time, recently;
// expect another change and keep checking. Note that the personal API
// spec (v261218) documents neither these headers nor any signature on
// /personal/webhook events — it describes /bank/sync only as the
// bank's public key, its id and the server time. The scheme follows
// community documentation; if events arrive unsigned, [Handler]
// answers 401 to all of them and Mono switches the webhook off after
// three failed deliveries (see [Handler]).
//
// For "batteries included" use [NewHandler] — it loads the key on the
// first webhook that needs it (or in [Handler.Warm]) and keeps it in a
// cache, refetches it when X-Key-Id stops matching, verifies the
// signature, parses the body, filters duplicates (in memory by default,
// or via your [Deduper], [ContextDeduper] or [ClaimDeduper]), and
// invokes your callback. If you integrate it into your own HTTP
// framework with your own routing, use the lower-level [Verify] and
// [Parse] directly.
//
// # Receiving events
//
// A valid signature says that an event comes from monobank, not that it
// is meant for your server. So give the bank an address that cannot be
// guessed, with a random segment in the path
// (https://example.com/webhook/<output of openssl rand -hex 32>), and
// mount the handler on that path only. Keep the address private, and out
// of access logs; if it leaks, set a new one with
// personal.Client.SetWebHook.
//
// To receive only some accounts' events, list them in
// [Options.Accounts]. Take the ids from client-info, and add the ones it
// does not list: events also arrive for a card somebody shared with you
// and for some jars.
//
// When an event should trigger something of its own, check what that
// depends on. For a charity event where a donation gets a ticket, that
// is the jar the money came to, the amount and the comment, and the
// ticket is issued once per transaction id.
package webhook

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
)

// Signature verification errors.
var (
	// ErrBadSignature indicates the signature does not match the body
	// for the given key. Check via errors.Is.
	ErrBadSignature = errors.New("webhook signature is invalid")
	// ErrBadSignatureEncoding indicates X-Sign is not valid base64.
	ErrBadSignatureEncoding = errors.New("X-Sign is not valid base64")
	// ErrMissingPubKey indicates an attempt to verify with a nil key.
	ErrMissingPubKey = errors.New("missing public key")
)

// Length of the "raw" (r||s) signature for secp256k1: two 32-byte
// coordinates.
const rawSigLen = 64

// Verify returns nil only when xSign is a valid ECDSA signature over
// body produced by the private key that corresponds to pub. Both
// forms Mono has historically used are supported: raw r||s (64
// bytes, base64) and ASN.1 DER — both are normalized to DER and
// verified via [ecdsa.VerifyASN1], which rejects trailing bytes.
//
// You typically do not call Verify directly because [Handler] does
// it for you. Exceptions: integration into an external HTTP
// framework or writing test helpers.
//
// Verify checks only the signature. See "Receiving events" in the
// package documentation before acting on an event.
func Verify(pub *ecdsa.PublicKey, body []byte, xSign string) error {
	if pub == nil {
		return ErrMissingPubKey
	}
	sig, err := decodeSignature(xSign)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(body)

	// Strict DER path first. ecdsa.VerifyASN1 rejects any trailing
	// bytes, eliminating the signature malleability that plain
	// asn1.Unmarshal would allow.
	if ecdsa.VerifyASN1(pub, digest[:], sig) {
		return nil
	}

	// Fallback: raw r||s (64 bytes). Re-marshal to DER and reuse
	// VerifyASN1 so there is exactly one verification primitive.
	if len(sig) == rawSigLen {
		der, err := marshalRawSigToDER(sig)
		if err == nil && ecdsa.VerifyASN1(pub, digest[:], der) {
			return nil
		}
	}

	return ErrBadSignature
}

// decodeSignature decodes X-Sign and refuses what no key can verify: not
// base64, or neither 64 bytes nor an ASN.1 sequence of two integers.
func decodeSignature(xSign string) ([]byte, error) {
	sig, err := base64.StdEncoding.DecodeString(xSign)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSignatureEncoding, err)
	}
	if len(sig) == rawSigLen {
		return sig, nil
	}
	var der struct{ R, S *big.Int }
	if rest, err := asn1.Unmarshal(sig, &der); err != nil || len(rest) > 0 {
		return nil, fmt.Errorf("%w: X-Sign is neither 64 bytes nor DER", ErrBadSignature)
	}

	return sig, nil
}

// marshalRawSigToDER converts a 64-byte r||s big-endian signature
// (Mono's historical encoding for secp256k1) to a DER SEQUENCE of
// two INTEGERs, which ecdsa.VerifyASN1 expects.
func marshalRawSigToDER(sig []byte) ([]byte, error) {
	if len(sig) != rawSigLen {
		return nil, errors.New("raw signature must be 64 bytes")
	}
	r := new(big.Int).SetBytes(sig[:rawSigLen/2])
	s := new(big.Int).SetBytes(sig[rawSigLen/2:])
	return asn1.Marshal(struct{ R, S *big.Int }{R: r, S: s})
}
