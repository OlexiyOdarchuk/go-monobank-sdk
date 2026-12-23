package monobanktest

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// BusinessWebhookSigner builds requests the way the corp-api payment
// webhook does, so a test can drive a receiver of those webhooks without
// the bank: the Bearer token, the X-Bank-* headers and the X-Bank-Signature
// over the raw body. The rules are in the bank's documentation:
// https://corp-api.monobank.ua/docs/#tag/webhooks
//
// The signature is HMAC-SHA256, in lower-case hex, with the signing secret
// as the key (its UTF-8 bytes), over
//
//	timestamp "." event-id "." delivery-id "." event-type "." body
//
// where timestamp is X-Bank-Timestamp in Unix seconds, and body is the
// request's bytes as they are sent. Sign and send the same bytes: a body
// marshalled again can differ.
//
// The signer has its own implementation of the rule and does not use the
// package business, so a test with it checks the SDK's receiver against a
// second reading of the documentation.
//
//	signer := monobanktest.NewBusinessWebhookSigner(t, "signing-secret", "access-token")
//	req := signer.Request(t, "/webhook", "payment.incoming", body)
//	handler.ServeHTTP(rec, req)
//
// The signer holds both secrets; [BusinessWebhookSigner.LogValue] and
// [BusinessWebhookSigner.Format] hide them from slog and fmt.
type BusinessWebhookSigner struct {
	signingSecret string
	accessToken   string
	// newID makes the event and the delivery id of a request. The tests of
	// this package replace it to pin the documentation's example, whose
	// ids are not UUIDs.
	newID func() (string, error)
}

// NewBusinessWebhookSigner returns a signer for the given signing secret (the
// one the company registers with Client.SaveWebhook in the package business)
// and access token (the one the bank sends as "Authorization: Bearer"). It
// fails the test (t.Fatalf) when either is empty: a request signed with an
// empty secret proves nothing.
func NewBusinessWebhookSigner(t testing.TB, signingSecret, accessToken string) *BusinessWebhookSigner {
	t.Helper()

	return newBusinessWebhookSigner(t, signingSecret, accessToken, newUUID)
}

func newBusinessWebhookSigner(
	t testing.TB, signingSecret, accessToken string, newID func() (string, error),
) *BusinessWebhookSigner {
	t.Helper()
	if signingSecret == "" {
		t.Fatalf("monobanktest: the signing secret of a business webhook is empty")
	}
	if accessToken == "" {
		t.Fatalf("monobanktest: the access token of a business webhook is empty")
	}

	return &BusinessWebhookSigner{signingSecret: signingSecret, accessToken: accessToken, newID: newID}
}

// Request is [BusinessWebhookSigner.RequestAt] at the current time.
func (s *BusinessWebhookSigner) Request(t testing.TB, target, eventType string, body []byte) *http.Request {
	t.Helper()

	return s.RequestAt(t, time.Now(), target, eventType, body)
}

// RequestAt builds a POST request to target with body, as the bank sends it
// at the time at (X-Bank-Timestamp is at in whole Unix seconds). eventType
// is X-Bank-Event-Type, such as "payment.incoming" or "payment.outgoing"; a
// value the bank does not send is signed as it is, to test a receiver's
// answer to it. The event id and the delivery id are new random UUIDs on
// every call; the bank may also send a retry under new ids, so a test of a
// retry builds two requests with the same body.
//
// The request can be read again through its GetBody. It fails the test
// (t.Fatalf) when target is not a URL or the random source fails.
func (s *BusinessWebhookSigner) RequestAt(
	t testing.TB, at time.Time, target, eventType string, body []byte,
) *http.Request {
	t.Helper()
	eventID, err := s.newID()
	if err != nil {
		t.Fatalf("monobanktest: generate the event id of a business webhook: %v", err)
	}
	deliveryID, err := s.newID()
	if err != nil {
		t.Fatalf("monobanktest: generate the delivery id of a business webhook: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("monobanktest: build request: %v", err)
	}
	timestamp := strconv.FormatInt(at.Unix(), 10)
	req.Header.Set("Authorization", "Bearer "+s.accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Bank-Event-Id", eventID)
	req.Header.Set("X-Bank-Delivery-Id", deliveryID)
	req.Header.Set("X-Bank-Event-Type", eventType)
	req.Header.Set("X-Bank-Timestamp", timestamp)
	req.Header.Set("X-Bank-Signature-Version", "1")
	req.Header.Set("X-Bank-Signature",
		businessWebhookSignature(s.signingSecret, timestamp, eventID, deliveryID, eventType, body))

	return req
}

// LogValue implements [slog.LogValuer]: the signing secret and the access
// token are shown as "***". It has a value receiver, as does Format, so a
// copy of the signer is masked too.
func (s BusinessWebhookSigner) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("signingSecret", redact.Secret(s.signingSecret)),
		slog.String("accessToken", redact.Secret(s.accessToken)),
	)
}

// Format prints, for every verb, the masked view that
// [BusinessWebhookSigner.LogValue] gives slog.
func (s BusinessWebhookSigner) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

// businessWebhookSignature is the X-Bank-Signature of the documentation's
// version 1: lower-case hex of HMAC-SHA256 over the signed parts joined by
// dots and the raw body.
func businessWebhookSignature(secret, timestamp, eventID, deliveryID, eventType string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	// A hash's Write never fails.
	_, _ = fmt.Fprintf(mac, "%s.%s.%s.%s.", timestamp, eventID, deliveryID, eventType)
	_, _ = mac.Write(body)

	return hex.EncodeToString(mac.Sum(nil))
}

// newUUID is a random UUID (version 4) in its 36-character form, as the
// documentation describes the ids of a delivery.
func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40 // version 4
	b[8] = b[8]&0x3f | 0x80 // variant of RFC 4122

	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
