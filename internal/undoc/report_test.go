package undoc_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

var update = flag.Bool("update", false, "rewrite the report snapshots")

// Models shaped like the SDK's, kept here so that the snapshots change
// only when the report does.
type accountType string

const (
	accountBlack accountType = "black"
	accountWhite accountType = "white"
)

type account struct {
	ID       string      `json:"id"`
	Type     accountType `json:"type"`
	Balance  int64       `json:"balance"`
	Currency int         `json:"currencyCode"`
	IBAN     string      `json:"iban"`
}

type clientInfo struct {
	ClientID string    `json:"clientId"`
	Name     string    `json:"name"`
	Accounts []account `json:"accounts"`
}

type person struct {
	ClientID  string `json:"clientId"`
	FirstName string `json:"fName"`
	LastName  string `json:"lName"`
	Gender    gender `json:"gender"`
	INN       string `json:"inn"`
}

type statementItem struct {
	ID          string `json:"id"`
	Time        int64  `json:"time"`
	Amount      int64  `json:"amount"`
	Comment     string `json:"comment"`
	CounterIBAN string `json:"counterIban"`
}

type paymInfo struct {
	Reference   string `json:"reference"`
	Destination string `json:"destination"`
}

type invoiceRequest struct {
	Amount   int64             `json:"amount"`
	Ccy      int               `json:"ccy"`
	Info     paymInfo          `json:"merchantPaymInfo"`
	Metadata map[string]string `json:"metadata"`
}

type event struct {
	Type string    `json:"type"`
	Data eventData `json:"data"`
}

type eventData struct {
	Account string        `json:"account"`
	Item    statementItem `json:"statementItem"`
}

// currencyCode is a number that may come as text.
type currencyCode int

type wireCurrency int

func (*wireCurrency) ReadsAs() reflect.Type { return reflect.TypeFor[int]() }

func (c *wireCurrency) UnmarshalJSON(b []byte) error {
	if string(b) == `"UAH"` {
		*c = 980

		return nil
	}

	return json.Unmarshal(b, (*int)(c))
}

type invoiceRow struct {
	InvoiceID string       `json:"invoiceId"`
	Status    string       `json:"status"`
	Amount    int64        `json:"amount"`
	Ccy       currencyCode `json:"ccy"`
}

type invoiceList struct {
	List []invoiceRow `json:"list"`
}

type grants struct {
	Grants []struct {
		RequestIDMask string `json:"requestIdMask"`
		Name          string `json:"name"`
		GrantedAt     string `json:"grantedAt"`
	} `json:"grants"`
}

var testEnv = undoc.Env{Version: "v2.4.0", OS: "linux", Arch: "amd64", GoVersion: "go1.26.2", Date: "2026-12-18"}

var (
	whereClientInfo = undoc.WhereOf("GET", "/personal/client-info")
	whereStatement  = undoc.WhereOf("GET", "/personal/statement/{account}/{from}/{to}")
	whereGrants     = undoc.WhereOf("GET", "/personal/corp/grants")
	whereInvoices   = undoc.WhereOf("GET", "/api/merchant/statement")
	whereInvoice    = undoc.WhereOf("POST", "/api/merchant/invoice/create")
	allowed         = undoc.NewWhereSet(whereClientInfo.String(), whereStatement.String(), whereInvoice.String(), whereInvoices.String(), whereGrants.String(),
		"webhook:statement", "webhook:acquiring", "webhook:installment", "webhook:business")
)

// vocab is the test models' names and where values, as the SDK's own
// list would be.
var vocab = undoc.NewVocab(allowed, registry(), reflect.TypeFor[clientInfo](),
	reflect.TypeFor[[]statementItem](), reflect.TypeFor[invoiceRequest](), reflect.TypeFor[event](), reflect.TypeFor[tree](), reflect.TypeFor[person](), reflect.TypeFor[grants](), reflect.TypeFor[invoiceList]())

func registry() *undoc.Registry {
	r := undoc.NewRegistry()
	undoc.Enum(r, accountBlack, accountWhite)
	r.ReadsLike(reflect.TypeFor[currencyCode](), reflect.TypeFor[wireCurrency]())

	return r
}

func header(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i < len(kv); i += 2 {
		h.Add(kv[i], kv[i+1])
	}

	return h
}

