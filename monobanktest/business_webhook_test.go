package monobanktest

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The vector the corp-api documentation gives for the webhook signature
// (tag "webhooks", "Перевірка підпису"), with its ids, which are not UUIDs.
const (
	specSecret    = "some-hmac-secret"
	specTimestamp = 1753700000
	specEventID   = "some-event-id"
	specDelivery  = "some-delivery-id"
	specEventType = "payment.incoming"
	specBody      = `{"version":1,"payment":{"id":"payment_123"}}`
	specSignature = "10e827e4181ec0dfcc0116d66e7bd00551c8547196b65b78b697f0b15de1aa64"
)

var (
	uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	hexShape  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// fixedIDs gives the event id, then the delivery id, of every request.
func fixedIDs(event, delivery string) func() (string, error) {
	next := []string{event, delivery}
	i := 0

	return func() (string, error) {
		id := next[i%2]
		i++

		return id, nil
	}
}

// wantSignature is the signature the spec's rule gives for a request, read
// from its headers and the body the caller passed: a second, independent
// spelling of the rule, so a slip in one of them shows.
func wantSignature(secret string, req *http.Request, body []byte) string {
	signed := strings.Join([]string{
		req.Header.Get("X-Bank-Timestamp"),
		req.Header.Get("X-Bank-Event-Id"),
		req.Header.Get("X-Bank-Delivery-Id"),
		req.Header.Get("X-Bank-Event-Type"),
	}, ".") + "."
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signed))
	mac.Write(body)

	return hex.EncodeToString(mac.Sum(nil))
}

func TestBusinessWebhookSigner_SpecVector(t *testing.T) {
	s := newBusinessWebhookSigner(t, specSecret, "token", fixedIDs(specEventID, specDelivery))
	req := s.RequestAt(t, time.Unix(specTimestamp, 0), "/webhook", specEventType, []byte(specBody))

	assert.Equal(t, specSignature, req.Header.Get("X-Bank-Signature"))
	assert.Equal(t, "1753700000", req.Header.Get("X-Bank-Timestamp"))
	assert.Equal(t, specEventID, req.Header.Get("X-Bank-Event-Id"))
	assert.Equal(t, specDelivery, req.Header.Get("X-Bank-Delivery-Id"))
	assert.Equal(t, specEventType, req.Header.Get("X-Bank-Event-Type"))
}

// Each of the signed parts is in the signature: a change to any one of them
// gives another one.
func TestBusinessWebhookSigner_EveryPartIsSigned(t *testing.T) {
	sign := func(secret string, at int64, event, delivery, eventType, body string) string {
		s := newBusinessWebhookSigner(t, secret, "token", fixedIDs(event, delivery))

		return s.RequestAt(t, time.Unix(at, 0), "/", eventType, []byte(body)).Header.Get("X-Bank-Signature")
	}
	base := sign(specSecret, specTimestamp, specEventID, specDelivery, specEventType, specBody)
	require.Equal(t, specSignature, base)

	for name, got := range map[string]string{
		"secret":     sign("other-secret", specTimestamp, specEventID, specDelivery, specEventType, specBody),
		"timestamp":  sign(specSecret, specTimestamp+1, specEventID, specDelivery, specEventType, specBody),
		"event id":   sign(specSecret, specTimestamp, "other-event", specDelivery, specEventType, specBody),
		"delivery":   sign(specSecret, specTimestamp, specEventID, "other-delivery", specEventType, specBody),
		"event type": sign(specSecret, specTimestamp, specEventID, specDelivery, "payment.outgoing", specBody),
		"body":       sign(specSecret, specTimestamp, specEventID, specDelivery, specEventType, specBody+" "),
	} {
		assert.NotEqual(t, base, got, name)
		assert.Regexp(t, hexShape, got, name)
	}
}

