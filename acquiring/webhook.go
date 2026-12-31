package acquiring

import (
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
	"math/big"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
)

// Webhook verification errors.
var (
	// ErrBadSignature indicates that the signature does not match the
	// body.
	ErrBadSignature = errors.New("acquiring: webhook signature is invalid")
	// ErrBadSignatureEncoding indicates that X-Sign is not valid
	// base64.
	ErrBadSignatureEncoding = errors.New("acquiring: X-Sign is not valid base64")
	// ErrMissingPubKey indicates an attempt to verify with a nil key.
	ErrMissingPubKey = errors.New("acquiring: missing public key")
	// ErrInvalidPubKey indicates that the key field does not contain
	// a valid ECDSA public key.
	ErrInvalidPubKey = errors.New("acquiring: invalid public key")
	// ErrWebhookStale is returned by [VerifyWebhookFresh] when the
	// modifiedDate of the payload is older than maxAge. modifiedDate is
	// when the invoice last changed, not when the webhook was sent, so
	// a genuine delivery that arrives late is stale too.
	ErrWebhookStale = errors.New("acquiring: webhook modifiedDate is older than maxAge")
	// ErrWebhookNoTimestamp is returned by [VerifyWebhookFresh] when
	// modifiedDate is absent, cannot be parsed or is in year 1, which is no
	// date.
	ErrWebhookNoTimestamp = errors.New("acquiring: webhook is missing a parseable modifiedDate")
)

// ParsePubKey parses the `key` field of the response of
// GET /api/merchant/pubkey ([Client.PubKey]). Mono sends a
// base64-encoded "PUBLIC KEY" PEM block holding an x.509
// SubjectPublicKeyInfo with an ECDSA public key (NIST P-256). The
// function strips both wrappers and returns a ready
// *ecdsa.PublicKey.
//
//	keyResp, err := cli.PubKey(ctx)
//	if err != nil {
//		return err
//	}
//	pub, err := acquiring.ParsePubKey([]byte(keyResp.Key))
//	if err != nil {
//		return err
//	}
//	// ... use pub for VerifyWebhook
//
// See also [ServerKey.Public] for convenience.
func ParsePubKey(keyB64 []byte) (*ecdsa.PublicKey, error) {
	if len(keyB64) == 0 {
		return nil, fmt.Errorf("%w: empty key", ErrInvalidPubKey)
	}
	// Avoid the string(keyB64) copy by decoding directly into a
	// pre-sized buffer.
	pemBytes := make([]byte, base64.StdEncoding.DecodedLen(len(keyB64)))
	n, err := base64.StdEncoding.Decode(pemBytes, keyB64)
	if err != nil {
		return nil, fmt.Errorf("%w: base64 decode: %v", ErrInvalidPubKey, err)
	}
	pemBytes = pemBytes[:n]
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("%w: no PEM block found", ErrInvalidPubKey)
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPubKey, err)
	}
	ecPub, ok := pub.(*ecdsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("%w: expected ECDSA, got %T", ErrInvalidPubKey, pub)
	}
	// Mono acquiring always signs on P-256 (NIST secp256r1). Other
	// curves are rejected so a MITM cannot substitute a foreign key
	// (for example P-384) on which verify might accidentally pass.
	if ecPub.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: expected P-256, got %s", ErrInvalidPubKey, ecPub.Curve.Params().Name)
	}
	return ecPub, nil
}

// Public is a convenience getter: it parses the Key field via
// [ParsePubKey] and returns a ready *ecdsa.PublicKey. Call after
// [Client.PubKey].
func (k *ServerKey) Public() (*ecdsa.PublicKey, error) {
	if k == nil {
		return nil, ErrMissingPubKey
	}
	return ParsePubKey([]byte(k.Key))
}

