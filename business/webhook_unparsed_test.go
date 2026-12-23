package business

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func issueForm(t *testing.T, u UnparsedWebhook) url.Values {
	t.Helper()
	link, err := url.Parse(u.IssueURL())
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/new", link.Scheme+"://"+link.Host+link.Path)

	return link.Query()
}

func TestUnparsedWebhook_Report(t *testing.T) {
	u := whRefused(t, `{"version":1,"payment":{"id":"","PRIVATE":"x","Reverse":true,"ultimateDebit":{"idCode":1,"type":null}}}`)
	const (
		title  = "Undocumented behaviour: unparsed webhook:business (payment.time)"
		reason = "payment.time: missing"
		shape  = `{"version":number,"payment":{"id":string,"?":string,"Reverse":boolean,"ultimateDebit":{"idCode":number,"?":null}}}`
	)
	q := issueForm(t, *u)
	for field, want := range map[string]string{
		"template": "undocumented.yml", "title": title, "kind": "unparsed", "where": "webhook:business",
		"reason": reason, "shape": shape,
	} {
		assert.Equal(t, want, q.Get(field), field)
	}
	assert.NotEmpty(t, q.Get("sdk"))
	assert.NotEmpty(t, q.Get("platform"))

	report := u.Report()
	for _, line := range []string{"Title: " + title, "Kind: unparsed", "Where: webhook:business", "Reason: " + reason, shape,
		`Shape (every value replaced by its JSON type; keys the SDK knows are kept; other keys are shown as "?"):`} {
		assert.Contains(t, report, line+"\n")
	}
	assert.NotContains(t, report, `value of "type"`, "the body of this webhook has no type")
	assert.Equal(t, "monobank sent a payment event this SDK could not read: "+reason+
		".\nPlease report it so we can fix it (nothing is sent automatically):\n"+u.IssueURL(), u.Message())
}

func TestUnparsedWebhook_Report_NotJSON(t *testing.T) {
	u := whRefused(t, `{"PRIVATE`)
	q := issueForm(t, *u)
	assert.Equal(t, "Undocumented behaviour: unparsed webhook:business", q.Get("title"))
	assert.Equal(t, "The body is not JSON the SDK can decode: 9 bytes.", q.Get("shape"))
}

func TestUnparsedWebhook_LongBodyFitsTheLink(t *testing.T) {
	u := whRefused(t, `{"payment":[`+strings.Repeat(`{"PRIVATE":"PRIVATE"},`, 5000)+`0]}`)
	assert.LessOrEqual(t, len(u.IssueURL()), 6<<10)
	assert.Contains(t, u.Report(), "cut to fit the link")
	assert.NotContains(t, u.IssueURL(), "PRIVATE")

	u.Reason = strings.Repeat("ї", 5000)
	assert.LessOrEqual(t, len(u.IssueURL()), 6<<10)
}

// Every name of the payment's model is shown in a report, and nothing else.
func TestUnparsedWebhook_KnownKeys(t *testing.T) {
	want := []string{"version", "payment"}
	for _, m := range []reflect.Type{reflect.TypeFor[WebhookPayment](), reflect.TypeFor[StatementUltimateDebit]()} {
		for i := range m.NumField() {
			name, _, _ := strings.Cut(m.Field(i).Tag.Get("json"), ",")
			want = append(want, name)
		}
	}
	require.Len(t, want, 20)
	body := `{"` + strings.Join(want, `":0,"`) + `":0}`
	assert.Equal(t, strings.ReplaceAll(body, "0", "number"), issueForm(t, UnparsedWebhook{Body: []byte(body)}).Get("shape"))
	assert.Equal(t, `{"?":number,"?":number}`,
		issueForm(t, UnparsedWebhook{Body: []byte(`{"type":0,"UA213223130000026007233566001":0}`)}).Get("shape"))
}

// The table of fields and the model must not drift apart: a field added to
// one only would be reported as unread, or silently left empty.
func TestWebhookFields_MatchTheModel(t *testing.T) {
	var table []string
	for _, f := range webhookFields {
		table = append(table, strings.Join(f.path, "."))
	}
	model := []string{"payment"}
	for i := range reflect.TypeFor[WebhookPayment]().NumField() {
		name, _, _ := strings.Cut(reflect.TypeFor[WebhookPayment]().Field(i).Tag.Get("json"), ",")
		model = append(model, "payment."+name)
	}
	for i := range reflect.TypeFor[StatementUltimateDebit]().NumField() {
		name, _, _ := strings.Cut(reflect.TypeFor[StatementUltimateDebit]().Field(i).Tag.Get("json"), ",")
		model = append(model, "payment.ultimateDebit."+name)
	}
	assert.Equal(t, model, table)
}

