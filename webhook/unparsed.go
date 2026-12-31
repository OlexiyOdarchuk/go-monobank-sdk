package webhook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/ccy"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// ErrUnparsed is wrapped by the error [Options.OnError] receives for a
// signed event for [Options.OnUnparsed] when that is not set. The error's text
// is [Unparsed.Message].
var ErrUnparsed = errors.New("monobank sent an event this SDK could not read")

// ErrUnparsedOtherAccount is wrapped by the error [Options.OnError]
// receives for a signed event for [Options.OnUnparsed] whose data.account
// is readable and not in [Options.Accounts]: the handler answers it 200
// without calling OnUnparsed. The error carries the reason, never the
// account or another value from the body.
var ErrUnparsedOtherAccount = errors.New("webhook: skipped an event this SDK could not read: its account is not in Accounts")

// The title of the form for undocumented API behaviour that the link
// opens, and the link's bound, shared with internal/undoc's reports.
const (
	issueTitle  = undoc.IssueTitlePrefix
	maxIssueURL = undoc.MaxIssueURL
)

// The kind and the place of the behaviour, in the vocabulary shared with
// monobank-rs: a signed statement webhook event the SDK cannot read
// (personal and corporate statement webhooks share "webhook:statement").
var (
	unparsedKind  = undoc.Unparsed.String()
	unparsedWhere = undoc.WebhookStatement.String()
)

// maxPath bounds the field path in the title.
const maxPath = 100

// maxReason bounds the reason in the title and the report, so an
// Unparsed built by hand with a long Reason still gets a link that fits.
const maxReason = 200

// shapeNote says how eventShape writes a body.
const shapeNote = "every value replaced by its JSON type; keys the SDK knows, and the value of \"type\" when it " +
	"is a type the SDK knows, are kept; other keys are shown as \"?\""

// Unparsed is a signed event that [Parse] refuses (a value of another JSON
// type than the SDK expects, a key that its object has twice, or a body that
// is not JSON), or one without a
// field the spec shows in every event, which would look like a payment with
// empty fields. The handler gives it to [Options.OnUnparsed], which lists
// the fields.
//
// [Unparsed.LogValue] and [Unparsed.Format] show only the reason and the
// body's size: the body carries personal data.
type Unparsed struct {
	// Body is the request's body, byte for byte; X-Sign verified it. It
	// carries the account, the amounts, the balance, and the names and
	// IBANs of counterparties. The handler reads each request into a
	// buffer of its own, so Body may be kept after OnUnparsed returns.
	Body []byte
	// Reason says why the event was not read: the path of the field and
	// what JSON type was expected and what came, for example
	// "data.statementItem.amount: expected an integer, got a string", or
	// "data.statementItem.id: missing". It
	// never contains a value from the body.
	Reason string
}

// newUnparsed is the Unparsed of a body Parse refused.
func newUnparsed(body []byte) *Unparsed {
	return &Unparsed{Body: body, Reason: unparsedReason(body)}
}

// Message is a text for the developer: the reason, and a link that opens
// a new issue in the SDK's repository with [Unparsed.Report] filled in.
// Nothing is sent: the issue is created only if someone submits that
// form. OnError receives the same text when OnUnparsed is not set.
func (u Unparsed) Message() string { return u.err().Error() }

func (u Unparsed) err() error {
	return fmt.Errorf("%w: %s.\nPlease report it so we can fix it (nothing is sent automatically):\n%s",
		ErrUnparsed, u.reason(), u.IssueURL())
}

// Report is what [Unparsed.IssueURL] fills into the form, field by field,
// so it can also be pasted into the form by hand: the title, the SDK
// version, the platform and Go version, the kind ("unparsed") and place
// ("webhook:statement"), the reason, and the event with every value
// replaced by its JSON type. Keys are kept only when they are JSON names
// of the SDK's own types ([Response], [Data], [bank.Transaction], and
// [personal.PaymentStatus] for the state of a payment), in any
// case of ASCII letters, as the decoder matches them; other keys are
// shown as "?". The value of the top-level "type" is kept only when it is
// a Type* constant. A body that is not JSON is reported by its length
// only. The shape is cut so the link stays under 6 KiB; it then ends
// with a note that says so.
func (u Unparsed) Report() string { return u.issue().Report() }

