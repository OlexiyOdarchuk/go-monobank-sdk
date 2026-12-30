package acquiring

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// ErrWebhookUnparsed is wrapped by the error
// [WebhookHandlerOptions.OnError] receives for a signed event the handler
// cannot read when [WebhookHandlerOptions.OnUnparsed] is not set. The
// error's text is [UnparsedWebhook.Message].
var ErrWebhookUnparsed = errors.New("monobank sent an acquiring event this SDK could not read")

// UnparsedWebhook is a signed event that [WebhookHandler] cannot give to
// OnEvent: [ParseWebhook] refuses it, or it has no invoiceId, status, amount
// or ccy, which the spec lists as always present. The handler gives it to
// [WebhookHandlerOptions.OnUnparsed]. Store Body and alert someone, then
// send the report from [UnparsedWebhook.Message].
//
// [UnparsedWebhook.LogValue] and [UnparsedWebhook.Format] show only the
// reason and the body's size: the body carries payment data.
type UnparsedWebhook struct {
	// Body is the request's body, byte for byte; X-Sign verified it. The
	// handler reads each request into a buffer of its own, so Body may be
	// kept after OnUnparsed returns.
	Body []byte
	// Reason says why the event was not read: the path of the field and what
	// is wrong with it, for example "invoiceId: missing" or "amount:
	// expected an integer, got a string". It never contains a value from the
	// body.
	Reason string
}

// Message is a text for the developer: the reason, and a link that opens a
// new issue in the SDK's repository with [UnparsedWebhook.Report] filled
// in. Nothing is sent: the issue is created only if someone submits that
// form.
func (u UnparsedWebhook) Message() string { return u.err().Error() }

func (u UnparsedWebhook) err() error {
	return fmt.Errorf("%w: %s.\nPlease report it so we can fix it (nothing is sent automatically):\n%s",
		ErrWebhookUnparsed, u.reason(), u.IssueURL())
}

// Report is what [UnparsedWebhook.IssueURL] fills into the form, so it can
// also be pasted into the form by hand: the title, the SDK version, the
// platform and Go version, the kind ("unparsed"), the place
// ("webhook:acquiring"), the reason, and the body with every value replaced
// by its JSON type. Keys are kept only when they are JSON names of
// [InvoiceStatusResponse] and the types under it; other keys are shown as
// "?". A body that is not JSON is reported by its length only. A long body
// is cut to fit the link.
func (u UnparsedWebhook) Report() string { return u.issue().Report() }

// IssueURL is a link to the SDK repository's form for undocumented API
// behaviour, with the fields of [UnparsedWebhook.Report] filled in. It is
// at most 6 KiB. Opening it sends nothing; read the report before submitting
// the form.
func (u UnparsedWebhook) IssueURL() string { return u.issue().Link() }

// LogValue implements [slog.LogValuer]: the reason and the body's size,
// never the body.
func (u UnparsedWebhook) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("reason", u.reason()),
		slog.Int("bodyBytes", len(u.Body)),
	)
}

// Format prints, for every verb, the masked view that
// [UnparsedWebhook.LogValue] gives slog.
func (u UnparsedWebhook) Format(f fmt.State, verb rune) { redact.Format(f, verb, u.LogValue()) }

// reason is Reason, or one worked out from Body for an UnparsedWebhook
// built without it.
func (u UnparsedWebhook) reason() string {
	if u.Reason != "" {
		return u.Reason
	}
	if _, reason := readWebhookEvent(u.Body); reason != "" {
		return reason
	}

	return "no reason given"
}

// maxUnparsedReason bounds the reason in a report, so that one set by hand
// leaves room for the shape.
const maxUnparsedReason = 200

// issue fills the form's fields, cutting the body's shape until the link
// fits.
func (u UnparsedWebhook) issue() *undoc.IssueFields {
	f := &undoc.IssueFields{
		Title:     undoc.IssueTitlePrefix + undoc.Unparsed.String() + " " + undoc.WebhookAcquiring.String(),
		SDK:       undoc.SDKField(),
		Platform:  undoc.PlatformField(),
		Kind:      undoc.Unparsed.String(),
		Where:     undoc.WebhookAcquiring.String(),
		Reason:    undoc.CutString(u.reason(), maxUnparsedReason),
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

// webhookModels describes the event's types to internal/undoc: those with a
// decoder of their own read the keys of their own tags, and money.Money
// reads one integer.
var webhookModels = sync.OnceValue(func() *undoc.Registry {
	r := undoc.NewRegistry()
	for _, t := range []reflect.Type{reflect.TypeFor[InvoiceStatusResponse](), reflect.TypeFor[CancelOp]()} {
		r.Keys(t, t)
	}
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)

	return r
})

// webhookKeys are the keys a report shows: any other key may be data.
var webhookKeys = sync.OnceValue(func() undoc.Names {
	return webhookModels().Names(reflect.TypeFor[InvoiceStatusResponse]())
})

// isWebhookPath reports whether path is made of keys a report shows, and is
// not text from a Reason set by hand.
func isWebhookPath(path string) bool {
	for _, key := range strings.Split(path, ".") {
		if !webhookKeys().Has(key) {
			return false
		}
	}

	return true
}

// readWebhookEvent reads a verified body for OnEvent. reason is "" when it
// can be given to OnEvent; otherwise it says what is wrong, without a value
// from the body, and inv is nil.
func readWebhookEvent(body []byte) (inv *InvoiceStatusResponse, reason string) {
	inv, err := ParseWebhook(body)
	if err != nil {
		if !json.Valid(body) {
			return nil, "the body is not JSON"
		}
		if m, ok := webhookModels().Mismatch(body, reflect.TypeFor[InvoiceStatusResponse]()); ok {
			return nil, m.Text()
		}

		return nil, "the body could not be decoded"
	}
	// ParseWebhook leaves a field that is absent or null at its zero value.
	// The same decoder is asked again, so that both agree on what a key is.
	var has struct {
		InvoiceID *string         `json:"invoiceId"`
		Status    *string         `json:"status"`
		Amount    json.RawMessage `json:"amount"`
		Currency  json.RawMessage `json:"ccy"`
	}
	if err := json.Unmarshal(body, &has); err != nil {
		return nil, "the body could not be decoded"
	}
	blank := func(s *string) bool { return s == nil || strings.TrimSpace(*s) == "" }
	absent := func(v json.RawMessage) bool { return len(v) == 0 || bytes.Equal(v, []byte("null")) }
	switch {
	case blank(has.InvoiceID):
		return nil, "invoiceId: missing"
	case blank(has.Status):
		return nil, "status: missing"
	case absent(has.Amount):
		return nil, "amount: missing"
	case absent(has.Currency):
		return nil, "ccy: missing"
	}

	return inv, ""
}

// unparsedKey is the deduper's key of an event that could not be read.
func unparsedKey(body []byte) string {
	sum := sha256.Sum256(body)

	return "sha256:" + hex.EncodeToString(sum[:])
}
