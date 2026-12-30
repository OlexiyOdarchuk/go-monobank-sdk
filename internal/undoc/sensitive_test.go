package undoc_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

type (
	documentType string
	gender       string
	contact      struct {
		Document documentType `json:"documentType"`
		Gender   gender       `json:"gender"`
	}
	contacts struct {
		List []contact `json:"list"`
	}
)

func sensitiveRegistry() *undoc.Registry {
	r := registry()
	undoc.SensitiveEnum[documentType](r, "ID_CARD")

	return r
}

var whereContacts = undoc.WhereOf("GET", "/ext/v1/salary-contacts")

func sensitiveReport(r *undoc.Registry, path undoc.Path, t reflect.Type, value string, got undoc.JSONType) *undoc.Report {
	hit := r.EnumHit(t, path, value, got)
	s := undoc.SeenParts{
		Client: undoc.ClientBusiness, Attempt: 1, Status: 200, Header: header("Content-Type", "application/json"),
		BodyType: reflect.TypeFor[contacts](),
		Body:     fmt.Appendf(nil, `{"list":[{"documentType":%q,"gender":%q}]}`, value, value),
	}

	return r.Build(testEnv, undoc.UnknownValue, whereContacts, undoc.DecodedAsUnknown, s, &hit, nil)
}

func TestSensitiveEnum(t *testing.T) {
	r := sensitiveRegistry()
	path := undoc.PathOf("list", "[]", "documentType")
	docs := reflect.TypeFor[documentType]()
	rep := sensitiveReport(r, path, docs, "newCard", undoc.String)
	assert.Contains(t, string(rep.JSON()), `"expected":{"enum":true,"path":"list[].documentType","type":"string"},"got":{"type":"string"},`)
	require.NoError(t, rep.Validate(undoc.SharedVocab()))
	sum := sha256.Sum256([]byte(`v1|unknown-value|GET /ext/v1/salary-contacts|{"enum":true,"path":"list[].documentType","type":"string"}|` +
		`{"type":"string"}|decoded-as-unknown`))
	assert.Equal(t, hex.EncodeToString(sum[:]), rep.Signature())
	assert.Equal(t, "GET /ext/v1/salary-contacts answered 200, and list[].documentType was a value, which the SDK does not know; decoded as unknown.",
		rep.Reason())
	link, err := url.Parse(rep.IssueURL())
	require.NoError(t, err)
	assert.Contains(t, link.Query().Get("shape"), `  "got": {"type":"string"}`+"\n}")

	registered, known := r.EnumKnown(docs, "ID_CARD")
	assert.True(t, registered && known, "it is an enum like any other")
	assert.Contains(t, r.EnumTypes(), docs)
}

// Whatever the value, its length and its class, everything the report
// gives is the same, so nothing of it can be told.
func TestSensitiveEnum_NothingOfTheValue(t *testing.T) {
	r := sensitiveRegistry()
	docs := reflect.TypeFor[documentType]()
	for _, tt := range []struct {
		name string
		path undoc.Path
		typ  reflect.Type
	}{
		{"marked type", undoc.PathOf("list", "[]", "documentType"), docs},
		{"marked type, a list", undoc.PathOf("documentType", "[]"), docs},
		{"the name alone", undoc.PathOf("list", "[]", "gender"), reflect.TypeFor[gender]()},
		{"the name alone, no type", undoc.PathOf("documentType"), nil},
		{"marked type under another name", undoc.PathOf("list", "[]", "type"), docs},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fresh(t)
			outputs := map[string]bool{}
			var log strings.Builder
			l := slog.New(slog.NewTextHandler(&log, noTime))
			for _, value := range append([]string{"", "x", "newCard", "SCREAMING_CASE", "12", strings.Repeat("a", 70), "а б"}, markers...) {
				rep := sensitiveReport(r, tt.path, tt.typ, value, undoc.String)
				out := string(rep.JSON()) + rep.Warn() + rep.IssueURL() + rep.Title() + rep.Signature()
				outputs[out] = true
				// Not even that it came as a number.
				number := sensitiveReport(r, tt.path, tt.typ, value, undoc.Integer)
				outputs[string(number.JSON())+number.Warn()+number.IssueURL()+number.Title()+number.Signature()] = true
				assert.NotContains(t, rep.Warn(), "newCard")
				assert.NotContains(t, string(rep.JSON()), `"class"`)
				assert.NotContains(t, string(rep.JSON()), `"length"`)
				assertNoMarker(t, "report", out)
				hit := r.EnumHit(tt.typ, tt.path, value, undoc.String)
				assert.Empty(t, hit.Value(), "the value is not even kept")
				undoc.Notice(l, rep)
			}
			assert.Len(t, outputs, 1)
			assert.Equal(t, 1, strings.Count(log.String(), undoc.WarnMessage), "one warn, whatever the values")
		})
	}
	// Any other field is told as before.
	other := sensitiveReport(r, undoc.PathOf("list", "[]", "type"), reflect.TypeFor[accountType](), "newCard", undoc.String)
	assert.Contains(t, string(other.JSON()), `"got":{"class":"camelCase","length":7,"type":"string"}`)
	assert.Contains(t, other.Warn(), `"newCard"`)
}

// The report server takes the bare type for the two fields and nothing
// else, and class and length everywhere else.
func TestValidate_SensitiveFields(t *testing.T) {
	base := string(snapshotReports()["unknown-value-hidden"].JSON())
	const bare, full = `"got":{"type":"string"}`, `"got":{"class":"camelCase","length":7,"type":"string"}`
	for _, tt := range []struct {
		path, got string
		ok        bool
	}{
		{"list[].documentType", bare, true},
		{"gender", bare, true},
		{"gender[]", bare, true},
		{"list[].documentType", full, false},
		{"gender", full, false},
		{"gender", `"got":{"class":"camelCase","type":"string"}`, false},
		{"gender", `"got":{"length":7,"type":"string"}`, false},
		{"list[].type", bare, false},
		{"list[].type", full, true},
		{"gender.type", bare, false},
		{"gender.type", full, true},
		{"", bare, false},
	} {
		payload := strings.Replace(strings.Replace(base, `"path":"gender"`, `"path":"`+tt.path+`"`, 1), bare, tt.got, 1)
		err := undoc.Validate([]byte(payload), undoc.SharedVocab())
		if tt.ok {
			assert.NoError(t, err, "%s %s", tt.path, tt.got)
		} else {
			assert.ErrorIs(t, err, undoc.ErrInvalid, "%s %s", tt.path, tt.got)
		}
	}
	// Other kinds have the bare type as they always had.
	unparsed := strings.NewReplacer(`"unknown-value"`, `"unparsed"`, "decoded-as-unknown", "returned-decode-error",
		bare, `"got":{"type":"integer"}`).Replace(base)
	assert.NoError(t, undoc.Validate([]byte(unparsed), undoc.SharedVocab()))
}
