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
)

// ErrWebhookUnparsed is wrapped by the error
// [WebhookHandlerOptions.OnError] receives for a signed event the handler
// cannot read when [WebhookHandlerOptions.OnUnparsed] is not set. The
// error's text is [UnparsedWebhook.Message].
var ErrWebhookUnparsed = errors.New("monobank sent an acquiring event this SDK could not read")

// UnparsedWebhook is a signed event that [WebhookHandler] cannot give to
// OnEvent: [ParseWebhook] refuses it, or it has no invoiceId, status, amount
// or ccy, which the spec lists as always present; a blank ccy or 0 is none. So
// is an event with a number that is no currency code, also in cancelList, and
// one with an entry of cancelList that is null or has no status, which the spec
// requires too.
// The handler gives it to [WebhookHandlerOptions.OnUnparsed]. Store Body and
// alert someone, then send the report from [UnparsedWebhook.Message].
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

// webhookKeys are the keys a report shows: any other key may be data.
var webhookKeys = sync.OnceValue(func() undoc.Names {
	return undocumented().Models.Names(reflect.TypeFor[InvoiceStatusResponse]())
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

// repeatedKey says which key of body its object has twice, or "" when none
// does and for a body that is not JSON.
func repeatedKey(body []byte) string {
	path, _ := undocumented().Models.RepeatedKey(body, reflect.TypeFor[InvoiceStatusResponse](), undoc.FoldedKeys)
	if path == "" {
		return ""
	}

	return path + ": repeated"
}

// notACurrency is the reason for a number that is no currency code, in the
// words of [undoc.Mismatch] for one that does not fit the type.
const notACurrency = ": expected an integer, got an integer out of range"

// readWebhookEvent reads a verified body for OnEvent. reason is "" when it
// can be given to OnEvent; otherwise it says what is wrong, without a value
// from the body, and inv is nil.
func readWebhookEvent(body []byte) (inv *InvoiceStatusResponse, reason string) {
	inv, err := decodeWebhook(body)
	if err != nil {
		if !json.Valid(body) {
			return nil, "the body is not JSON"
		}
		if reason := repeatedKey(body); reason != "" {
			return nil, reason
		}
		if m, ok := undocumented().Models.Mismatch(body, reflect.TypeFor[InvoiceStatusResponse]()); ok {
			return nil, m.Text()
		}

		return nil, "the body could not be decoded"
	}
	// decodeWebhook leaves a field that is absent or null at its zero value.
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
	case absent(has.Currency) || inv.Currency == 0: // a blank ccy is read as 0
		return nil, "ccy: missing"
	case !isCurrency(inv.Currency):
		return nil, "ccy" + notACurrency
	}
	for _, op := range inv.CancelList {
		if strings.TrimSpace(string(op.Status)) == "" { // a null entry has none either
			return nil, "cancelList[].status: missing"
		}
		if op.Currency != 0 && !isCurrency(op.Currency) {
			return nil, "cancelList[].ccy" + notACurrency
		}
	}

	return inv, ""
}

// unparsedKey is the deduper's key of an event that could not be read.
func unparsedKey(body []byte) string {
	sum := sha256.Sum256(body)

	return "sha256:" + hex.EncodeToString(sum[:])
}