const clientInfoBody = `{"clientId":"kKGVoZuHWzqVoZuH","name":"Петренко Іван","webHookUrl":"https://example.com/hook",` +
	`"accounts":[{"id":"acc1","type":"black","balance":987654321,"currencyCode":980,"iban":"UA213223130000026007233566001"},` +
	`{"id":"acc2","type":"newCard","balance":4567890123,"currencyCode":980,"iban":"UA213223130000026007233566001",` +
	`"maskedPan":["537541******1234"]}]}`

// snapshotReports are one full report per kind, from bodies that carry
// values a real answer carries.
func snapshotReports() map[string]*undoc.Report {
	r := registry()
	personal := undoc.SeenParts{
		Client:  undoc.ClientPersonal,
		Options: undoc.OptRetry | undoc.OptRateLimiter,
		Attempt: 1,
		Status:  200,
		Header: header("Content-Type", "application/json; charset=utf-8", "Date", "Thu, 18 Dec 2026 10:00:00 GMT",
			"X-Leak-Comment-7f3a", "IvanPetrenko"),
		BodyType: reflect.TypeFor[clientInfo](),
		Body:     []byte(clientInfoBody),
	}
	statement := personal
	statement.Attempt = 2
	statement.BodyType = reflect.TypeFor[[]statementItem]()
	statement.Body = []byte(`[{"id":"kKGVoZuHWzqVoZuH","time":1554466347,"amount":"-100","comment":"leak-comment-7f3a",` +
		`"counterIban":"UA213223130000026007233566001"},{"id":"x","time":1,"amount":5,"comment":null}]`)
	invoice := undoc.SeenParts{
		Client:      undoc.ClientAcquiring,
		Options:     undoc.OptHTTPClient | undoc.OptLogger,
		Attempt:     1,
		Query:       url.Values{"IvanPetrenko": {"x"}},
		RequestType: reflect.TypeFor[invoiceRequest](),
		RequestBody: []byte(`{"amount":4200,"ccy":980,"merchantPaymInfo":{"reference":"order-987654321","destination":"Петренко Іван"},` +
			`"metadata":{"IvanPetrenko":"UA213223130000026007233566001"}}`),
		Status: 409,
		Header: header("Content-Type", "application/json", "X-Request-Id", "kKGVoZuHWzqVoZuH"),
		Body:   []byte(`{"errCode":"leak-comment-7f3a","errText":"Петренко Іван"}`),
	}
	hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), "newCard")
	field := undoc.NewFieldHit(undoc.PathOf("accounts", "[]"), undoc.Array)

	hidden := personal
	hidden.BodyType = reflect.TypeFor[person]()
	hidden.Body = []byte(`{"clientId":"kKGVoZuHWzqVoZuH","fName":"Іван","lName":"Петренко","gender":"IvanPetrenko","inn":"3096889974"}`)
	hiddenHit := r.EnumHit(reflect.TypeFor[gender](), undoc.PathOf("gender"), "IvanPetrenko", undoc.String)

	corporate := undoc.SeenParts{
		Client: undoc.ClientCorporate, Options: undoc.OptRateLimiter | undoc.OptRetry, Attempt: 1, Status: 200,
		Header:   header("Content-Type", "application/json", "Date", "Thu, 18 Dec 2026 10:00:00 GMT", "X-Leak-Comment-7f3a", "x"),
		BodyType: reflect.TypeFor[grants](),
		Body:     []byte(`{"grants":[{"requestIdMask":"a***b","name":"Іван","grantedAt":1700000123}]}`),
	}
	number := r.EnumHit(nil, undoc.PathOf("grants", "[]", "grantedAt"), "1700000123", undoc.Integer)

	invoices := personal
	invoices.Client = undoc.ClientAcquiring
	invoices.Query = url.Values{"from": {"1554466347"}, "to": {"1554466348"}}
	invoices.BodyType = reflect.TypeFor[invoiceList]()
	invoices.Body = []byte(`{"list":[{"invoiceId":"p2_9ZgpZVsl3","status":"success","amount":4200,"ccy":"UAH"},` +
		`{"invoiceId":"p2_9ZgpZVsl4","status":"success","amount":4200,"ccy":980},` +
		`{"invoiceId":"p2_9ZgpZVsl5","status":"success","amount":4200,"ccy":"IvanPetrenko"}]}`)

	return map[string]*undoc.Report{
		// A currency is a number that may come as text, but not as any text.
		"unparsed-ccy": r.Build(testEnv, undoc.Unparsed, whereInvoices, undoc.ReturnedDecodeError, invoices, nil, nil),
		// A value that came as a number.
		"unknown-value-integer": r.Build(testEnv, undoc.UnknownValue, whereGrants, undoc.DecodedAsUnknown,
			corporate, &number, nil),
		// A value the report says nothing about.
		"unknown-value-hidden": r.Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, hidden, &hiddenHit, nil),
		"unknown-value":        r.Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, personal, &hit, nil),
		"unparsed":             r.Build(testEnv, undoc.Unparsed, whereStatement, undoc.ReturnedDecodeError, statement, nil, nil),
		"unexpected-status": r.Build(testEnv, undoc.UnexpectedStatus, whereInvoice, undoc.ReturnedAPIError, invoice,
			nil, nil),
		"new-field": r.Build(testEnv, undoc.NewField, whereClientInfo, undoc.DecodedAsUnknown, personal, nil, &field),
	}
}

