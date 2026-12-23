package webhook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"reflect"
	"strings"
	"sync"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// ErrUnparsed is wrapped by the error [Options.OnError] receives for a
// signed event that [Parse] refuses when [Options.OnUnparsed] is not
// set. The error's text is [Unparsed.Message].
var ErrUnparsed = errors.New("monobank sent an event this SDK could not read")

// ErrUnparsedOtherAccount is wrapped by the error [Options.OnError]
// receives for a signed event that [Parse] refuses whose data.account is
// readable and not in [Options.Accounts]: the handler answers it 200
// without calling OnUnparsed. The error carries the reason, never the
// account or another value from the body.
var ErrUnparsedOtherAccount = errors.New("webhook: skipped an event this SDK could not read: its account is not in Accounts")

// The form for undocumented API behaviour that the link opens, its
// title and the link's bound, shared with internal/undoc's reports.
const (
	newIssueURL   = undoc.IssueBaseURL
	issueTemplate = undoc.IssueTemplate
	issueTitle    = undoc.IssueTitlePrefix
	maxIssueURL   = undoc.MaxIssueURL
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

// Unparsed is a signed event that [Parse] refuses: a value of another
// JSON type than the SDK expects, or a body that is not JSON. The
// handler gives it to [Options.OnUnparsed].
//
// [Unparsed.LogValue] and [Unparsed.Format] show only the reason and the
// body's size: the body carries personal data.
type Unparsed struct {
	// Body is the request's body, byte for byte; X-Sign verified it. It
	// carries the account, the amounts, the balance, and the names and
	// IBANs of counterparties. The handler reads each request into a
	// buffer of its own, so Body may be kept after OnUnparsed returns.
	Body []byte
	// Reason says why Parse refused the body: the path of the field and
	// what JSON type was expected and what came, for example
	// "data.statementItem.amount: expected an integer, got a string". It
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
// of the SDK's own types ([Response], [Data], [bank.Transaction]), in any
// case of ASCII letters, as the decoder matches them; other keys are
// shown as "?". The value of the top-level "type" is kept only when it is
// a Type* constant. A body that is not JSON is reported by its length
// only. The shape is cut so the link stays under 6 KiB; it then ends
// with a note that says so.
func (u Unparsed) Report() string { return u.issue().report() }

// IssueURL is a link to the SDK repository's form for undocumented API
// behaviour, with the fields of [Unparsed.Report] filled in. The title is
// "Undocumented behaviour: unparsed webhook:statement" and the field path,
// never a value. It is under 6 KiB. Opening it sends nothing; read the report
// before submitting the form.
func (u Unparsed) IssueURL() string { return u.issue().link() }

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

// issueFields are the fields of the form, by their ids.
type issueFields struct {
	title, sdk, platform, kind, where, reason, shape string
}

// issue fills the form's fields, cutting the event's shape until the
// link fits in maxIssueURL.
func (u Unparsed) issue() *issueFields {
	reason := undoc.CutString(u.reason(), maxReason)
	f := &issueFields{
		title:    issueTitle + unparsedKind + " " + unparsedWhere,
		sdk:      undoc.SDKField(),
		platform: undoc.PlatformField(),
		kind:     unparsedKind,
		where:    unparsedWhere,
		reason:   reason,
	}
	if path := reasonPath(reason); path != "" {
		f.title += " (" + path + ")"
	}
	shape, isJSON, cut := eventShape(u.Body, maxIssueURL)
	if !isJSON {
		f.shape = fmt.Sprintf("The body is not JSON the SDK can decode: %d bytes.", len(u.Body))

		return f
	}
	for {
		f.shape = string(shape)
		if cut {
			f.shape += " ... (cut to fit the link)"
		}
		over := len(f.link()) - maxIssueURL
		if over <= 0 || len(shape) == 0 {
			return f
		}
		// A byte of the shape is at most 3 in the link (%XX), so this
		// cuts at least what is needed, and not much more.
		n := max(len(shape)-(over+2)/3, 0)
		shape, cut = shape[:n], true
	}
}

func (f *issueFields) link() string {
	return newIssueURL + "?" + url.Values{
		"template": {issueTemplate},
		"title":    {f.title},
		"sdk":      {f.sdk},
		"platform": {f.platform},
		"kind":     {f.kind},
		"where":    {f.where},
		"reason":   {f.reason},
		"shape":    {f.shape},
	}.Encode()
}

func (f *issueFields) report() string {
	return "Title: " + f.title + "\nSDK: " + f.sdk + "\nPlatform: " + f.platform + "\nKind: " + f.kind +
		"\nWhere: " + f.where + "\nReason: " + f.reason +
		"\nShape (every value replaced by its JSON type; keys the SDK knows, and the value of \"type\" when it " +
		"is a type the SDK knows, are kept; other keys are shown as \"?\"):\n" + f.shape + "\n"
}

// reasonPath is the field path that starts a reason, or "" when the
// reason has none ("the body is not JSON", "body: expected an object")
// or one of its keys is not a JSON name of the SDK's types, as in an
// Unparsed built by hand.
func reasonPath(reason string) string {
	path, _, found := strings.Cut(reason, ": ")
	if !found || len(path) > maxPath {
		return ""
	}
	for _, key := range strings.Split(path, ".") {
		if !knownKey(key) {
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
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)
	r.Leaf(reflect.TypeFor[epoch.Seconds](), undoc.Integer)

	return r
})

// knownKeys are the JSON names of Response and the types under it. Only
// these keys are shown in a report: any other key may be data (an
// account id or a name used as a key).
var knownKeys = sync.OnceValue(func() undoc.Names { return models().Names(reflect.TypeFor[Response]()) })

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

// otherType reports whether body has a single top-level "type" that is a
// string other than StatementItem, read as the relay reads it. Parse
// refuses such a body when its data has another shape than Data, but
// the event is of a type the SDK does not know, not a broken one.
func otherType(body []byte) bool {
	root, ok := eventjson.Read(body)
	if !ok {
		return false
	}
	o, _ := root.(eventjson.Object)
	v, found, single := o.Member("type")
	s, isString := v.(string)

	return found && single && isString && s != TypeStatementItem
}

// eventShape renders body with every value replaced by its JSON type, at
// most limit bytes of it; cut says it was longer. The output is ASCII.
// isJSON is false, and shape empty, when body is not JSON the standard
// decoder reads.
func eventShape(body []byte, limit int) (shape []byte, isJSON, cut bool) {
	return undoc.LegacyShape(body, knownKeys(), []string{TypeStatementItem}, limit)
}

// unparsedKey is the deduper's key of a body Parse refused: it has no
// transaction id that can be read.
func unparsedKey(body []byte) string {
	sum := sha256.Sum256(body)

	return "sha256:" + hex.EncodeToString(sum[:])
}

// unparsedReason says why Parse refuses body. It is built from the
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
	if m, ok := models().Mismatch(body, reflect.TypeFor[Response]()); ok {
		return m.Text()
	}

	return "the body could not be decoded"
}