// VerifyWebhook returns nil when xSign is a valid ECDSA-SHA256
// signature (ASN.1 DER) over body produced by Mono's private key that
// corresponds to pub. The signature in the webhook is base64-encoded
// in the X-Sign header.
//
// The algorithm is ECDSA with SHA-256 in ASN.1 format, as in the
// Go verification sample of the acquiring docs. Fetch the key via
// [Client.PubKey] and cache it; the docs say to re-request it only
// when verification with the current key stops working.
//
//	pubResp, err := cli.PubKey(ctx)
//	if err != nil {
//		return err
//	}
//	pub, err := pubResp.Public()
//	if err != nil {
//		return err
//	}
//
//	// In the handler that receives the webhook:
//	if err := acquiring.VerifyWebhook(pub, body, r.Header.Get("X-Sign")); err != nil {
//		http.Error(w, "bad sig", http.StatusUnauthorized)
//		return
//	}
//
// IMPORTANT: a valid signature only proves the body came from Mono
// — not when. Mono re-sends a webhook that was not answered with
// HTTP 200 OK; its docs say "up to 3" on one page and "up to 3
// retries" on another and give no timing, so the same body can arrive
// more than once. The signature does not encode a timestamp, so
// deduplicate persistently and, in the consumer, never let a state with
// an older modifiedDate overwrite a newer one. With the body at hand,
// key on the invoiceId and the SHA-256 of the verified body, as
// [WebhookHandler] does: a redelivery repeats the body byte for byte.
// [DedupKey] is for code that has only the parsed state.
func VerifyWebhook(pub *ecdsa.PublicKey, body []byte, xSign string) error {
	if pub == nil {
		return ErrMissingPubKey
	}
	sig, err := decodeSignature(xSign)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(body)
	if !ecdsa.VerifyASN1(pub, hash[:], sig) {
		return ErrBadSignature
	}
	return nil
}

// decodeSignature decodes X-Sign and refuses what no key can verify: not
// base64, or not an ASN.1 sequence of two integers.
func decodeSignature(xSign string) ([]byte, error) {
	sig, err := base64.StdEncoding.DecodeString(xSign)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSignatureEncoding, err)
	}
	var der struct{ R, S *big.Int }
	if rest, err := asn1.Unmarshal(sig, &der); err != nil || len(rest) > 0 {
		return nil, fmt.Errorf("%w: X-Sign is not DER", ErrBadSignature)
	}

	return sig, nil
}