type snapshot struct {
	Payload   json.RawMessage   `json:"payload"`
	Signature string            `json:"signature"`
	Issue     map[string]string `json:"issue"`
	Warn      string            `json:"warn"`
}

// A snapshot for each kind, for two more unknown values and for a
// currency, shared with monobank-rs: the payload, the link's fields and the warn, exactly what the SDK would show or send. Run with -update to rewrite
// them, and read the diff.
func TestSnapshots(t *testing.T) {
	for kind, rep := range snapshotReports() {
		t.Run(kind, func(t *testing.T) {
			require.NoError(t, rep.Validate(vocab))
			assert.Equal(t, strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(kind, "-hidden"), "-integer"), "-ccy"), rep.Kind().String())
			link, err := url.Parse(rep.IssueURL())
			require.NoError(t, err)
			issue := map[string]string{}
			for k, v := range link.Query() {
				issue[k] = v[0]
			}
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			enc.SetIndent("", "  ")
			require.NoError(t, enc.Encode(snapshot{
				Payload:   rep.JSON(),
				Signature: rep.Signature(),
				Issue:     issue,
				Warn:      rep.Warn(),
			}))
			got := buf.Bytes()
			file := filepath.Join("..", "..", "testdata", "undocumented", "snapshots", kind+".json")
			if *update {
				require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
				require.NoError(t, os.WriteFile(file, got, 0o600))
			}
			want, err := os.ReadFile(file)
			require.NoError(t, err, "run go test -run TestSnapshots -update")
			assert.Equal(t, string(want), string(got), "run go test -run TestSnapshots -update and read the diff")
		})
	}
}

// Only a string can be a name, so a value of another type is not shown,
// however short.
func TestUnknownValue_OtherTypesAreNotShown(t *testing.T) {
	r := registry()
	path := undoc.PathOf("accounts", "[]", "type")
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200}
	signatures := map[string]bool{}
	for _, tt := range []struct {
		got           undoc.JSONType
		value, facts  string
		valueInTheURL string
	}{
		{undoc.String, "777", `{"class":"digits","length":3,"type":"string"}`, `"value":"777"`},
		{undoc.Integer, "777", `{"class":"digits","length":3,"type":"integer"}`, `"value":"?"`},
		{undoc.Integer, "-77", `{"class":"other","length":3,"type":"integer"}`, `"value":"?"`},
		{undoc.Number, "7.7", `{"class":"other","length":3,"type":"number"}`, `"value":"?"`},
	} {
		hit := r.EnumHit(nil, path, tt.value, tt.got)
		rep := r.Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, s, &hit, nil)
		require.NoError(t, rep.Validate(vocab))
		assert.Contains(t, string(rep.JSON()), `"got":`+tt.facts)
		link, err := url.Parse(rep.IssueURL())
		require.NoError(t, err)
		assert.Contains(t, link.Query().Get("shape"), tt.valueInTheURL)
		assert.Equal(t, tt.got == undoc.String, strings.Contains(rep.Warn(), tt.value), tt.facts)
		signatures[rep.Signature()] = true
	}
	assert.Len(t, signatures, 4, "the type is part of the signature")
	for _, got := range []undoc.JSONType{0, undoc.String | undoc.Integer} {
		hit := r.EnumHit(nil, path, "777", got)
		rep := r.Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, s, &hit, nil)
		require.ErrorIs(t, rep.Validate(vocab), undoc.ErrInvalid, "a value has one type")
	}
}