// IssueURL is a link to the SDK repository's form for undocumented API
// behaviour, with the fields of [Unparsed.Report] filled in. The title is
// "Undocumented behaviour: unparsed webhook:statement" and the field path,
// never a value. It is under 6 KiB. Opening it sends nothing; read the report
// before submitting the form.
func (u Unparsed) IssueURL() string { return u.issue().Link() }

// LogValue implements [slog.LogValuer]: the reason and the body's size,
// never the body.
func (u Unparsed) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("reason", u.reason()),
		slog.Int("bodyBytes", len(u.Body)),
	)
}

// Format prints, for every verb, the masked view that
// [Unparsed.LogValue] gives slog.
func (u Unparsed) Format(f fmt.State, verb rune) { redact.Format(f, verb, u.LogValue()) }

// reason is Reason, or one worked out from Body when the caller built an
// Unparsed without it.
func (u Unparsed) reason() string {
	if u.Reason != "" {
		return u.Reason
	}

	return unparsedReason(u.Body)
}

// issue fills the form's fields, cutting the event's shape until the
// link fits in maxIssueURL.
func (u Unparsed) issue() *undoc.IssueFields {
	reason := undoc.CutString(u.reason(), maxReason)
	f := &undoc.IssueFields{
		Title:     issueTitle + unparsedKind + " " + unparsedWhere,
		SDK:       undoc.SDKField(),
		Platform:  undoc.PlatformField(),
		Kind:      unparsedKind,
		Where:     unparsedWhere,
		Reason:    reason,
		ShapeNote: shapeNote,
	}
	keys := knownKeys()
	if isPayment(u.Body) {
		keys = paymentKeys()
	}
	if path := reasonPath(reason, keys); path != "" {
		f.Title += " (" + path + ")"
	}
	shape, isJSON, cut := eventShape(u.Body, keys, maxIssueURL)
	if !isJSON {
		f.Shape = fmt.Sprintf("The body is not JSON the SDK can decode: %d bytes.", len(u.Body))

		return f
	}
	f.FitShape(shape, cut)

	return f
}

// reasonPath is the field path that starts a reason, or "" when the
// reason has none ("the body is not JSON", "body: expected an object")
// or one of its keys is not a JSON name of the SDK's types, as in an
// Unparsed built by hand.
func reasonPath(reason string, keys undoc.Names) string {
	path, _, found := strings.Cut(reason, ": ")
	if !found || len(path) > maxPath {
		return ""
	}
	for _, key := range strings.Split(path, ".") {
		if !keys.Has(key) {
			return ""
		}
	}

	return path
}

// models describes the event's types to internal/undoc:
// bank.Transaction reads the keys of its own tags (through a copy of
// itself), and money.Money and epoch.Seconds each read one integer.
var models = sync.OnceValue(func() *undoc.Registry {
	r := undoc.NewRegistry()
	r.Keys(reflect.TypeFor[bank.Transaction](), reflect.TypeFor[bank.Transaction]())
	// personal.PaymentStatus reads the keys of its own tags too.
	r.Keys(reflect.TypeFor[personal.PaymentStatus](), reflect.TypeFor[personal.PaymentStatus]())
	undoc.Enum(r, personal.PaymentAwaitingConfirmation, personal.PaymentConfirmed, personal.PaymentProcessing,
		personal.PaymentSuccess, personal.PaymentPartiallyCompleted, personal.PaymentFailed, personal.PaymentDeclined,
		personal.PaymentExpired, personal.PaymentCancelled)
	undoc.Enum(r, personal.PaymentLegPlanned, personal.PaymentLegProcessing, personal.PaymentLegSuccess, personal.PaymentLegFailed)
	undoc.Enum(r, personal.PaymentReceiverIBAN, personal.PaymentReceiverCard, personal.PaymentReceiverPhone)
	r.ReadsLike(reflect.TypeFor[currency.Code](), reflect.TypeFor[ccy.Code]())
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)
	r.Leaf(reflect.TypeFor[epoch.Seconds](), undoc.Integer)
	r.Leaf(reflect.TypeFor[time.Time](), undoc.String)

	return r
})

// knownKeys are the JSON names of Response and the types under it. Only
// these keys are shown in a report: any other key may be data (an
// account id or a name used as a key).
var knownKeys = sync.OnceValue(func() undoc.Names { return models().Names(reflect.TypeFor[Response]()) })