// parseModifiedDate tolerates the small set of layouts Mono has been
// seen to use for modifiedDate over the years. Accepts RFC3339 with
// optional milli/nano fractions and an optional trailing Z. One in year 1 is no
// date, see [noDate].
func parseModifiedDate(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, ErrWebhookNoTimestamp
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.000Z",
		"2006-01-02T15:04:05Z",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil && !noDate(t) {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%w: %q", ErrWebhookNoTimestamp, s)
}

// bodyModifiedDate reads just modifiedDate, without a full ParseWebhook. Of
// two dates neither is the state's.
func bodyModifiedDate(body []byte) (time.Time, error) {
	var probe struct {
		ModifiedDate string `json:"modifiedDate"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return time.Time{}, fmt.Errorf("%w: %v", ErrWebhookNoTimestamp, err)
	}

	root, _ := eventjson.Read(body)
	object, _ := root.(eventjson.Object)
	dates := 0
	for _, m := range object {
		if strings.EqualFold(m.Key, "modifiedDate") {
			dates++
		}
	}
	if dates > 1 {
		return time.Time{}, fmt.Errorf("%w: modifiedDate is repeated", ErrWebhookNoTimestamp)
	}

	return parseModifiedDate(probe.ModifiedDate)
}

// VerifyWebhookFresh is VerifyWebhook plus a check that the payload's
// modifiedDate is no more than maxAge in the past.
//
// Tradeoffs:
//   - The signature check still runs first; an unsigned body never
//     reaches the timestamp check.
//   - modifiedDate is when the invoice last changed, not when the
//     webhook was sent. A delivery delayed by an outage on either
//     side fails this check, and so does every redelivery of it.
//     Mono's docs do not say how many redeliveries there are (up to
//     3, or up to 3 retries) or how far apart, so no maxAge can be
//     derived from them. An event rejected here has to be recovered
//     with [Client.InvoiceStatus].
//   - It does not replace persistent deduplication and ordering by
//     modifiedDate: within maxAge a duplicate is still a duplicate.
//
// Returns [ErrBadSignature] / [ErrBadSignatureEncoding] /
// [ErrMissingPubKey] for crypto failures, [ErrWebhookNoTimestamp]
// when modifiedDate is missing, repeated, unparseable or in year 1, which is no
// date, and [ErrWebhookStale] when the payload is too old.
func VerifyWebhookFresh(pub *ecdsa.PublicKey, body []byte, xSign string, maxAge time.Duration) error {
	if err := VerifyWebhook(pub, body, xSign); err != nil {
		return err
	}
	t, err := bodyModifiedDate(body)
	if err != nil {
		return err
	}
	if maxAge > 0 && time.Since(t) > maxAge {
		return fmt.Errorf("%w: modifiedDate=%s, age=%s, maxAge=%s",
			ErrWebhookStale, t.UTC().Format(time.RFC3339), time.Since(t), maxAge)
	}
	return nil
}

// ParseWebhook decodes the body of an acquiring webhook into
// [InvoiceStatusResponse] — the same shape that [Client.InvoiceStatus]
// returns. Mono sends the full invoice state on a status change, and
// also when the status of a card tokenized via SaveCardData changes.
// The exception is "expired": it is sent only for a hold that was not
// finalized in time (a "processing" webhook comes first) and for an
// unpaid invoice created with SaveCardData, up to 30 seconds late. For
// any other unpaid invoice no webhook arrives, so poll the status. The
// spec describes these two cases only for invoice/create; for
// payment-direct and wallet/payment it still says that no "expired"
// webhook is sent. This function does not filter by status: an
// "expired" body decodes like any other.
//
// A field that is absent or null is left at its zero value, so check that
// InvoiceID, Status, Amount and Currency came before acting on the state;
// [WebhookHandler] does. A ccy of 0 is no currency either: Currency is 0 when
// the ccy was absent, null or 0. A blank one is an error. A number that is no
// currency code, below 0 or over int32, is left as it came. In CancelList,
// where the spec does not require a ccy, a blank one is 0 too. An entry of
// CancelList that is null or has no status is left with an empty Status, though
// the spec requires one: a refund that is not known to be done.
//
// Delivery order is not guaranteed: a success webhook may arrive
// before the processing one. The docs advise relying on modifiedDate —
// the webhook with the larger modifiedDate is the current one — so do
// not let an older state overwrite a newer one.
//
// A body in which an object, at any depth, has a key twice is an error: which
// of the two values the bank meant is not known. The names of the SDK's
// fields count as the same key in any letter case, as encoding/json matches
// them; any other key only when it is the same. The error names the field,
// and never a key the SDK does not know.
//
// Always verify the signature with [VerifyWebhook] before parsing —
// otherwise anyone can send a fake payload.
func ParseWebhook(body []byte) (*InvoiceStatusResponse, error) {
	out, err := decodeWebhook(body)
	if err != nil {
		return nil, err
	}
	if out.Currency == 0 {
		var has struct {
			Currency json.RawMessage `json:"ccy"`
		}
		if json.Unmarshal(body, &has) == nil && blank(has.Currency) {
			return nil, errors.New("acquiring: decode webhook: ccy: blank")
		}
	}

	return out, nil
}

// decodeWebhook is [ParseWebhook] that takes a blank ccy for 0.
func decodeWebhook(body []byte) (*InvoiceStatusResponse, error) {
	var out InvoiceStatusResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("acquiring: decode webhook: %w", err)
	}
	if reason := repeatedKey(body); reason != "" {
		return nil, fmt.Errorf("acquiring: decode webhook: %s", reason)
	}
	return &out, nil
}