func TestSignature(t *testing.T) {
	reps := snapshotReports()
	rep := reps["unknown-value"]
	in := `v1|unknown-value|GET /personal/client-info|{"enum":true,"path":"accounts[].type","type":"string"}|` +
		`{"class":"camelCase","length":7,"type":"string"}|decoded-as-unknown`
	sum := sha256.Sum256([]byte(in))
	assert.Equal(t, hex.EncodeToString(sum[:]), rep.Signature())

	// What changes between processes and builds stays out of it.
	r := registry()
	hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), "newCard")
	other := undoc.Env{Version: "v2.5.0-0.20261218101010-abcdefabcdef", OS: "darwin", Arch: "arm64", GoVersion: "go1.27", Date: "2027-01-02"}
	s := undoc.SeenParts{
		Client: undoc.ClientPersonal, Options: undoc.OptLogger, Attempt: 3, Status: 200,
		Header: header("Server", "x"), BodyType: reflect.TypeFor[clientInfo](),
		Body: []byte(`{"accounts":[{"type":"newCard","extra":{"a":[1,2]}}]}`),
	}
	assert.Equal(t, rep.Signature(), r.Build(other, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, s, &hit, nil).Signature())
	assert.NotEqual(t, rep.Signature(), reps["new-field"].Signature())
}

// A model of the caller's own, with names the SDK does not have, gives
// a report that does not validate against the SDK's names.
func TestCallersOwnModel(t *testing.T) {
	type secret struct {
		SecretField string `json:"secretField"`
		Amount      int64  `json:"amount"`
	}
	s := undoc.SeenParts{
		Client: undoc.ClientPersonal, Attempt: 1, Status: 200,
		BodyType: reflect.TypeFor[secret](), Body: []byte(`{"secretField":"x","amount":"y"}`),
	}
	r := registry()
	rep := r.Build(testEnv, undoc.Unparsed, whereClientInfo, undoc.ReturnedDecodeError, s, nil, nil)
	err := rep.Validate(vocab)
	require.ErrorIs(t, err, undoc.ErrInvalid)
	assert.Contains(t, err.Error(), "response")

	s.BodyType = reflect.TypeFor[struct {
		Nested secret `json:"secretNested"`
	}]()
	s.Body = []byte(`{"secretNested":{"amount":"y"}}`)
	rep = r.Build(testEnv, undoc.Unparsed, whereClientInfo, undoc.ReturnedDecodeError, s, nil, nil)
	err = rep.Validate(vocab)
	require.ErrorIs(t, err, undoc.ErrInvalid)
	assert.Contains(t, err.Error(), "response")
	m := decode(t, rep.JSON())
	sub(m, "response")["body"] = nil
	err = undoc.Validate(encode(t, m), vocab)
	require.ErrorIs(t, err, undoc.ErrInvalid)
	assert.Contains(t, err.Error(), "expected", "the path secretNested.amount is not the SDK's")
}

func TestNewVocab(t *testing.T) {
	type own struct {
		Own string `json:"ownField"`
	}
	r := registry()
	v := undoc.NewVocab(allowed, r, reflect.TypeFor[clientInfo]())
	assert.Equal(t, r.NamesOf(reflect.TypeFor[clientInfo]()).List(), v.Names().List())

	// Building a report from another model leaves the vocabulary as it was.
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200,
		BodyType: reflect.TypeFor[own](), Body: []byte(`{"ownField":1}`)}
	rep := r.Build(testEnv, undoc.Unparsed, whereClientInfo, undoc.ReturnedDecodeError, s, nil, nil)
	assert.False(t, v.Names().Has("ownField"))
	require.ErrorIs(t, rep.Validate(v), undoc.ErrInvalid)
}

