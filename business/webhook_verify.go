package business

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Reasons for refusing a payment webhook. The error text says which header
// or check it was and never includes a value from the request.
// https://corp-api.monobank.ua/docs/#tag/webhooks
var (
	// ErrWebhookToken indicates that the bearer token is missing,
	// malformed or not one of the tokens in force.
	ErrWebhookToken = errors.New("business: webhook bearer token refused")
	// ErrWebhookHeader indicates that an X-Bank-* header is missing,
	// repeated or malformed. The error text names the header.
	ErrWebhookHeader = errors.New("business: webhook header refused")
	// ErrWebhookStale indicates that X-Bank-Timestamp is more than 300 s
	// away from this server's clock. The error text has the difference in
	// seconds: when every delivery fails this way, check the clock. The
	// signature was valid, so the answer is 503 and the bank delivers the
	// event again.
	ErrWebhookStale = errors.New("business: webhook timestamp is outside the allowed window")
	// ErrWebhookBadSignature indicates that X-Bank-Signature does not match
	// the request.
	ErrWebhookBadSignature = errors.New("business: webhook signature is invalid")
	// ErrWebhookVersion indicates an X-Bank-Signature-Version this SDK does
	// not know. It is apart from [ErrWebhookHeader] because it is not final:
	// the answer is 503, and a delivery repeated after an upgrade of the SDK
	// can be accepted.
	ErrWebhookVersion = errors.New("business: webhook signature version is not supported")
)

// webhookMaxSkew is the window the specification recommends, in seconds.
const webhookMaxSkew = 300

// webhookSignatureVersion is the only signature algorithm published so far.
const webhookSignatureVersion = "1"

const (
	headerWebhookSignatureVersion = "X-Bank-Signature-Version"
	headerWebhookEventID          = "X-Bank-Event-Id"
	headerWebhookDeliveryID       = "X-Bank-Delivery-Id"
	headerWebhookEventType        = "X-Bank-Event-Type"
	headerWebhookTimestamp        = "X-Bank-Timestamp"
	headerWebhookSignature        = "X-Bank-Signature"
)

// webhookRejection is a refused delivery: the exported error it matches and
// the HTTP status to answer with. The bank repeats a delivery answered with
// 503 and never one answered with 401.
type webhookRejection struct {
	status int
	kind   error
	detail string // fixed text, a header name or a difference in seconds
}

func (e *webhookRejection) Error() string {
	if e.detail == "" {
		return e.kind.Error()
	}
	return e.kind.Error() + ": " + e.detail
}

func (e *webhookRejection) Unwrap() error { return e.kind }

func webhookUnauthorized(kind error, detail string) error {
	return &webhookRejection{status: http.StatusUnauthorized, kind: kind, detail: detail}
}

func webhookUnavailable(kind error, detail string) error {
	return &webhookRejection{status: http.StatusServiceUnavailable, kind: kind, detail: detail}
}

// webhookHeaders are the X-Bank-* headers of a delivery, checked for form
// only: nothing here is to be trusted before the signature matches. The
// strings are kept as received, because that is what the bank signed.
type webhookHeaders struct {
	timestamp, eventID, deliveryID, eventType, signature string
	sentAt                                               time.Time // timestamp, parsed
}

// singleHeader returns the only value of a header, or what is wrong with it.
// A repeated header is refused, because nothing says which value is meant.
func singleHeader(h http.Header, name string) (value, problem string) {
	values := h.Values(name)
	switch {
	case len(values) == 0:
		return "", name + ": missing"
	case len(values) > 1:
		return "", name + ": repeated"
	}
	return values[0], ""
}

// webhookBearer returns the token of the Authorization header.
func webhookBearer(h http.Header) (string, error) {
	value, problem := singleHeader(h, "Authorization")
	if problem != "" {
		return "", webhookUnauthorized(ErrWebhookToken, problem)
	}
	scheme, rest, _ := strings.Cut(value, " ")
	bearer := strings.TrimLeft(rest, " ")
	if !strings.EqualFold(scheme, "Bearer") || bearer == "" {
		return "", webhookUnauthorized(ErrWebhookToken, "Authorization: malformed")
	}
	return bearer, nil
}

// checkWebhookToken looks for the token among those in force. The digests
// have equal length, so the comparison does not depend on the length of a
// token, and every token is compared, so the time does not tell which one
// matched. An empty entry never matches.
func checkWebhookToken(bearer string, inForce []string) error {
	got := sha256.Sum256([]byte(bearer))
	match := 0
	for _, t := range inForce {
		want := sha256.Sum256([]byte(t))
		equal := subtle.ConstantTimeCompare(got[:], want[:])
		if t != "" {
			match |= equal
		}
	}
	if match != 1 {
		return webhookUnauthorized(ErrWebhookToken, "Authorization: unknown token")
	}
	return nil
}

// webhookContentTypeProblem says what is unusual about Content-Type, or
// returns "" for application/json with any parameters. It is a text to log
// and not an error, because the header is no reason to refuse a delivery:
// the signature and the body decide.
func webhookContentTypeProblem(h http.Header) string {
	value, problem := singleHeader(h, "Content-Type")
	if problem != "" {
		return problem
	}
	mediaType, _, _ := strings.Cut(value, ";")
	if !strings.EqualFold(strings.TrimSpace(mediaType), "application/json") {
		return "Content-Type: not application/json"
	}
	return ""
}

