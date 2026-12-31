package business

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// UnparsedWebhook is a signed payment event this SDK cannot read: a field is
// missing, empty or of another JSON type than the specification gives it, a
// key is repeated in its object, at any depth and also when the SDK does not
// read it, the body is not JSON or is nested deeper than encoding/json reads,
// or Type is not one of the event types the
// specification lists. The bank does not repeat such an event once it is
// answered 200, so store Body and alert someone, then send the report from
// [UnparsedWebhook.Message].
//
// [UnparsedWebhook.LogValue] and [UnparsedWebhook.Format] do not show the
// body: it carries personal data.
// https://corp-api.monobank.ua/client-specification.yaml
type UnparsedWebhook struct {
	// EventID and DeliveryID are X-Bank-Event-Id and X-Bank-Delivery-Id, for
	// auditing.
	EventID, DeliveryID string
	// Type is X-Bank-Event-Type as sent.
	Type WebhookEventType
	// Timestamp is X-Bank-Timestamp: when the bank signed this delivery.
	Timestamp time.Time
	// Body is the request's body, byte for byte. The SDK does not reuse its
	// buffer, so Body may be kept after OnUnparsed returns.
	Body []byte
	// Reason says why the event was not read: the path of the field, the
	// JSON type expected and the one that came, for example
	// "payment.reverse: expected a boolean, got null". It never contains a
	// value from the body or the event type.
	Reason string
}

// DedupKey is the same for every delivery of one event:
// "body|type|sha256", with the event type written as in
// [WebhookEvent.DedupKey] and the hash of Body in hexadecimal. It
// takes the hash, and not the payment's id and status, because the event was
// not read as a payment.
func (u UnparsedWebhook) DedupKey() string {
	sum := sha256.Sum256(u.Body)

	return "body|" + escapeKeyPart(string(u.Type)) + "|" + hex.EncodeToString(sum[:])
}

// Message is a text for the developer: the reason, and a link that opens a
// new issue in the SDK's repository with [UnparsedWebhook.Report] filled in.
// Nothing is sent: the issue is created only if someone submits that form.
func (u UnparsedWebhook) Message() string {
	what := "monobank sent a payment event this SDK could not read"
	if u.unknownType() {
		what = "monobank sent a payment event of a type this SDK does not know"
	}

	return what + ": " + u.reason() + ".\nPlease report it so we can fix it (nothing is sent automatically):\n" + u.IssueURL()
}

// Report is what [UnparsedWebhook.IssueURL] fills into the form, so it can
// also be pasted into the form by hand: the title, the SDK version, the
// platform and Go version, the kind ("unparsed", or "unknown-value" for an
// unknown event type), the place ("webhook:business"), the reason, and the
// body with every value replaced by its JSON type. Keys are kept only when
// they are JSON names of [WebhookPayment] and [StatementUltimateDebit], or
// "version" or "payment"; other keys are shown as "?". An unknown event type
// is described by its length and kind of characters. A body that is not JSON
// is reported by its length only. A long body is cut to fit the link.
func (u UnparsedWebhook) Report() string { return u.issue().Report() }

// IssueURL is a link to the SDK repository's form for undocumented API
// behaviour, with the fields of [UnparsedWebhook.Report] filled in. It is at
// most 6 KiB. Opening it sends nothing; read the report before submitting
// the form.
func (u UnparsedWebhook) IssueURL() string { return u.issue().Link() }

// LogValue implements [slog.LogValuer]: the reason, the body's size and the
// headers' values, never the body.
func (u UnparsedWebhook) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("reason", u.reason()),
		slog.Int("bodyBytes", len(u.Body)),
		slog.String("type", string(u.Type)),
		slog.String("eventId", u.EventID),
		slog.String("deliveryId", u.DeliveryID),
		slog.Time("timestamp", u.Timestamp),
	)
}

// Format prints, for every verb, the masked view that
// [UnparsedWebhook.LogValue] gives slog.
func (u UnparsedWebhook) Format(f fmt.State, verb rune) { redact.Format(f, verb, u.LogValue()) }

// unknownType is false for an empty type, which only an UnparsedWebhook
// built by hand has.
func (u UnparsedWebhook) unknownType() bool { return u.Type != "" && !u.Type.known() }

// unknownTypeReason is the reason an event of type t is not read, or "" when
// the specification lists t. The body is not looked at: what a payment of an
// unknown type means for the company is unknown, however well it reads.
func unknownTypeReason(t WebhookEventType) string {
	if t.known() {
		return ""
	}
	class, length := undoc.ValueFacts(string(t))

	return fmt.Sprintf("%s: a value the SDK does not know (class %s, length %d)", headerWebhookEventType, class, length)
}

// reason is Reason, or one worked out for an UnparsedWebhook built without
// it.
func (u UnparsedWebhook) reason() string {
	if u.Reason != "" {
		return u.Reason
	}
	if u.unknownType() {
		return unknownTypeReason(u.Type)
	}
	if _, reason := readWebhookPayment(u.Body); reason != "" {
		return reason
	}

	return "no reason given"
}

// maxWebhookReason bounds the reason in a report, so that one set by hand
// leaves room for the shape.
const maxWebhookReason = 200

// issue fills the form's fields, cutting the body's shape until the link
// fits.
func (u UnparsedWebhook) issue() *undoc.IssueFields {
	kind := undoc.Unparsed
	if u.unknownType() {
		kind = undoc.UnknownValue
	}
	f := &undoc.IssueFields{
		Title:     undoc.IssueTitlePrefix + kind.String() + " " + undoc.WebhookBusiness.String(),
		SDK:       undoc.SDKField(),
		Platform:  undoc.PlatformField(),
		Kind:      kind.String(),
		Where:     undoc.WebhookBusiness.String(),
		Reason:    undoc.CutString(u.reason(), maxWebhookReason),
		ShapeNote: `every value replaced by its JSON type; keys the SDK knows are kept; other keys are shown as "?"`,
	}
	if path, _, found := strings.Cut(f.Reason, ": "); found && isWebhookPath(path) {
		f.Title += " (" + path + ")"
	}
	shape, isJSON, cut := undoc.LegacyShape(u.Body, webhookKeys(), nil, undoc.MaxIssueURL)
	if !isJSON {
		f.Shape = fmt.Sprintf("The body is not JSON the SDK can decode: %d bytes.", len(u.Body))

		return f
	}
	f.FitShape(shape, cut)

	return f
}

// isWebhookPath reports whether path is one a reason of the SDK's starts
// with, and not text from a Reason set by hand.
func isWebhookPath(path string) bool {
	if path == headerWebhookEventType {
		return true
	}
	for _, f := range webhookFields {
		if path == strings.Join(f.path, ".") {
			return true
		}
	}

	return false
}

// webhookKeys are the keys a report shows: any other key may be data.
var webhookKeys = sync.OnceValue(func() undoc.Names { return webhookModels().Names(reflect.TypeFor[webhookBody]()) })