func TestWebhookReport(t *testing.T) {
	r := registry()
	s := undoc.SeenParts{
		Answer:   200,
		Header:   header("Content-Type", "application/json", "X-Sign", "IvanPetrenko"),
		BodyType: reflect.TypeFor[event](),
		Body: []byte(`{"type":"StatementItem","data":{"account":"kKGVoZuHWzqVoZuH","statementItem":` +
			`{"id":"x","amount":-1.5,"counterIban":"UA213223130000026007233566001"}}}`),
	}
	rep := r.Build(testEnv, undoc.Unparsed, undoc.WebhookStatement, undoc.Answered200ToOnUnparsed, s, nil, nil)
	require.NoError(t, rep.Validate(vocab))
	var p map[string]any
	require.NoError(t, json.Unmarshal(rep.JSON(), &p))
	assert.Nil(t, p["request"])
	assert.Equal(t, map[string]any{"signature": "valid", "answer": float64(200)}, p["webhook"])
	resp, _ := p["response"].(map[string]any)
	assert.Nil(t, resp["status"])
	assert.Equal(t, map[string]any{"path": "data.statementItem.amount", "type": "integer"}, p["expected"])
	assert.Equal(t, map[string]any{"type": "number"}, p["got"])
	assert.Equal(t, "Undocumented behaviour: unparsed webhook:statement (data.statementItem.amount)", rep.Title())
	assert.Equal(t, "webhook:statement delivered an event, and data.statementItem.amount was a number where the "+
		"SDK expects an integer; answered 200 and passed the event to OnUnparsed.", rep.Reason())

	// A body that is not JSON has no type to report: the warn is given,
	// the report does not validate.
	s.Body = []byte("<html>Петренко Іван</html>")
	rep = r.Build(testEnv, undoc.Unparsed, undoc.WebhookStatement, undoc.Answered200ToOnUnparsed, s, nil, nil)
	require.ErrorIs(t, rep.Validate(vocab), undoc.ErrInvalid)
	assert.Contains(t, rep.Warn(), "the body is not JSON the SDK can read")

	// A response action at a webhook, or the other way round, is refused.
	s.Body = []byte(`{"type":"StatementItem","data":{"statementItem":{"amount":"x"}}}`)
	require.ErrorIs(t, r.Build(testEnv, undoc.Unparsed, undoc.WebhookStatement, undoc.ReturnedDecodeError, s, nil, nil).
		Validate(vocab), undoc.ErrInvalid)
}

// A devel build gives the warn and the link, but never a report that
// validates.
func TestDevelVersionIsNotSent(t *testing.T) {
	e := testEnv
	e.Version = "(devel)"
	hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), "newCard")
	rep := registry().Build(e, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown,
		undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200}, &hit, nil)
	err := rep.Validate(vocab)
	require.ErrorIs(t, err, undoc.ErrInvalid)
	assert.Contains(t, err.Error(), "sdk")
	assert.Contains(t, rep.IssueURL(), "sdk=go-monobank-sdk+%28devel%29")
}

func TestLinkAndPayloadBounds(t *testing.T) {
	// A body whose shape is wide: many keys the model knows, each an
	// object with keys it knows, deep.
	fields := make([]reflect.StructField, 0, 300)
	var body strings.Builder
	body.WriteString("{")
	for i := range 300 {
		name := "field_" + strings.Repeat("x", 40) + "_" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		fields = append(fields, reflect.StructField{
			Name: "F" + name[len(name)-2:] + strings.ToUpper(name[len(name)-2:]),
			Type: reflect.TypeFor[map[string]any](),
			Tag:  reflect.StructTag(`json:"` + name + `"`),
		})
		if i > 0 {
			body.WriteString(",")
		}
		body.WriteString(`"` + name + `":{"k":[1,"a",{"z":null}]}`)
	}
	body.WriteString("}")
	big := reflect.StructOf(fields)
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200, BodyType: big, Body: []byte(body.String())}
	rep := registry().Build(testEnv, undoc.UnexpectedStatus, whereClientInfo, undoc.ReturnedAPIError, s, nil, nil)
	assert.LessOrEqual(t, len(rep.JSON()), undoc.MaxPayload)
	require.NoError(t, rep.Validate(vocab))
	var p struct {
		Response struct {
			BodyCut bool `json:"bodyCut"`
		} `json:"response"`
	}
	require.NoError(t, json.Unmarshal(rep.JSON(), &p))
	assert.True(t, p.Response.BodyCut)
	link := rep.IssueURL()
	assert.LessOrEqual(t, len(link), undoc.MaxIssueURL)
	u, err := url.Parse(link)
	require.NoError(t, err)
	shape := u.Query().Get("shape")
	assert.True(t, json.Valid([]byte(shape)), shape)
	assert.Contains(t, shape, `"bodyCut":true`)
	assert.Contains(t, rep.Warn(), link)
}