// parseWebhookHeaders checks the form of the X-Bank-* headers. The version
// comes first, because another version may change the form of the others.
func parseWebhookHeaders(h http.Header) (webhookHeaders, error) {
	var out webhookHeaders
	version, problem := singleHeader(h, headerWebhookSignatureVersion)
	switch {
	case problem != "":
		return webhookHeaders{}, webhookUnauthorized(ErrWebhookHeader, problem)
	case !consistsOf(version, isVersionChar):
		return webhookHeaders{}, webhookUnauthorized(ErrWebhookHeader, headerWebhookSignatureVersion+": malformed")
	case version != webhookSignatureVersion:
		return webhookHeaders{}, webhookUnavailable(ErrWebhookVersion, headerWebhookSignatureVersion)
	}
	for _, f := range []struct {
		name  string
		to    *string
		valid func(string) bool
	}{
		{headerWebhookEventID, &out.eventID, isWebhookUUID},
		{headerWebhookDeliveryID, &out.deliveryID, isWebhookUUID},
		{headerWebhookEventType, &out.eventType, isWebhookEventType},
		{headerWebhookTimestamp, &out.timestamp, func(s string) bool { return consistsOf(s, isDigit) }},
		{headerWebhookSignature, &out.signature, isWebhookSignature},
	} {
		value, problem := singleHeader(h, f.name)
		if problem == "" && !f.valid(value) {
			problem = f.name + ": malformed"
		}
		if problem != "" {
			return webhookHeaders{}, webhookUnauthorized(ErrWebhookHeader, problem)
		}
		*f.to = value
	}
	seconds, err := strconv.ParseInt(out.timestamp, 10, 64)
	if err != nil {
		// Only digits, so the number is too large. err quotes it.
		return webhookHeaders{}, webhookUnauthorized(ErrWebhookHeader, headerWebhookTimestamp+": out of range")
	}
	out.sentAt = time.Unix(seconds, 0)
	return out, nil
}

// checkWebhookTime compares whole seconds, the precision of the header. Run
// it after checkWebhookSignature: its 503 asks the bank to repeat the
// delivery, which only makes sense for a genuine one.
func checkWebhookTime(sentAt, now time.Time) error {
	behind := now.Unix() - sentAt.Unix()
	switch {
	case behind > webhookMaxSkew:
		return webhookUnavailable(ErrWebhookStale, fmt.Sprintf("%d s behind this server's clock", behind))
	case behind < -webhookMaxSkew:
		return webhookUnavailable(ErrWebhookStale, fmt.Sprintf("%d s ahead of this server's clock", -behind))
	}
	return nil
}

// webhookMAC returns the lowercase hex HMAC-SHA256 of
// "timestamp.event-id.delivery-id.event-type." followed by the raw body.
func webhookMAC(secret string, h webhookHeaders, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	// Write on a hash never returns an error.
	for _, part := range []string{h.timestamp, h.eventID, h.deliveryID, h.eventType} {
		mac.Write([]byte(part))
		mac.Write([]byte{'.'})
	}
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// checkWebhookSignature accepts a signature made with any of the secrets:
// while a secret is being replaced, deliveries signed with either arrive.
// An empty secret never matches.
func checkWebhookSignature(secrets []string, h webhookHeaders, body []byte) error {
	match := false
	for _, secret := range secrets {
		equal := hmac.Equal([]byte(webhookMAC(secret, h, body)), []byte(h.signature))
		match = match || (equal && secret != "")
	}
	if !match {
		return webhookUnauthorized(ErrWebhookBadSignature, "")
	}
	return nil
}

// consistsOf reports whether s is not empty and every byte of it is allowed.
func consistsOf(s string, allowed func(byte) bool) bool {
	for i := range len(s) {
		if !allowed(s[i]) {
			return false
		}
	}
	return s != ""
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

func isLowerHex(c byte) bool { return isDigit(c) || 'a' <= c && c <= 'f' }

func isHex(c byte) bool { return isLowerHex(c) || 'A' <= c && c <= 'F' }

func isWordChar(c byte) bool {
	return isDigit(c) || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c == '_' || c == '-'
}

// isVersionChar is wider than the published "1": the form of a future version
// is unknown, and taking it for a malformed one would lose the delivery.
func isVersionChar(c byte) bool { return isWordChar(c) || c == '.' }

// isWebhookUUID accepts the 36-character form, in either case.
func isWebhookUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		switch i {
		case 8, 13, 18, 23:
			if s[i] != '-' {
				return false
			}
		default:
			if !isHex(s[i]) {
				return false
			}
		}
	}
	return true
}

// isWebhookEventType accepts payment events the specification does not list
// yet. The name has no second dot, because in the signed string a dot ends
// the type.
func isWebhookEventType(s string) bool {
	name, ok := strings.CutPrefix(s, "payment.")
	return ok && consistsOf(name, isWordChar)
}

func isWebhookSignature(s string) bool {
	return len(s) == 2*sha256.Size && consistsOf(s, isLowerHex)
}