func TestBusinessWebhookSigner_RequestAt(t *testing.T) {
	// A body with a dot, a newline and Ukrainian letters: the signature is
	// over its exact bytes.
	body := []byte("{\"version\":1,\n\"payment\":{\"description\":\"Оплата. Рахунок №1\"}}")
	secret := "секрет підпису"
	s := NewBusinessWebhookSigner(t, secret, "access-token")
	at := time.Date(2026, 12, 23, 12, 0, 0, 999_000_000, time.UTC)

	req := s.RequestAt(t, at, "/payments/webhook?x=1", "payment.outgoing", body)

	assert.Equal(t, http.MethodPost, req.Method)
	assert.Equal(t, "/payments/webhook", req.URL.Path)
	assert.Equal(t, "x=1", req.URL.RawQuery)
	assert.Equal(t, "Bearer access-token", req.Header.Get("Authorization"))
	assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
	assert.Equal(t, "payment.outgoing", req.Header.Get("X-Bank-Event-Type"))
	assert.Equal(t, "1", req.Header.Get("X-Bank-Signature-Version"))
	// Whole seconds: the fraction is cut, not rounded.
	assert.Equal(t, strconv.FormatInt(at.Unix(), 10), req.Header.Get("X-Bank-Timestamp"))
	assert.Equal(t, "1798027200", req.Header.Get("X-Bank-Timestamp"))
	assert.Regexp(t, uuidShape, req.Header.Get("X-Bank-Event-Id"))
	assert.Regexp(t, uuidShape, req.Header.Get("X-Bank-Delivery-Id"))
	assert.Regexp(t, hexShape, req.Header.Get("X-Bank-Signature"))
	assert.Equal(t, wantSignature(secret, req, body), req.Header.Get("X-Bank-Signature"))

	// The spec's eight headers, and no others.
	assert.Len(t, req.Header, 8)
}

func TestBusinessWebhookSigner_Request_UsesTheCurrentTime(t *testing.T) {
	s := NewBusinessWebhookSigner(t, "secret", "token")

	before := time.Now().Unix()
	req := s.Request(t, "/webhook", "payment.incoming", []byte(`{}`))
	after := time.Now().Unix()

	ts, err := strconv.ParseInt(req.Header.Get("X-Bank-Timestamp"), 10, 64)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, ts, before)
	assert.LessOrEqual(t, ts, after)
	assert.Equal(t, wantSignature("secret", req, []byte(`{}`)), req.Header.Get("X-Bank-Signature"))
}

func TestBusinessWebhookSigner_FreshIDsPerRequest(t *testing.T) {
	s := NewBusinessWebhookSigner(t, "secret", "token")

	seen := map[string]bool{}
	for range 50 {
		req := s.Request(t, "/webhook", "payment.incoming", []byte(`{}`))
		event, delivery := req.Header.Get("X-Bank-Event-Id"), req.Header.Get("X-Bank-Delivery-Id")
		assert.Regexp(t, uuidShape, event)
		assert.Regexp(t, uuidShape, delivery)
		assert.NotEqual(t, event, delivery)
		assert.False(t, seen[event], "event id repeated")
		assert.False(t, seen[delivery], "delivery id repeated")
		seen[event], seen[delivery] = true, true
	}
	assert.Len(t, seen, 100)
}

func TestBusinessWebhookSigner_BodyCanBeReadAgain(t *testing.T) {
	body := []byte(specBody)
	req := NewBusinessWebhookSigner(t, "secret", "token").Request(t, "/webhook", "payment.incoming", body)

	assert.Equal(t, int64(len(body)), req.ContentLength)
	first, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, body, first)

	// A handler under test that reads the body twice, or a client that
	// follows a redirect, gets it back through GetBody.
	require.NotNil(t, req.GetBody)
	again, err := req.GetBody()
	require.NoError(t, err)
	second, err := io.ReadAll(again)
	require.NoError(t, err)
	assert.Equal(t, body, second)
}

func TestBusinessWebhookSigner_EmptyBody(t *testing.T) {
	for name, body := range map[string][]byte{"nil": nil, "empty": {}} {
		req := NewBusinessWebhookSigner(t, "secret", "token").Request(t, "/webhook", "payment.incoming", body)
		got, err := io.ReadAll(req.Body)
		require.NoError(t, err, name)
		assert.Empty(t, got, name)
		assert.Equal(t, wantSignature("secret", req, nil), req.Header.Get("X-Bank-Signature"), name)
	}
}

// signerT is a testing.TB that records Helper and Fatalf, and stops the
// goroutine at Fatalf as the real one does.
type signerT struct {
	testing.TB
	helpers int
	fatal   string
}

func (s *signerT) Helper() { s.helpers++ }