func TestReason(t *testing.T) {
	reps := snapshotReports()
	assert.Equal(t, `GET /personal/client-info answered 200, and accounts[].type was "newCard", which the SDK `+
		`does not know; decoded as unknown.`, reps["unknown-value"].Reason())
	assert.Equal(t, "GET /personal/statement/{account}/{from}/{to} answered 200, and [].amount was a string where "+
		"the SDK expects an integer; returned a decode error.", reps["unparsed"].Reason())
	assert.Equal(t, "POST /api/merchant/invoice/create answered 409, a status or an error body the SDK does not "+
		"expect; returned an API error.", reps["unexpected-status"].Reason())
	assert.Equal(t, "GET /personal/client-info answered 200, and accounts[] had a field the SDK does not know, "+
		"holding an array; decoded as unknown.", reps["new-field"].Reason())
	assert.Equal(t, "Undocumented behaviour: unknown-value GET /personal/client-info", reps["unknown-value"].Title())

	attrs := reps["unparsed"].LogAttrs()
	require.Len(t, attrs, 3)
	assert.Equal(t, "kind", attrs[0].Key)
	assert.Equal(t, "unparsed", attrs[0].Value.String())
	assert.Equal(t, "where", attrs[1].Key)
	assert.Equal(t, "issue", attrs[2].Key)
	assert.Equal(t, reps["unparsed"].IssueURL(), attrs[2].Value.String())
	assert.True(t, strings.HasPrefix(reps["unparsed"].Warn(), "monobank did something this SDK does not describe: "+
		reps["unparsed"].Reason()+" Report it here, nothing has been sent: https://github.com/"))
	assert.True(t, bytes.HasPrefix(reps["unparsed"].JSON(), []byte(`{"v":1,"sdk":"go-monobank-sdk 2.4.0",`)))
}

func TestVersion(t *testing.T) {
	assert.Equal(t, "v2.4.0", undoc.VersionOf(&debug.Module{Version: "v2.4.0"}))
	assert.Equal(t, "(devel)", undoc.VersionOf(&debug.Module{Version: "v2.4.0", Replace: &debug.Module{Path: "../sdk"}}))
	assert.Equal(t, "(devel)", undoc.VersionOf(&debug.Module{}))

	// A pre-release or a pseudo-version warns but never validates; the
	// link spells the version as the payload does.
	hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), "newCard")
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200}
	for v, ok := range map[string]bool{
		"v2.4.0": true, "v2.4.0-rc.1": false, "v2.4.1-0.20261218101010-abcdefabcdef": false, "v2.4.0+dirty": false,
		// The report server takes four digits at most.
		"v9999.9999.9999": true, "v10000.0.0": false, "v2.10000.0": false, "v2.4.10000": false,
	} {
		e := testEnv
		e.Version = v
		rep := registry().Build(e, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, s, &hit, nil)
		assert.Equal(t, ok, rep.Validate(vocab) == nil, v)
		link, err := url.Parse(rep.IssueURL())
		require.NoError(t, err)
		assert.Equal(t, "go-monobank-sdk "+strings.TrimPrefix(v, "v"), link.Query().Get("sdk"))
	}
}

func TestMapValueReason(t *testing.T) {
	s := undoc.SeenParts{
		Client: undoc.ClientAcquiring, Attempt: 1, Status: 200,
		BodyType: reflect.TypeFor[invoiceRequest](), Body: []byte(`{"metadata":{"IvanPetrenko":5}}`),
	}
	rep := registry().Build(testEnv, undoc.Unparsed, whereClientInfo, undoc.ReturnedDecodeError, s, nil, nil)
	require.NoError(t, rep.Validate(vocab))
	assert.Contains(t, rep.Reason(), "and a value in metadata was an integer where the SDK expects a string;")
	assert.Contains(t, string(rep.JSON()), `"expected":{"path":"metadata","type":"string"},"got":{"type":"integer"}`)
}