func TestUnparsedWebhook_DedupKey(t *testing.T) {
	// echo -n '{' | sha256sum
	const sum = "021fb596db81e6d02bf3d2586ee3981fe519f275c0ac9ca76bbcf2ebb4097d96"
	u := whRefused(t, `{`)
	assert.Equal(t, "body|payment.incoming|"+sum, u.DedupKey())
	u.Type = "payment.a|b%7C"
	assert.Equal(t, "body|payment.a%7Cb%257C|"+sum, u.DedupKey())
	assert.Equal(t, fmt.Sprintf("body|payment.outgoing|%x", sha256.Sum256([]byte(whPayment))),
		UnparsedWebhook{Type: WebhookPaymentOutgoing, Body: []byte(whPayment)}.DedupKey())
}

// An event type the SDK does not know says nothing about what the payment
// means, so the event is not handed over as a payment.
func TestUnparsedWebhook_UnknownEventType(t *testing.T) {
	const eventType = "payment.PRIVATE_1"
	const reason = "X-Bank-Event-Type: a value the SDK does not know (class other, length 17)"
	for _, body := range []string{whSpecEvent, whPayment, `{"payment":{}}`} {
		e, u := parseWebhookEvent(whHeaders(eventType), []byte(body))
		require.Nil(t, e)
		require.NotNil(t, u)
		assert.Equal(t, WebhookEventType(eventType), u.Type)
		assert.Equal(t, body, string(u.Body))
		assert.Equal(t, reason, u.Reason)
		assert.Equal(t, fmt.Sprintf("body|%s|%x", eventType, sha256.Sum256([]byte(body))), u.DedupKey())

		q := issueForm(t, *u)
		assert.Equal(t, "unknown-value", q.Get("kind"))
		assert.Equal(t, "webhook:business", q.Get("where"))
		assert.Equal(t, reason, q.Get("reason"))
		assert.Equal(t, "Undocumented behaviour: unknown-value webhook:business (X-Bank-Event-Type)", q.Get("title"))
		assert.Contains(t, q.Get("shape"), `"payment":{`)
		assert.Contains(t, u.Message(), "monobank sent a payment event of a type this SDK does not know: "+reason+".\n")
		// The value itself is for the application, not for a public issue.
		for _, public := range []string{u.Reason, u.Message(), u.Report(), u.IssueURL()} {
			assert.NotContains(t, public, "PRIVATE")
		}
	}
	for _, listed := range []WebhookEventType{WebhookPaymentIncoming, WebhookPaymentOutgoing} {
		e, u := parseWebhookEvent(whHeaders(string(listed)), []byte(whSpecEvent))
		require.Nil(t, u)
		require.NotNil(t, e)
		assert.Equal(t, listed, e.Type)
	}
	// The type is compared as sent.
	_, u := parseWebhookEvent(whHeaders("payment.Incoming"), []byte(whSpecEvent))
	assert.NotNil(t, u)
	// The length a report gives has a limit, as in every other report.
	_, u = parseWebhookEvent(whHeaders("payment."+strings.Repeat("a", 5000)), []byte(whSpecEvent))
	require.NotNil(t, u)
	assert.Contains(t, u.Reason, "length 64)")
}

// An UnparsedWebhook without a Reason works one out, and one with a Reason
// that is not a path of known names keeps it out of the title.
func TestUnparsedWebhook_BuiltByHand(t *testing.T) {
	assert.Contains(t, UnparsedWebhook{Body: []byte(`{}`)}.Message(), "payment: missing")
	assert.Contains(t, UnparsedWebhook{Type: "payment.new"}.Message(), "X-Bank-Event-Type: a value")
	q := issueForm(t, UnparsedWebhook{Reason: "payment.Petro: missing"})
	assert.Equal(t, "Undocumented behaviour: unparsed webhook:business", q.Get("title"))
}

func TestUnparsedWebhook_Masked(t *testing.T) {
	for _, body := range []string{
		`{"payment":{"id":"","time":"PRIVATE","PRIVATE":"PRIVATE"}}`,
		`{"payment":{"amount":"PRIVATE","id":"PRIVATE","time":1,"currencyCode":"PRIVATE","reverse":true,"status":"PRIVATE"}}`,
		`{"payment":{"id":{"PRIVATE":"PRIVATE"}}}`, `"PRIVATE"`, `{"PRIVATE`, "\"PRIVATE\xff\"", `{"PRIVATE":[["PRIVATE"]]}`,
	} {
		u := whRefused(t, body)
		assert.Regexp(t, whReason, u.Reason)
		for _, out := range []string{whLogged(*u), whLogged(u), u.Message(), u.Report(), u.IssueURL(), u.Reason} {
			assert.NotContains(t, out, "PRIVATE")
			assert.NotContains(t, out, fmt.Sprintf("%x", "PRIVATE"))
			assert.NotContains(t, out, strings.Trim(fmt.Sprint([]byte("PRIVATE")), "[]"))
		}
		out := whLogged(*u)
		for _, shown := range []string{u.Reason, fmt.Sprintf("bodyBytes:%d", len(body)), whEventID, whDeliveryID, "payment.incoming"} {
			assert.Contains(t, out, shown)
		}
	}
	assert.NotContains(t, whLogged(UnparsedWebhook{Body: []byte("PRIVATE"), Timestamp: time.Unix(1, 0)}), "PRIVATE")
}