func (s *signerT) Fatalf(format string, args ...any) {
	s.fatal = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// run calls fn with a fake TB, in a goroutine of its own because Fatalf ends it.
func run(t *testing.T, fn func(tb testing.TB)) *signerT {
	t.Helper()
	rec := &signerT{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(rec)
	}()
	<-done

	return rec
}

// Each exported function marks itself as a helper, so a failure is reported
// at the caller's line. Request and the constructor call another function that
// marks itself too, so each makes two calls, and one only if it forgets its own.
func TestBusinessWebhookSigner_MarksItselfAsAHelper(t *testing.T) {
	var s *BusinessWebhookSigner
	rec := run(t, func(tb testing.TB) { s = NewBusinessWebhookSigner(tb, "secret", "token") })
	require.Empty(t, rec.fatal)
	assert.GreaterOrEqual(t, rec.helpers, 2, "NewBusinessWebhookSigner")

	rec = run(t, func(tb testing.TB) { s.Request(tb, "/webhook", "payment.incoming", nil) })
	require.Empty(t, rec.fatal)
	assert.GreaterOrEqual(t, rec.helpers, 2, "Request")

	rec = run(t, func(tb testing.TB) { s.RequestAt(tb, time.Unix(1, 0), "/webhook", "payment.incoming", nil) })
	require.Empty(t, rec.fatal)
	assert.GreaterOrEqual(t, rec.helpers, 1, "RequestAt")
}

func TestBusinessWebhookSigner_RefusesEmptySecretsAndBadTargets(t *testing.T) {
	for name, tc := range map[string]struct {
		secret, token, want string
	}{
		"empty secret": {"", "token", "signing secret"},
		"empty token":  {"secret", "", "access token"},
		"both empty":   {"", "", "signing secret"},
	} {
		var s *BusinessWebhookSigner
		rec := run(t, func(tb testing.TB) { s = NewBusinessWebhookSigner(tb, tc.secret, tc.token) })
		assert.Nil(t, s, name)
		assert.Contains(t, rec.fatal, "monobanktest:", name)
		assert.Contains(t, rec.fatal, tc.want, name)
	}

	// A target that is not a URL fails the test, as in the acquiring signer.
	s := NewBusinessWebhookSigner(t, "secret", "token")
	rec := run(t, func(tb testing.TB) { s.Request(tb, "://bad", "payment.incoming", nil) })
	assert.Contains(t, rec.fatal, "monobanktest:")
}

// A failed random source fails the test, and builds no request.
func TestBusinessWebhookSigner_RandomSourceFails(t *testing.T) {
	s := newBusinessWebhookSigner(t, "secret", "token", func() (string, error) { return "", io.ErrUnexpectedEOF })

	var req *http.Request
	rec := run(t, func(tb testing.TB) { req = s.RequestAt(tb, time.Unix(1, 0), "/webhook", "payment.incoming", nil) })
	assert.Nil(t, req)
	assert.Contains(t, rec.fatal, "monobanktest:")
}

// The secret and the token must not appear in anything printed from the
// signer, a copy of it included.
func TestBusinessWebhookSigner_PrintsNoSecrets(t *testing.T) {
	const secret, token = "PRIVATE-signing-secret", "PRIVATE-access-token"
	s := NewBusinessWebhookSigner(t, secret, token)

	var out []string
	for _, v := range []any{s, *s} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%q", "%x"} {
			out = append(out, fmt.Sprintf(verb, v))
		}
		out = append(out, fmt.Sprint(v), fmt.Sprintln(v))

		var text, js bytes.Buffer
		slog.New(slog.NewTextHandler(&text, nil)).Info("signer", "s", v)
		slog.New(slog.NewJSONHandler(&js, nil)).Info("signer", "s", v)
		out = append(out, text.String(), js.String())
	}
	for _, o := range out {
		assert.NotContains(t, o, "PRIVATE", o)
		assert.NotContains(t, o, hex.EncodeToString([]byte(secret)), o)
	}
	// A masked value is still there to tell that the setting is not empty.
	assert.Contains(t, fmt.Sprintf("%+v", s), "***")
}

// The helper has its own implementation of the signature rule, so that it
// can check the SDK's receiver independently: it must not import the
// package that holds it.
func TestBusinessWebhookSigner_DoesNotImportBusiness(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "business_webhook.go", nil, parser.ImportsOnly)
	require.NoError(t, err)
	require.NotEmpty(t, f.Imports)
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		require.NoError(t, err)
		assert.NotContains(t, path, "go-monobank-sdk/v2/business", "the helper must stay independent of the receiver")
	}
}