// paymentKeys are the JSON names of personal.PaymentStatus and the types
// under it, shown in the report of a payment's state.
var paymentKeys = sync.OnceValue(func() undoc.Names {
	return models().Names(reflect.TypeFor[personal.PaymentStatus]())
})

// knownKey reports whether k is one of knownKeys, compared under ASCII
// case folding as the decoder matches keys.
func knownKey(k string) bool { return knownKeys().Has(k) }

// unparsedAccount is data.account of a body Parse refused, read as the
// relay's account rule reads it (internal/eventjson): the body's "type"
// is the single string "StatementItem", "data" and "account" appear once,
// exactly so spelled, and the account is a non-empty valid string. ok is
// false otherwise.
func unparsedAccount(body []byte) (account string, ok bool) {
	root, ok := eventjson.Read(body)
	if !ok || !eventjson.IsStatementItem(root) {
		return "", false
	}
	account, ok = eventjson.Account(root)

	return account, ok && account != ""
}

// repeatedTime reports whether the time of a statement event is not known
// because a key on the way to it is there twice.
func repeatedTime(body []byte) bool {
	root, _ := eventjson.Read(body)
	data, twice := folded(root, "data")
	if twice {
		return true
	}
	item, twice := folded(data, "statementItem")
	if twice {
		return true
	}
	_, twice = folded(item, "time")

	return twice
}

// repeatedAccount is [repeatedTime] for data.account and the type, without
// which the account says nothing.
func repeatedAccount(body []byte) bool {
	root, _ := eventjson.Read(body)
	if _, twice := folded(root, "type"); twice {
		return true
	}
	data, twice := folded(root, "data")
	if twice {
		return true
	}
	_, twice = folded(data, "account")

	return twice
}

// folded is the value of key in v, in any letter case, as encoding/json
// matches it; twice says that there are several.
func folded(v any, key string) (value any, twice bool) {
	o, _ := v.(eventjson.Object)
	n := 0
	for _, m := range o {
		if strings.EqualFold(m.Key, key) {
			value = m.Value
			n++
		}
	}

	return value, n > 1
}

// otherType reports whether body is an event of a type the SDK does not know.
// Parse refuses such a body when its data has another shape than Data, but it
// is not a broken one.
func otherType(body []byte) bool {
	_, ok := unknownType(body)

	return ok
}

// unknownType gives the single top-level "type" of body when that is a string
// other than StatementItem, read as the relay reads it.
func unknownType(body []byte) (name string, ok bool) {
	root, ok := eventjson.Read(body)
	if !ok {
		return "", false
	}
	o, _ := root.(eventjson.Object)
	v, _, single := o.Member("type")
	name, isString := v.(string)
	if !single || !isString || name == TypeStatementItem {
		return "", false
	}

	return name, true
}

// eventShape renders body with every value replaced by its JSON type, at
// most limit bytes of it; cut says it was longer. The output is ASCII.
// isJSON is false, and shape empty, when body is not JSON the standard
// decoder reads.
func eventShape(body []byte, keys undoc.Names, limit int) (shape []byte, isJSON, cut bool) {
	return undoc.LegacyShape(body, keys, []string{TypeStatementItem}, limit)
}

// unparsedKey is the deduper's key of a body without a transaction id that
// can be read.
func unparsedKey(body []byte) string {
	sum := sha256.Sum256(body)

	return "sha256:" + hex.EncodeToString(sum[:])
}

// missingField says which field a StatementItem event that Parse reads lacks,
// or "" when it has them all: the spec shows id, time, amount and
// currencyCode in every event. account is asked for only when the handler
// selects by it. Parse leaves an absent or null field at its zero value, so
// the same decoder is asked again, and both agree on what a key is.
//
// A body with a repeated key does not come here: [Parse] refuses it.
func missingField(body []byte, account bool) string {
	var v struct {
		Data struct {
			Account *string         `json:"account"`
			Item    json.RawMessage `json:"statementItem"`
		} `json:"data"`
	}
	const unread = "the body could not be decoded"
	if json.Unmarshal(body, &v) != nil {
		return unread
	}
	switch {
	case account && blank(v.Data.Account):
		return "data.account: missing"
	case absent(v.Data.Item):
		return "data.statementItem: missing"
	}
	var item struct {
		ID     *string         `json:"id"`
		Time   json.RawMessage `json:"time"`
		Amount json.RawMessage `json:"amount"`
		// Parse has refused a number that is no code; 0 is left to check here.
		Currency ccy.CodeOrDigits `json:"currencyCode"`
	}
	if json.Unmarshal(v.Data.Item, &item) != nil {
		return unread
	}
	switch {
	case blank(item.ID):
		return "data.statementItem.id: missing"
	case absent(item.Time):
		return "data.statementItem.time: missing"
	case absent(item.Amount):
		return "data.statementItem.amount: missing"
	case item.Currency == 0:
		return "data.statementItem.currencyCode: missing"
	}

	return ""
}