func TestClampsAndCopies(t *testing.T) {
	h := http.Header{}
	for i := range 10050 {
		h.Set("X-H-"+strconv.Itoa(i), "v")
	}
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1000, Status: 200, Header: h,
		Options: undoc.OptUserAgent | undoc.OptBaseURL | undoc.OptRetry}
	rep := registry().Build(testEnv, undoc.UnexpectedStatus, whereClientInfo, undoc.ReturnedAPIError, s, nil, nil)
	m := decode(t, rep.JSON())
	assert.Equal(t, json.Number("100"), sub(m, "request")["attempt"])
	assert.Equal(t, json.Number("10000"), sub(m, "response")["otherHeaders"])
	assert.Equal(t, []any{"base-url", "retry", "user-agent"}, m["options"])

	s.Attempt = 0
	rep = registry().Build(testEnv, undoc.UnexpectedStatus, whereClientInfo, undoc.ReturnedAPIError, s, nil, nil)
	assert.Equal(t, json.Number("1"), sub(decode(t, rep.JSON()), "request")["attempt"])

	// The payload cannot be changed through JSON.
	b := rep.JSON()
	b[0] = 'x'
	assert.Equal(t, byte('{'), rep.JSON()[0])
}

func TestUnlistedEndpoint(t *testing.T) {
	all := undoc.VocabOf(undoc.NewWhereSet(undoc.UnlistedEndpoint.String()), vocab.Names())
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 409, Body: []byte(`{"errCode":"x"}`)}
	rep := registry().Build(testEnv, undoc.UnexpectedStatus, undoc.UnlistedEndpoint, undoc.ReturnedAPIError, s, nil, nil)
	require.ErrorIs(t, rep.Validate(all), undoc.ErrInvalid, "never sent, even when listed")
	assert.True(t, strings.HasPrefix(rep.Reason(), "An endpoint the SDK does not list answered 409,"), rep.Reason())
	assert.Contains(t, rep.Warn(), rep.IssueURL())
}

// The cached schemas are shared by goroutines; a registration after use
// is seen.
func TestSchemaCache(t *testing.T) {
	r := registry()
	typ := reflect.TypeFor[tree]()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_, _ = r.Mismatch([]byte(`{"children":[{"name":5}]}`), typ)
			_, _, _ = r.Shape(typ, []byte(`{"own":{"hidden":"x"}}`))
		})
	}
	wg.Wait()
	before, _, _ := r.Shape(typ, []byte(`{"own":{"hidden":"x"}}`))
	r.Keys(reflect.TypeFor[ownDecoder](), reflect.TypeFor[ownDecoder]())
	after, _, _ := r.Shape(typ, []byte(`{"own":{"hidden":"x"}}`))
	assert.Equal(t, `{"own":{"?":"string"}}`, before)
	assert.Equal(t, `{"own":{"hidden":"string"}}`, after)
}

// An integer out of range is a change in the API too: its report has the
// same expected and got types and is still valid.
func TestIntegerOutOfRange(t *testing.T) {
	s := undoc.SeenParts{
		Client: undoc.ClientPersonal, Attempt: 1, Status: 200,
		BodyType: reflect.TypeFor[[]statementItem](), Body: []byte(`[{"amount":98765432109876543210}]`),
	}
	rep := registry().Build(testEnv, undoc.Unparsed, whereStatement, undoc.ReturnedDecodeError, s, nil, nil)
	require.NoError(t, rep.Validate(vocab))
	assert.Contains(t, string(rep.JSON()), `"expected":{"path":"[].amount","type":"integer"},"got":{"type":"integer"}`)
}

func TestReasonWithoutAField(t *testing.T) {
	r := registry()
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200, BodyType: reflect.TypeFor[[]statementItem]()}
	for body, want := range map[string]string{
		`not json`:       "and the body is not JSON the SDK can read;",
		`[{"amount":1}]`: "and the SDK could not tell which field differs;",
		`[{"amount":"` + strings.Repeat("a", undoc.MaxScan) + `"}]`: "and the SDK could not tell which field differs;",
	} {
		s.Body = []byte(body)
		rep := r.Build(testEnv, undoc.Unparsed, whereStatement, undoc.ReturnedDecodeError, s, nil, nil)
		assert.Contains(t, rep.Reason(), want, "%.20s", body)
	}
}