func blank(s *string) bool { return s == nil || strings.TrimSpace(*s) == "" }

func absent(v json.RawMessage) bool { return len(v) == 0 || string(v) == "null" }

// isPayment reports whether body is the final state of a payment
// ([Options.OnPayment]) and not an event: an object with a "paymentId" and
// no "type".
func isPayment(body []byte) bool { return hasKey(body, "paymentId") && !hasKey(body, "type") }

// hasKey reports whether body is an object with key, in any letter case, as
// encoding/json matches the keys Parse reads.
func hasKey(body []byte, key string) bool {
	root, _ := eventjson.Read(body)
	o, _ := root.(eventjson.Object)

	return slices.ContainsFunc(o, func(m eventjson.Member) bool { return strings.EqualFold(m.Key, key) })
}

// paymentFields are the fields of a payment's final state, strict for the
// ones that say what happened to which payment. The rest is there for its
// names, which a report shows.
type paymentFields struct {
	PaymentID *string  `json:"paymentId"`
	Status    *string  `json:"status"`
	Amount    *int64   `json:"amount"`
	Currency  ccy.Code `json:"ccy"`

	ExternalID json.RawMessage `json:"externalId"`
	Purpose    json.RawMessage `json:"purpose"`
	Receiver   json.RawMessage `json:"receiver"`
	Legs       json.RawMessage `json:"legs"`
	ExpiresAt  json.RawMessage `json:"expiresAt"`
	Modified   json.RawMessage `json:"modified"`
}

// repeatedKey says which key of body its object has twice, or "" when none
// does and for a body that is not JSON.
func repeatedKey(body []byte) string {
	model := reflect.TypeFor[Response]()
	if isPayment(body) {
		model = reflect.TypeFor[personal.PaymentStatus]()
	}
	path, _ := models().RepeatedKey(body, model, undoc.FoldedKeys)
	if path == "" {
		return ""
	}

	return undoc.RepeatedReason(path, "repeated")
}

// readPayment reads the final state of a payment. reason is "" when it has
// the fields that say what happened to which payment; otherwise it says
// what is wrong, without a value from the body. personal.PaymentStatus
// leaves an amount or a currency it cannot read at zero, so they are read
// here strictly.
func readPayment(body []byte) (payment *personal.PaymentStatus, reason string) {
	var v paymentFields
	if json.Unmarshal(body, &v) != nil {
		if m, ok := models().Mismatch(body, reflect.TypeFor[paymentFields]()); ok {
			return nil, m.Text()
		}

		return nil, "the body could not be decoded"
	}
	switch {
	case blank(v.PaymentID):
		return nil, "paymentId: missing"
	case blank(v.Status):
		return nil, "status: missing"
	case v.Amount == nil:
		return nil, "amount: missing"
	case v.Currency == 0:
		return nil, "ccy: missing"
	}
	payment = new(personal.PaymentStatus)
	if json.Unmarshal(body, payment) != nil {
		return nil, "the body could not be decoded"
	}

	return payment, ""
}

// unparsedReason says why no typed function gets body. It is built from the
// decoder's expectations and the JSON kinds in the body, never from the
// decoder's error text, which can quote a value ("number 1.5", or the
// strconv error epoch.Seconds wraps).
func unparsedReason(body []byte) string {
	if !json.Valid(body) {
		if _, ok := eventjson.Read(body); ok {
			return "the body is nested deeper than the decoder reads"
		}

		return "the body is not JSON"
	}
	if reason := repeatedKey(body); reason != "" {
		return reason
	}
	if isPayment(body) {
		if _, reason := readPayment(body); reason != "" {
			return reason
		}
	}
	if m, ok := models().Mismatch(body, reflect.TypeFor[Response]()); ok {
		return m.Text()
	}
	if reason := missingField(body, false); reason != "" {
		return reason
	}
	if reason := missingField(body, true); reason != "" {
		return reason
	}

	return "the body could not be decoded"
}
